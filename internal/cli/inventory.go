package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// inventoryPath is the generated inventory of this machine for the
// agent's system tool.
func inventoryPath() string {
	dir, _ := os.UserCacheDir()
	return filepath.Join(dir, "offstage", "inventory.md")
}

// refreshInventory writes the inventory when it is older than a day. It
// only reads: app entries, script names, user units, audio, screens,
// paired Bluetooth devices and active connections.
func refreshInventory() {
	path := inventoryPath()
	if fi, err := os.Stat(path); err == nil && time.Since(fi.ModTime()) < 24*time.Hour {
		return
	}
	var b strings.Builder
	host, _ := os.Hostname()
	fmt.Fprintf(&b, "# Inventory of %s (made %s)\n\n", host, time.Now().Format("2006-01-02 15:04"))
	section := func(title, body string) {
		if body = strings.TrimSpace(body); body != "" {
			fmt.Fprintf(&b, "## %s\n%s\n\n", title, body)
		}
	}
	section("Apps (desktop entries: name and command)", desktopApps())
	section("Scripts and tools in ~/.local/bin (name: first comment)", localBin())
	section("User services and timers that run", run("systemctl", "--user", "list-units", "--type=service,timer", "--state=active", "--no-legend", "--plain"))
	section("Audio (wpctl status)", between(run("wpctl", "status"), "Audio", "Video"))
	section("Screens (hyprctl monitors)", screens())
	section("Paired Bluetooth devices", run("bluetoothctl", "devices", "Paired"))
	section("Network connections that are up (nmcli)", run("nmcli", "-t", "-f", "NAME,TYPE,DEVICE", "con", "show", "--active"))
	os.MkdirAll(filepath.Dir(path), 0o700)
	os.WriteFile(path, []byte(b.String()), 0o600)
}

// run returns the output of a short command, or "" when it fails.
func run(name string, args ...string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	out, _ := exec.CommandContext(ctx, name, args...).Output()
	return string(out)
}

// between returns the lines of text from the line that starts with from
// up to the line that starts with to.
func between(text, from, to string) string {
	_, rest, ok := strings.Cut(text, from+"\n")
	if !ok {
		return ""
	}
	rest, _, _ = strings.Cut(rest, "\n"+to)
	return rest
}

func desktopApps() string {
	data := os.Getenv("XDG_DATA_DIRS")
	if data == "" {
		data = "/usr/local/share:/usr/share"
	}
	home, _ := os.UserHomeDir()
	dirs := append([]string{filepath.Join(home, ".local", "share")}, strings.Split(data, ":")...)
	seen := map[string]bool{}
	var lines []string
	for _, d := range dirs {
		files, _ := filepath.Glob(filepath.Join(d, "applications", "*.desktop"))
		for _, f := range files {
			if seen[filepath.Base(f)] {
				continue
			}
			seen[filepath.Base(f)] = true
			if name, cmd := desktopEntry(f); name != "" && len(cmd) > 0 {
				lines = append(lines, name+": "+strings.Join(cmd, " "))
			}
		}
	}
	sort.Strings(lines)
	return strings.Join(lines, "\n")
}

// localBin names each file in ~/.local/bin with the first comment line of
// a script.
func localBin() string {
	home, _ := os.UserHomeDir()
	files, _ := filepath.Glob(filepath.Join(home, ".local", "bin", "*"))
	var lines []string
	for _, f := range files {
		fi, err := os.Stat(f)
		if err != nil || fi.IsDir() {
			continue
		}
		l := filepath.Base(f)
		if fi.Size() < 1<<20 {
			if c := firstComment(f); c != "" {
				l += ": " + c
			}
		}
		lines = append(lines, l)
	}
	return strings.Join(lines, "\n")
}

func firstComment(path string) string {
	f, err := os.Open(path)
	if err != nil {
		return ""
	}
	defer f.Close()
	s := bufio.NewScanner(f)
	for i := 0; i < 12 && s.Scan(); i++ {
		l := strings.TrimSpace(s.Text())
		if i == 0 && !strings.HasPrefix(l, "#!") {
			return "" // not a script
		}
		if c, ok := strings.CutPrefix(l, "#"); ok && i > 0 && strings.TrimSpace(c) != "" && !strings.HasPrefix(c, "!") {
			return strings.TrimSpace(c)
		}
	}
	return ""
}

func screens() string {
	var mons []struct {
		Name, Description string
		Width, Height     int
		Scale             float64
		Focused           bool
	}
	if json.Unmarshal([]byte(run("hyprctl", "monitors", "-j")), &mons) != nil {
		return ""
	}
	var lines []string
	for _, m := range mons {
		lines = append(lines, fmt.Sprintf("%s: %s, %dx%d at scale %.2g", m.Name, m.Description, m.Width, m.Height, m.Scale))
	}
	return strings.Join(lines, "\n")
}
