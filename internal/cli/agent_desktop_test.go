package cli

import (
	"github.com/hexadecimil/offstage/internal/agent"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

func TestFindAppByDesktopEntry(t *testing.T) {
	dir := t.TempDir()
	apps := filepath.Join(dir, "applications")
	if err := os.MkdirAll(apps, 0o755); err != nil {
		t.Fatal(err)
	}
	write := func(name, body string) {
		if err := os.WriteFile(filepath.Join(apps, name), []byte(body), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("chrome.desktop", "[Desktop Entry]\nName=Google Chrome\nExec=/usr/bin/google-chrome-stable %U\n[Desktop Action new-window]\nName=New Window\nExec=/usr/bin/google-chrome-stable --new-window\n")
	write("hidden.desktop", "[Desktop Entry]\nName=Secret Tool\nNoDisplay=true\nExec=secret\n")
	t.Setenv("XDG_DATA_HOME", dir)
	t.Setenv("XDG_DATA_DIRS", dir)
	t.Setenv("PATH", "")
	if got := findApp("google chrome"); !slices.Equal(got, []string{"/usr/bin/google-chrome-stable"}) {
		t.Errorf("exact name: %q", got)
	}
	if got := findApp("chrome"); !slices.Equal(got, []string{"/usr/bin/google-chrome-stable"}) {
		t.Errorf("part of name: %q", got)
	}
	if got := findApp("secret tool"); got != nil {
		t.Errorf("hidden entry: %q", got)
	}
}

func TestClipboardLive(t *testing.T) {
	if os.Getenv("WAYLAND_DISPLAY") == "" || os.Getenv("OFFSTAGE_LIVE") == "" {
		t.Skip("needs a Wayland session and OFFSTAGE_LIVE=1")
	}
	text := "offstage clipboard test"
	if _, err := clipboard(&text); err != nil {
		t.Fatal(err)
	}
	got, err := clipboard(nil)
	if err != nil || got != text {
		t.Fatalf("read %q, %v", got, err)
	}
}

func TestHotkeyGuardAsks(t *testing.T) {
	t.Setenv("XDG_CONFIG_HOME", t.TempDir()) // the default guard blocks Alt+F4
	asked := 0
	o := &agent.Options{Ask: func(string) bool { asked++; return false }}
	if err := allowed(o, []string{"ctrl+l"}); err != nil || asked != 0 {
		t.Fatalf("ctrl+l: %v, asked %d", err, asked)
	}
	if err := allowed(o, []string{"alt+f4"}); err == nil || asked != 1 {
		t.Fatalf("alt+f4 denied: %v, asked %d", err, asked)
	}
	o.Ask = func(string) bool { return true }
	if err := allowed(o, []string{"alt+f4"}); err != nil {
		t.Fatalf("alt+f4 allowed: %v", err)
	}
}
