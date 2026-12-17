package agent

import (
	"context"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// TestT3 runs the helper against a fake T3 Code: a database with one
// project and a t3 command that logs its arguments and stdin.
func TestT3(t *testing.T) {
	log := fakeT3(t)
	o := Options{Log: io.Discard, T3Hosts: map[string]string{"here": ""}}
	call := func(args map[string]any) string {
		res, isErr := t3Call(context.Background(), o, args)
		if isErr {
			t.Fatalf("%v: %v", args, res)
		}
		return res[0]["text"].(string)
	}
	if got := call(map[string]any{"action": "projects"}); !strings.Contains(got, "Archmachine  /home/u  (p1)") {
		t.Errorf("projects = %q", got)
	}
	if got := call(map[string]any{"action": "threads", "project": "archm"}); !strings.Contains(got, "t1  Fix login  [completed, waits for input]") {
		t.Errorf("threads = %q", got)
	}
	if got := call(map[string]any{"action": "attention", "hours": 1.0}); !strings.Contains(got, "Archmachine: t1") {
		t.Errorf("attention = %q", got)
	}
	call(map[string]any{"action": "send", "thread": "t1", "message": "Yes, go ahead's \"quoted\""})
	b, _ := os.ReadFile(log)
	if !strings.Contains(string(b), "thread send t1 -\nYes, go ahead's \"quoted\"") {
		t.Errorf("calls = %q", b)
	}
	if res, isErr := t3Call(context.Background(), o, map[string]any{"action": "projects", "machine": "mars"}); !isErr || !strings.Contains(res[0]["text"].(string), "here (this machine)") {
		t.Errorf("unknown machine = %v", res)
	}
}

// TestT3RemoteEmptyTitle runs the helper through a fake ssh that joins the
// arguments into one string, as ssh does, and checks that an empty title
// still reaches the helper.
func TestT3RemoteEmptyTitle(t *testing.T) {
	log := fakeT3(t)
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "ssh"), []byte("#!/bin/sh\nshift 3\nexec sh -c \"$*\"\n"), 0o755)
	t.Setenv("PATH", dir+":"+os.Getenv("PATH"))
	o := Options{Log: io.Discard, T3Hosts: map[string]string{"far": "user@far"}}
	res, isErr := t3Call(context.Background(), o, map[string]any{"action": "start", "machine": "far", "project": "Archmachine", "message": "hi"})
	if b, _ := os.ReadFile(log); isErr || !strings.Contains(string(b), "thread start p1 -\nhi") {
		t.Fatalf("empty title lost: %v %v, calls %q", isErr, res, b)
	}
}

// fakeT3 makes a fake T3 Code in a new HOME: a database with one project
// and a t3 command that logs its arguments and stdin to the returned file.
func fakeT3(t *testing.T) string {
	if _, err := exec.LookPath("python3"); err != nil {
		t.Skip("needs python3")
	}
	home := t.TempDir()
	t.Setenv("HOME", home)
	bin := filepath.Join(home, ".t3", "runtime", "versions", "0.1.9")
	os.MkdirAll(bin, 0o755)
	os.MkdirAll(filepath.Join(home, ".t3", "userdata"), 0o755)
	db := exec.Command("python3", "-c", `import sqlite3,sys
d=sqlite3.connect(sys.argv[1])
d.execute("create table projection_projects (project_id, title, workspace_root, updated_at, deleted_at, archived_at)")
d.execute("insert into projection_projects values ('p1','Archmachine','/home/u','2026-12-17',null,null)")
d.commit()`, filepath.Join(home, ".t3", "userdata", "statev2.sqlite"))
	if out, err := db.CombinedOutput(); err != nil {
		t.Fatalf("db: %v %s", err, out)
	}
	log := filepath.Join(home, "calls")
	os.WriteFile(filepath.Join(bin, "t3"), []byte(`#!/bin/sh
echo "$*" >> `+log+`
case "$2" in
list) echo '[{"threadId":"t1","title":"Fix login","status":"completed","waitingForInput":true,"updatedAt":"2026-12-17T08:00:00Z"}]';;
send|start) cat >> `+log+`; echo ok;;
esac
`), 0o755)
	return log
}
