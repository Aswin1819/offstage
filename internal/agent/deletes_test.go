package agent

import (
	"context"
	"io"
	"os"
	"strings"
	"testing"
	"time"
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

// In full auto a delete runs without a card.
func TestShellDeleteAuto(t *testing.T) {
	f := t.TempDir() + "/gone"
	if err := os.WriteFile(f, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	o := Options{Log: io.Discard, Auto: true, Ask: func(string) bool { t.Fatal("asked in auto"); return false }}
	if res, isErr := shell(context.Background(), o, map[string]any{"command": "rm " + f}); isErr {
		t.Fatalf("res %v", res)
	}
	if _, err := os.Stat(f); !os.IsNotExist(err) {
		t.Fatalf("file still there: %v", err)
	}
}

func TestOffered(t *testing.T) {
	tools := []block{{"name": "snapshot"}, {"name": "click"}}
	if !offered(tools, "click") || offered(tools, "shell") {
		t.Fatal("offered is wrong")
	}
}

func TestFromFailed(t *testing.T) {
	steps := "click role=button name=\"A\"\ntype role=entry name=\"B\" \"hi\"\nkey Return"
	got := fromFailed(steps, "FAILED line 3: key Return: ack_required")
	if got != "#\n#\nkey Return" {
		t.Fatalf("got %q", got)
	}
	if fromFailed(steps, "some other error") != steps {
		t.Fatal("changed without a failed line")
	}
}

func TestShellOutputTail(t *testing.T) {
	out, err := runShell(context.Background(), "head -c 3000000 /dev/zero | tr '\\0' a; echo END", 10*time.Second)
	if err != nil || len(out) > 8010 || !strings.HasPrefix(out, "[cut]\n") || !strings.HasSuffix(out, "aEND\n") {
		t.Fatalf("len %d err %v tail %q", len(out), err, out[max(0, len(out)-10):])
	}
}
