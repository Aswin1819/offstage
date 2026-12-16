package cli

import (
	"bufio"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/hexadecimil/offstage/internal/desktop"
	"github.com/hexadecimil/offstage/internal/hypr"
)

// manage runs one action of the agent's window tool on the human's desktop.
// It returns the window to work on, or "", and the windows afterwards.
func manage(d desktop.Desktop, action, target string, ws int) (string, string, error) {
	var addr string
	switch action {
	case "launch":
		argv := findApp(target)
		if argv == nil {
			return "", "", fmt.Errorf("no app or command named %q", target)
		}
		_, a, _, err := d.Launch(argv, nil, "", 0, 10*time.Second)
		if err != nil {
			return "", "", err
		}
		if a == "" {
			return "", "", fmt.Errorf("%s started, but no window came in 10 s", strings.Join(argv, " "))
		}
		addr = a
		if err := d.Focus(a); err != nil {
			return "", "", err
		}
	case "focus", "move", "close":
		w, err := findWindow(d, target)
		if err != nil {
			return "", "", err
		}
		switch action {
		case "focus":
			addr, err = w.Address, d.Focus(w.Address)
		case "move":
			err = d.Move(w.Address, ws)
		case "close":
			err = d.Close(w.Address)
			time.Sleep(500 * time.Millisecond) // the app may ask first
		}
		if err != nil {
			return "", "", err
		}
	case "workspace":
		if err := d.Workspace(ws); err != nil {
			return "", "", err
		}
	default:
		return "", "", fmt.Errorf("unknown action %q (launch, focus, move, close, workspace)", action)
	}
	settle(d)
	list, focus, err := windowList(d)
	if err != nil {
		return "", "", err
	}
	if addr == "" && action != "move" {
		addr = focus.Address // after close or a workspace switch: the window that has focus now
	}
	return addr, fmt.Sprintf("Done. Focused window: %s: %s (workspace %s)\nOpen windows:\n%s", focus.Class, focus.Title, focus.Workspace.Name, list), nil
}

// findWindow returns the window with address target, else the most recently
// focused one whose class is target, else whose title contains it.
func findWindow(d desktop.Desktop, target string) (hypr.Client, error) {
	wins, err := d.Windows()
	if err != nil {
		return hypr.Client{}, err
	}
	t := strings.ToLower(target)
	for _, match := range []func(hypr.Client) bool{
		func(w hypr.Client) bool { return w.Address == target },
		func(w hypr.Client) bool { return strings.ToLower(w.Class) == t },
		func(w hypr.Client) bool { return t != "" && strings.Contains(strings.ToLower(w.Title), t) },
	} {
		best := -1
		for i, w := range wins {
			if match(w) && (best < 0 || w.FocusHistoryID < wins[best].FocusHistoryID) {
				best = i
			}
		}
		if best >= 0 {
			return wins[best], nil
		}
	}
	return hypr.Client{}, fmt.Errorf("no open window matches %q", target)
}

// findApp returns the command line of an app: a command in PATH, or the Exec
// line of the desktop entry whose Name is name.
func findApp(name string) []string {
	if f := strings.Fields(name); len(f) > 0 {
		if _, err := exec.LookPath(f[0]); err == nil {
			return f
		}
	}
	home, _ := os.UserHomeDir()
	dirs := []string{filepath.Join(home, ".local/share")}
	if v := os.Getenv("XDG_DATA_HOME"); v != "" {
		dirs[0] = v
	}
	data := os.Getenv("XDG_DATA_DIRS")
	if data == "" {
		data = "/usr/local/share:/usr/share"
	}
	dirs = append(dirs, filepath.SplitList(data)...)
	var partial []string
	for _, dir := range dirs {
		files, _ := filepath.Glob(filepath.Join(dir, "applications", "*.desktop"))
		for _, f := range files {
			n, cmd := desktopEntry(f)
			if cmd == nil {
				continue
			}
			if strings.EqualFold(n, name) {
				return cmd
			}
			if partial == nil && strings.Contains(strings.ToLower(n), strings.ToLower(name)) {
				partial = cmd
			}
		}
	}
	return partial
}

// desktopEntry reads Name and Exec from the [Desktop Entry] group of a
// desktop file, without the field codes such as %U.
func desktopEntry(path string) (string, []string) {
	f, err := os.Open(path)
	if err != nil {
		return "", nil
	}
	defer f.Close()
	var name string
	var cmd []string
	in := false
	sc := bufio.NewScanner(f)
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if strings.HasPrefix(l, "[") {
			in = l == "[Desktop Entry]"
			continue
		}
		if !in {
			continue
		}
		if v, ok := strings.CutPrefix(l, "Name="); ok {
			name = v
		}
		if l == "NoDisplay=true" || l == "Hidden=true" {
			return "", nil
		}
		if v, ok := strings.CutPrefix(l, "Exec="); ok {
			cmd = nil
			for _, a := range strings.Fields(v) {
				if !strings.HasPrefix(a, "%") {
					cmd = append(cmd, strings.Trim(a, `"`))
				}
			}
		}
	}
	return name, cmd
}

// clipboard reads the human's clipboard; with text, it writes text first.
func clipboard(text *string) (string, error) {
	if text != nil {
		// no output pipes: wl-copy leaves a child that serves the text and
		// would hold them open
		c := exec.Command("wl-copy")
		c.Stdin = strings.NewReader(*text)
		if err := c.Run(); err != nil {
			return "", fmt.Errorf("wl-copy: %v", err)
		}
		return *text, nil
	}
	out, err := exec.Command("wl-paste", "--no-newline").Output()
	if e, ok := err.(*exec.ExitError); ok && strings.Contains(string(e.Stderr), "Nothing is copied") {
		return "(empty)", nil
	}
	if err != nil {
		return "", fmt.Errorf("wl-paste: %v", err)
	}
	return string(out), nil
}
