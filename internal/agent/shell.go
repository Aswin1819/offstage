package agent

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// shellTool is the tool definition that the model gets with Options.Shell.
var shellTool = block{
	"name":        "shell",
	"description": "Run a bash command on the human's computer and get its output. Use it for anything a command does better than the screen: system settings, files, the human's own CLIs, facts about the system. Commands that change or delete things wait for the human first.",
	"input_schema": block{
		"type": "object",
		"properties": block{
			"command": block{"type": "string"},
			"seconds": block{"type": "number", "description": "most time to wait, default 30, at most 300"},
		},
		"required": []string{"command"},
	},
}

// shellPrompt tells the model what the shell can do.
const shellPrompt = `

You have the whole computer, not only the screen: the shell tool runs commands. Prefer a command when one does the job, and use the screen when the human wants to see it happen or no command can do it. Never put a password or a secret in your answer.
The human keeps their own CLIs in ~/.local/bin. When a task sounds like one of them, list that folder and read the tool's --help before you work by hand.
For an app with a window, use the window tool, not the shell: a command started from the shell stops when it ends.
When the human asks for a job that they will want again, write a small script to ~/.local/bin/NAME (chmod +x), and add a line "NAME: what it does" to ~/.config/offstage/tools.md. Then the script is one of their tools.`

// controls are commands for the system settings, with what they do. The
// prompt names only the ones installed.
var controls = []struct{ bin, use string }{
	{"wpctl", "volume and mute: wpctl set-volume @DEFAULT_AUDIO_SINK@ 40%, wpctl set-mute @DEFAULT_AUDIO_SINK@ toggle, wpctl status"},
	{"pactl", "audio devices: pactl list short sinks, pactl set-default-sink NAME"},
	{"brightnessctl", "screen brightness: brightnessctl set 50%"},
	{"nmcli", "Wi-Fi and network: nmcli radio wifi on|off, nmcli device wifi list, nmcli connection up NAME"},
	{"bluetoothctl", "Bluetooth: bluetoothctl power on|off, bluetoothctl devices, bluetoothctl connect MAC"},
	{"playerctl", "media playback: playerctl play-pause, playerctl next, playerctl metadata"},
	{"notify-send", "a desktop notification: notify-send TITLE TEXT"},
	{"hyprctl", "Hyprland: hyprctl clients, hyprctl dispatch ..., hyprctl keyword ..."},
	{"xdg-open", "open a file or link in its default app"},
	{"wl-copy", "the clipboard: wl-copy TEXT, wl-paste"},
	{"grim", "save a screenshot to a file: grim FILE"},
	{"powerprofilesctl", "power profile: powerprofilesctl set power-saver|balanced|performance"},
	{"systemctl", "services: systemctl --user status NAME"},
}

// catalog lists the installed system controls and the human's own tools
// from ~/.config/offstage/tools.md, for the system prompt.
func catalog() string {
	var b strings.Builder
	b.WriteString("\n\nCommands for the system settings on this computer:\n")
	for _, c := range controls {
		if _, err := exec.LookPath(c.bin); err == nil {
			fmt.Fprintf(&b, "- %s: %s\n", c.bin, c.use)
		}
	}
	if dir, err := os.UserConfigDir(); err == nil {
		if t, err := os.ReadFile(filepath.Join(dir, "offstage", "tools.md")); err == nil && len(bytes.TrimSpace(t)) > 0 {
			b.WriteString("\nThe human's own tools. Prefer these to doing the same work by hand:\n")
			b.Write(bytes.TrimSpace(t))
			b.WriteString("\n")
		}
	}
	return b.String()
}

// risky matches commands that change or delete things, send data away or
// read secrets. They wait for the human.
var risky = regexp.MustCompile(`(^|[;&|(\x60\s'"])(rm|rmdir|mv|cp|dd|mkfs\S*|shred|truncate|tee|install|ln|chmod|chown|kill|pkill|killall|sudo|doas|su|systemctl\s+(--user\s+)?(start|stop|restart|disable|enable|mask|kill)|reboot|poweroff|shutdown|crontab|rbw|scp|rsync|git\s+(push|reset|clean|checkout|rebase|commit)|tg-notify|eval|docker\s+(rm|stop|kill|rmi|system)|pacman|yay|npm|pip|cargo\s+install|hyprctl\s+(dispatch\s+exit|kill)|loginctl|sed\s+-i)\b|[^0-9&]>\s*[^&/\s]|[^0-9&]>\s*/[^d]|^>`)

// deletes matches commands that delete things. They wait for the human's
// yes on the card, not for the countdown.
var deletes = regexp.MustCompile(`(^|[;&|(\x60\s'"])(rm|rmdir|unlink|shred|truncate|dd|mkfs\S*|trash-put|gio\s+trash|git\s+(clean|reset)|docker\s+(rm|rmi|system\s+prune|volume\s+(rm|prune)|image\s+(rm|prune))|find\s[^;&|]*-delete)\b`)

// intoShell matches output piped into an interpreter: it runs code that
// nobody read.
var intoShell = regexp.MustCompile(`\|\s*(sudo\s+)?(sh|bash|zsh|fish|dash|python3?|perl|ruby|node)\b`)

// segment splits a command line where a new command starts.
var segment = regexp.MustCompile(`&&|\|\||[;|&\n]|\$\(|\x60`)

