package agent

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResume(t *testing.T) {
	if !IsResume("Continue.") || !IsResume("go on with it") || IsResume("continuously check mail") || IsResume("open files") {
		t.Fatal("IsResume is wrong")
	}
	dir := t.TempDir()
	if ResumeTask(dir, "resume") != "resume" {
		t.Fatal("empty journal changed the task")
	}
	day := filepath.Join(dir, "2026-12-17.md")
	os.WriteFile(day, []byte("## 2026-12-17 10:00 open files\nResult: done (2 model calls, 3 s)\n\n## 2026-12-17 10:05 reply to Daliya on Teams\nResult: stopped by the human (4 model calls, 20 s)\nTools: tabs, steps x2\n"), 0o600)
	got := ResumeTask(dir, "resume")
	if !strings.Contains(got, "reply to Daliya on Teams") || !strings.Contains(got, "Tools: tabs, steps x2") || strings.Contains(got, "open files") {
		t.Fatalf("got %q", got)
	}
	os.WriteFile(day, []byte("## 2026-12-17 10:05 reply to Daliya\nResult: done (4 model calls, 20 s)\n"), 0o600)
	if ResumeTask(dir, "resume") != "resume" {
		t.Fatal("a done task was resumed")
	}
}
