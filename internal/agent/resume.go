package agent

import (
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// IsResume is true for a task that asks to go on with the last one, such as
// "resume" or "continue where you stopped".
func IsResume(task string) bool {
	t := strings.Trim(strings.ToLower(strings.TrimSpace(task)), ".!")
	for _, p := range []string{"resume", "continue", "go on", "carry on", "pick up where"} {
		if t == p || strings.HasPrefix(t, p+" ") {
			return true
		}
	}
	return false
}

// ResumeTask returns the task to run for a resume: the last task of the
// journal with what it did, when it did not end. It returns task as it is
// when the last task ended or the journal is empty.
func ResumeTask(dir, task string) string {
	days, _ := filepath.Glob(filepath.Join(dir, "*.md"))
	if len(days) == 0 {
		return task
	}
	sort.Strings(days)
	b, err := os.ReadFile(days[len(days)-1])
	if err != nil {
		return task
	}
	entries := strings.Split(string(b), "\n## ")
	last := strings.TrimPrefix(strings.TrimSpace(entries[len(entries)-1]), "## ")
	if strings.Contains(last, "\nResult: done") || !strings.Contains(last, "\nResult: ") {
		return task
	}
	return "The human asks you to resume the last task, which did not end. Its journal entry (time, task, result, the tools it used, what failed, its last words) is below. Check the screen first: do not repeat what is already done, and go on from there.\n\n## " +
		last + "\n\nThe human said: " + task
}
