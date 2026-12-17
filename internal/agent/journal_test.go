package agent

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestJournal(t *testing.T) {
	dir := t.TempDir()
	day := time.Date(2026, 12, 17, 9, 42, 0, 0, time.Local)
	old := filepath.Join(dir, "2026-09-01.md")
	os.WriteFile(old, []byte("## 2026-09-01 10:00 old\n"), 0o600)
	trace := "> tabs action=switch tab=3\n> hotkey keys=[type secret reply text]\n> hotkey keys=[Return]\n  FAILED line 1: click role=button name=\"Feed\": not_found\n"
	if err := WriteJournal(dir, Entry{When: day, Task: "open my Teams tab", Trace: trace, Answer: "Teams is open.", Result: "done", Turns: 3, Took: 4 * time.Second}); err != nil {
		t.Fatal(err)
	}
	WriteJournal(dir, Entry{When: day.Add(time.Hour), Task: "morning brief", Answer: "Brief shown.", Result: "done"})
	b, _ := os.ReadFile(filepath.Join(dir, "2026-12-17.md"))
	got := string(b)
	want := "## 2026-12-17 09:42 open my Teams tab\nResult: done (3 model calls, 4 s)\nTools: tabs, hotkey x2\nFailed: FAILED line 1: click role=button name=\"Feed\": not_found\nAnswer: Teams is open.\n\n"
	if !strings.HasPrefix(got, want) || strings.Contains(got, "secret") {
		t.Fatalf("journal:\n%s", got)
	}
	if _, err := os.Stat(old); err == nil {
		t.Fatal("a day older than 90 days stayed")
	}
	o := Options{Journal: dir, Learned: filepath.Join(dir, "learned.md"), Log: io.Discard}
	os.WriteFile(o.Learned, []byte("## People\n- Daliya Joseph: QA on Teams (2026-12-17)\n"), 0o600)
	res, _ := recall(o, map[string]any{"words": "Teams"})
	text := res[0]["text"].(string)
	if !strings.HasPrefix(text, "Note - Daliya") || !strings.Contains(text, "open my Teams tab") || strings.Contains(text, "morning brief") {
		t.Fatalf("recall teams:\n%s", text)
	}
	res, _ = recall(o, map[string]any{"words": ""})
	if text := res[0]["text"].(string); strings.Index(text, "morning brief") > strings.Index(text, "open my Teams") {
		t.Fatalf("newest first:\n%s", text)
	}
	res, _ = recall(o, map[string]any{"words": "2026-12-17 failed feed"})
	if !strings.Contains(res[0]["text"].(string), "Teams tab") {
		t.Fatalf("by day and failure: %s", res[0]["text"])
	}
	res, _ = recall(o, map[string]any{"words": "zoom"})
	if !strings.HasPrefix(res[0]["text"].(string), "Nothing") {
		t.Fatal(res[0]["text"])
	}
}
