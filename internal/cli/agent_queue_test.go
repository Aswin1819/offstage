package cli

import (
	"bytes"
	"testing"
	"time"
)

func TestQueue(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	var out bytes.Buffer
	e := &Env{Stdout: &out, Stderr: &out}
	if code := queueTask(e, "brief"); code == ExitOK {
		t.Fatal("queueTask with no serving agent succeeded")
	}
	tasks := listenQueue(e)
	if code := queueTask(e, " morning brief \n"); code != ExitOK {
		t.Fatalf("queueTask = %d: %s", code, out.String())
	}
	select {
	case got := <-tasks:
		if got != "morning brief" {
			t.Fatalf("task = %q", got)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("no task arrived")
	}
}
