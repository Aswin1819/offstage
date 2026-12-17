package cli

import (
	"bytes"
	"fmt"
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
	for i := 0; i < 5; i++ {
		queueTask(e, fmt.Sprint("task ", i))
	}
	for _, want := range []string{"morning brief", "task 0", "task 1", "task 2", "task 3", "task 4"} {
		select {
		case got := <-tasks:
			if got != want {
				t.Fatalf("task = %q, want %q", got, want)
			}
		case <-time.After(2 * time.Second):
			t.Fatal("no task arrived")
		}
	}
}