// Flags that make curl, wget, gh and ssh send or write, not only read.
var (
	curlWrites = regexp.MustCompile(`(^|\s)(-[a-zA-Z]*[XdFTOo]|--(request|data\S*|form\S*|upload-file|json|output|remote-name\S*|config))\b`)
	wgetReads  = regexp.MustCompile(`(^|\s)(-q?O\s*-(\s|$)|--output-document=-|--spider)`)
	ghReads    = regexp.MustCompile(`^gh\s+((pr|issue|run|repo|release|workflow|gist|label|project|cache|secret|variable)\s+(view|list|status|diff|checks)|status|auth\s+status|search|api)\b`)
	ghWrites   = regexp.MustCompile(`(^|\s)(-X|--method|-f|-F|--field|--raw-field|--input)(\s|=|$)`)
	sshOptArg  = regexp.MustCompile(`^-[pilJFEbcmeoS]$`)
	sshForward = regexp.MustCompile(`^-[a-zA-Z]*[LRDWNfw]`)
)

// shellRisky reports whether a command needs the human's leave. curl,
// wget, gh and ssh run at once when they only read.
func shellRisky(cmd string) bool {
	if risky.MatchString(cmd) || intoShell.MatchString(cmd) {
		return true
	}
	for _, seg := range segment.Split(cmd, -1) {
		f := strings.Fields(seg)
		for len(f) > 0 && strings.Contains(f[0], "=") && !strings.HasPrefix(f[0], "-") {
			f = f[1:] // VAR=value before the command
		}
		if len(f) == 0 {
			continue
		}
		rest := strings.Join(f, " ")
		switch f[0] {
		case "curl":
			if curlWrites.MatchString(rest) {
				return true
			}
		case "wget":
			if !wgetReads.MatchString(rest) {
				return true
			}
		case "gh":
			if !ghReads.MatchString(rest) || ghWrites.MatchString(rest) {
				return true
			}
		case "ssh":
			if sshRisky(f[1:]) {
				return true
			}
		}
	}
	return false
}

// sshRisky reports whether ssh with these arguments may change things: a
// login shell, a tunnel, or a remote command that would wait here too.
func sshRisky(args []string) bool {
	for i := 0; i < len(args); i++ {
		a := args[i]
		switch {
		case sshForward.MatchString(a):
			return true
		case sshOptArg.MatchString(a):
			i++ // the option's value
		case strings.HasPrefix(a, "-"):
		default: // the host; the rest is the remote command
			remote := strings.Trim(strings.Join(args[i+1:], " "), `'"`)
			return strings.TrimSpace(remote) == "" || shellRisky(remote)
		}
	}
	return true
}

// shell runs a command for the model.
func shell(ctx context.Context, o Options, args map[string]any) ([]block, bool) {
	cmd, _ := args["command"].(string)
	logCall(o.Log, "shell", args)
	if strings.TrimSpace(cmd) == "" {
		return []block{{"type": "text", "text": "command is empty"}}, true
	}
	if deletes.MatchString(cmd) {
		if !o.askReally("Delete? Run: " + cmd) {
			return []block{{"type": "text", "text": "The human said no. Do not run it."}}, true
		}
	} else if shellRisky(cmd) && (o.Ask == nil || !o.Ask("Run: "+cmd)) {
		fmt.Fprintln(o.Log, "  denied")
		return []block{{"type": "text", "text": "The human denied this command. Do not retry it."}}, true
	}
	o.Overlay.Say(plainCommand(cmd))
	sec, _ := args["seconds"].(float64)
	if sec <= 0 {
		sec = 30
	}
	out, err := runShell(ctx, cmd, time.Duration(min(sec, 300)*float64(time.Second)))
	if err != nil {
		fmt.Fprintln(o.Log, "  "+err.Error())
		return []block{{"type": "text", "text": out + "\n" + err.Error()}}, true
	}
	return []block{{"type": "text", "text": out}}, false
}

// runShell runs cmd in bash with ~/.local/bin on PATH, and returns at most
// the last 8000 bytes of its output.
func runShell(parent context.Context, cmd string, limit time.Duration) (string, error) {
	ctx, cancel := context.WithTimeout(parent, limit)
	defer cancel()
	c := exec.CommandContext(ctx, "bash", "-c", cmd)
	c.Env = os.Environ()
	if home, err := os.UserHomeDir(); err == nil {
		c.Env = append(c.Env, "PATH="+filepath.Join(home, ".local", "bin")+":"+os.Getenv("PATH"))
		c.Dir = home
	}
	c.Stdin = nil
	c.WaitDelay = time.Second // a child that keeps the output open
	buf := &tail{max: 8000}
	c.Stdout, c.Stderr = buf, buf
	err := c.Run()
	out := string(buf.b)
	if buf.cut {
		out = "[cut]\n" + out
	}
	if parent.Err() != nil {
		return out, fmt.Errorf("the task ended: %w", parent.Err())
	}
	if ctx.Err() == context.DeadlineExceeded {
		return out, fmt.Errorf("stopped after %s", limit)
	}
	if out == "" && err == nil {
		out = "(no output)"
	}
	return out, err
}

// plainCommand names a command for the bubble.
func plainCommand(cmd string) string {
	f := strings.Fields(cmd)
	if len(f) == 0 {
		return ""
	}
	return "Running " + filepath.Base(f[0])
}

// tail keeps the last max bytes written to it, so that a command with a
// lot of output does not fill the memory.
type tail struct {
	b   []byte
	max int
	cut bool
}

func (t *tail) Write(p []byte) (int, error) {
	t.b = append(t.b, p...)
	if over := len(t.b) - t.max; over > 0 {
		t.b, t.cut = append(t.b[:0], t.b[over:]...), true
	}
	return len(p), nil
}
