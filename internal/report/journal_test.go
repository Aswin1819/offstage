package report

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/hexadecimil/offstage/internal/audit"
)

func TestJournalKeepsNoSecrets(t *testing.T) {
	home(t)
	for _, e := range []JournalEntry{
		{Tool: "act", Op: "click", Loc: `label="mail joel@example.com"`},
		{Tool: "open", URL: URLPath("https://x.test/a?token=abc#f")},
		{Tool: "act", Op: "fill", Loc: `label="Pass"`, TextLen: len("hunter2secret")},
		{Tool: "eval", CodeLen: len("document.cookie"), CodeHash: CodeHash("document.cookie")},
		{Tool: "step", Loc: StepLine(`fill label="Pass" "hunter2secret"`)},
		{Tool: "step", Loc: StepLine(`cookie set sid abc123value`)},
	} {
		if err := LogJournal(e); err != nil {
			t.Fatal(err)
		}
	}
	data, _ := os.ReadFile(JournalPath())
	got := string(data)
	for _, bad := range []string{"joel@example.com", "token=abc", "hunter2secret", "document.cookie", "abc123value"} {
		if strings.Contains(got, bad) {
			t.Errorf("journal has %q", bad)
		}
	}
	for _, want := range []string{`"url":"https://x.test/a"`, `"text_len":13`, `"code_len":15`, `"code_hash":"` + CodeHash("document.cookie") + `"`, `fill label=\"Pass\" \"\u003c13 chars\u003e\"`} {
		if !strings.Contains(got, want) {
			t.Errorf("journal lacks %s:\n%s", want, got)
		}
	}
	if len(CodeHash("x")) != 12 {
		t.Error("hash length")
	}
}

func TestJournalRotatesAndFiltersBySession(t *testing.T) {
	home(t)
	p := JournalPath()
	os.MkdirAll(filepath.Dir(p), 0o700)
	os.WriteFile(p, make([]byte, blocksMax), 0o600)
	audit.SetSession("s1", "c")
	LogJournal(JournalEntry{Tool: "open", Session: "s1"})
	LogJournal(JournalEntry{Tool: "open", Session: "s2"})
	if _, err := os.Stat(p + ".1"); err != nil {
		t.Error("no rotation:", err)
	}
	got := string(sessionJournal(p, "s1"))
	if strings.Count(got, "\n") != 1 || strings.Contains(got, "s2") {
		t.Errorf("session s1: %q", got)
	}
	if sessionJournal(p, "") != nil {
		t.Error("empty id gave lines")
	}
}

func TestBuildCarriesJournal(t *testing.T) {
	home(t)
	audit.SetSession("s9", "c")
	t.Cleanup(func() { audit.SetSession("", "") })
	LogJournal(JournalEntry{Tool: "open", Session: "s9", Browser: "main", URL: "https://x.test/"})
	LogJournal(JournalEntry{Tool: "open", Session: "other", Browser: "main", URL: "https://y.test/"})
	b, err := Build(Request{Title: "bare problem"})
	if err != nil {
		t.Fatal(err)
	}
	files := readZip(t, b.Zip)
	if !strings.Contains(files["bare/journal.jsonl"], "x.test") || strings.Contains(files["bare/journal.jsonl"], "y.test") {
		t.Errorf("journal: %q", files["bare/journal.jsonl"])
	}
	if m := manifestOf(t, files); m.Files["bare/journal.jsonl"] != "bare" {
		t.Errorf("manifest %+v", m)
	}
}

func TestStepLineHidesExpectedValues(t *testing.T) {
	for _, in := range []string{
		`expect label="Card" value="4111111111111111"`,
		`wait css="#pin" value~"98765"`,
		`expect cookie sid value="abc123secretvalue"`,
		`expect cookie sid value~"abc123secret"`,
	} {
		out := StepLine(in)
		for _, secret := range []string{"4111111111111111", "98765", "abc123secret"} {
			if strings.Contains(out, secret) {
				t.Errorf("StepLine(%q) = %q keeps %q", in, out, secret)
			}
		}
	}
	if got := StepLine(`expect label="Card" visible`); got != `expect label="Card" visible` {
		t.Errorf("a locator name must stay: %q", got)
	}
}
