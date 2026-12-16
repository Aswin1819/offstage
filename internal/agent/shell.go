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
var risky = regexp.MustCompile(`(^|[;&|(\x60\s])(rm|rmdir|mv|cp|dd|mkfs\S*|shred|truncate|tee|install|ln|chmod|chown|kill|pkill|killall|sudo|doas|su|systemctl\s+(--user\s+)?(start|stop|restart|disable|enable|mask|kill)|reboot|poweroff|shutdown|crontab|rbw|ssh|scp|rsync|curl|wget|git\s+(push|reset|clean|checkout|rebase|commit)|gh|tg-notify|docker\s+(rm|stop|kill|rmi|system)|pacman|yay|npm|pip|cargo\s+install|hyprctl\s+(dispatch\s+exit|kill)|loginctl|sed\s+-i)\b|[^0-9&]>\s*[^&/\s]|[^0-9&]>\s*/[^d]|^>`)

// shellRisky reports whether a command needs the human's leave.
func shellRisky(cmd string) bool { return risky.MatchString(cmd) }

// shell runs a command for the model.
func shell(ctx context.Context, o Options, args map[string]any) ([]block, bool) {
	cmd, _ := args["command"].(string)
	logCall(o.Log, "shell", args)
	if strings.TrimSpace(cmd) == "" {
		return []block{{"type": "text", "text": "command is empty"}}, true
	}
	if shellRisky(cmd) && (o.Ask == nil || !o.Ask("Run: "+cmd)) {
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
	var buf bytes.Buffer
	c.Stdout, c.Stderr = &buf, &buf
	err := c.Run()
	out := buf.String()
	if len(out) > 8000 {
		out = "[cut]\n" + out[len(out)-8000:]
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
