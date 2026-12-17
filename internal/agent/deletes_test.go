package agent

import (
	"context"
	"io"
	"strings"
	"testing"
)

// A delete waits for a real yes: the countdown card does not run it.
func TestShellDeleteAsksReally(t *testing.T) {
	for _, c := range []string{"rm -rf ~/x", "cd /tmp && rm a", "find . -name '*.log' -delete", "git clean -fd", "docker rmi abc"} {
		if !deletes.MatchString(c) {
			t.Errorf("not a delete: %s", c)
		}
	}
	for _, c := range []string{"ls ~/rmdir-notes", "echo farm", "grep -r term ."} {
		if deletes.MatchString(c) {
			t.Errorf("a delete: %s", c)
		}
	}
	var asked string
	o := Options{Log: io.Discard, Ask: func(q string) bool { asked = q; return false }}
	res, isErr := shell(context.Background(), o, map[string]any{"command": "rm /tmp/nothing-here"})
	if !isErr || !strings.HasPrefix(asked, "Delete? Run: rm") || !strings.Contains(res[0]["text"].(string), "said no") {
		t.Fatalf("asked %q res %v", asked, res)
	}
}
