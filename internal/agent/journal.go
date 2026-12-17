package agent

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// journalDays is how long the journal keeps a day.
const journalDays = 90

// DefaultJournalDir is $XDG_DATA_HOME/offstage/journal.
func DefaultJournalDir() string {
	dir := os.Getenv("XDG_DATA_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".local", "share")
	}
	return filepath.Join(dir, "offstage", "journal")
}

// Entry is one task in the journal.
type Entry struct {
	When   time.Time
	Task   string
	Trace  string // the progress lines of the run
	Answer string
	Result string // done, stopped, or failed: why
	Turns  int
	Took   time.Duration
}

// WriteJournal adds the entry to the file of its day, and removes the days
// older than journalDays. It keeps the tools that ran and the steps that
// failed, not their arguments, so the text that the agent typed stays out.
func WriteJournal(dir string, e Entry) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	var tools []string
	count := map[string]int{}
	var failed []string
	sc := bufio.NewScanner(strings.NewReader(e.Trace))
	sc.Buffer(make([]byte, 64<<10), 1<<20)
	for sc.Scan() {
		l := strings.TrimSpace(sc.Text())
		if name, ok := strings.CutPrefix(l, "> "); ok {
			name, _, _ = strings.Cut(name, " ")
			if count[name] == 0 {
				tools = append(tools, name)
			}
			count[name]++
		} else if strings.Contains(l, "FAILED") && len(failed) < 5 {
			failed = append(failed, short(l, 160))
		}
	}
	for i, t := range tools {
		if count[t] > 1 {
			tools[i] = fmt.Sprintf("%s x%d", t, count[t])
		}
	}
	var b strings.Builder
	fmt.Fprintf(&b, "## %s %s\n", e.When.Format("2006-01-02 15:04"), short(e.Task, 200))
	fmt.Fprintf(&b, "Result: %s (%d model calls, %.0f s)\n", e.Result, e.Turns, e.Took.Seconds())
	if len(tools) > 0 {
		fmt.Fprintf(&b, "Tools: %s\n", strings.Join(tools, ", "))
	}
	for _, f := range failed {
		fmt.Fprintf(&b, "Failed: %s\n", f)
	}
	if a := short(e.Answer, 300); a != "" {
		fmt.Fprintf(&b, "Answer: %s\n", a)
	}
	b.WriteString("\n")
	f, err := os.OpenFile(filepath.Join(dir, e.When.Format("2006-01-02")+".md"), os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(b.String())
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	old := e.When.AddDate(0, 0, -journalDays).Format("2006-01-02")
	days, _ := filepath.Glob(filepath.Join(dir, "????-??-??.md"))
	for _, d := range days {
		if strings.TrimSuffix(filepath.Base(d), ".md") < old {
			os.Remove(d)
		}
	}
	return err
}

// short makes text one line of at most n runes.
func short(text string, n int) string {
	text = strings.Join(strings.Fields(text), " ")
	if r := []rune(text); len(r) > n {
		return string(r[:n-1]) + "…"
	}
	return text
}

const recallPrompt = `

Today is %s. The journal keeps every earlier task of the last 90 days: what the human asked, the tools, what failed and the answer. When the human asks about earlier work ("what did we do yesterday", "when did Teams fail", "how did you fix it"), call recall.`

var recallTool = block{
	"name":        "recall",
	"description": "Search the journal of earlier tasks and your notes about the human. It returns the newest entries that hold all the words.",
	"input_schema": block{
		"type": "object",
		"properties": block{
			"words": block{"type": "string", "description": "words to look for, such as teams failed; a day as YYYY-MM-DD; empty for the newest entries"},
		},
	},
}

// recallMax caps what recall returns.
const recallMax = 4000

// recall searches the journal, newest first, and the learned notes.
func recall(o Options, args map[string]any) ([]block, bool) {
	logCall(o.Log, "recall", args)
	q, _ := args["words"].(string)
	words := strings.Fields(strings.ToLower(q))
	match := func(text string) bool {
		low := strings.ToLower(text)
		for _, w := range words {
			if !strings.Contains(low, w) {
				return false
			}
		}
		return true
	}
	var out []string
	size := 0
	add := func(s string) bool {
		if size+len(s) > recallMax {
			return false
		}
		out = append(out, s)
		size += len(s)
		return true
	}
	if b, err := os.ReadFile(o.Learned); err == nil && len(words) > 0 {
		for _, l := range strings.Split(string(b), "\n") {
			if strings.HasPrefix(l, "- ") && match(l) {
				add("Note " + l)
			}
		}
	}
	days, _ := filepath.Glob(filepath.Join(o.Journal, "????-??-??.md"))
	sort.Sort(sort.Reverse(sort.StringSlice(days)))
full:
	for _, d := range days {
		b, err := os.ReadFile(d)
		if err != nil {
			continue
		}
		entries := strings.Split(string(b), "\n## ")
		for i := len(entries) - 1; i >= 0; i-- {
			e := strings.TrimSpace(strings.TrimPrefix(entries[i], "## "))
			if e != "" && match(e) && !add("## "+e) {
				break full
			}
		}
	}
	if len(out) == 0 {
		return []block{{"type": "text", "text": "Nothing in the journal or the notes has all of: " + q}}, false
	}
	return []block{{"type": "text", "text": strings.Join(out, "\n\n")}}, false
}
