package agent

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestRemember(t *testing.T) {
	o := Options{Learned: filepath.Join(t.TempDir(), "learned.md"), Log: io.Discard}
	if readLearned(o.Learned) != "(none yet)" {
		t.Fatal("empty notes")
	}
	remember(o, map[string]any{"add": "Browser is Firefox"})
	remember(o, map[string]any{"add": "Music in  Symfonium"})
	remember(o, map[string]any{"drop": "firefox", "add": "Browser is Chrome"})
	remember(o, map[string]any{"topic": "people", "add": "Daliya Joseph: QA lead on Voicebot"})
	remember(o, map[string]any{"topic": "habits", "add": "Asks for the morning brief (2026-12-01)"})
	b, _ := os.ReadFile(o.Learned)
	got := string(b)
	if strings.Contains(got, "Firefox") || !strings.Contains(got, "- Music in Symfonium (") || !strings.Contains(got, "Browser is Chrome") {
		t.Fatalf("notes:\n%s", got)
	}
	if p, h, st := strings.Index(got, "## People\n- Daliya"), strings.Index(got, "## Habits\n- Asks for the morning brief ("+time.Now().Format("2006-01-02")+")\n"), strings.Index(got, "## Setup\n"); p != 0 || h < p || st < h {
		t.Fatalf("sections out of order:\n%s", got)
	}
	// an old file without sections keeps its facts under Setup
	os.WriteFile(o.Learned, []byte("- Teams is in Firefox (2026-12-17)\n"), 0o600)
	remember(o, map[string]any{"topic": "people", "add": "Amit Bhosale: product"})
	b, _ = os.ReadFile(o.Learned)
	if got := string(b); got != "## People\n- Amit Bhosale: product ("+time.Now().Format("2006-01-02")+")\n## Setup\n- Teams is in Firefox (2026-12-17)\n" {
		t.Fatalf("old file:\n%s", got)
	}
}
