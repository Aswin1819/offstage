package agent

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRemember(t *testing.T) {
	o := Options{Learned: filepath.Join(t.TempDir(), "learned.md"), Log: io.Discard}
	if readLearned(o.Learned) != "(none yet)" {
		t.Fatal("empty notes")
	}
	remember(o, map[string]any{"add": "Browser is Firefox"})
	remember(o, map[string]any{"add": "Music in  Symfonium"})
	remember(o, map[string]any{"drop": "firefox", "add": "Browser is Chrome"})
	b, _ := os.ReadFile(o.Learned)
	got := string(b)
	if strings.Contains(got, "Firefox") || !strings.Contains(got, "- Music in Symfonium (") || !strings.Contains(got, "Browser is Chrome") {
		t.Fatalf("notes:\n%s", got)
	}
}
