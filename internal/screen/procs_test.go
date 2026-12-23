package screen

import (
	"slices"
	"testing"
)

func TestEscapedScopes(t *testing.T) {
	const slice = "offstage-hc_a.slice"
	const app = "/user.slice/user@1000.service/offstage.slice/" + slice + "/offstage-hc_a-app-1-1.scope"
	const code = "/user.slice/user@1000.service/app.slice/app-code-10.scope"
	procs := []procEntry{
		{pid: 10, ppid: 1, start: 500, cgroup: code},                                                        // escaped main process
		{pid: 11, ppid: 10, start: 501, cgroup: app},                                                        // its child, left in the slice
		{pid: 12, ppid: 10, start: 600, cgroup: code},                                                       // started after the move
		{pid: 20, ppid: 5, start: 50, cgroup: "/user.slice/user@1000.service/app.slice/app-kitty-20.scope"}, // older than the screen
		{pid: 21, ppid: 20, start: 510, cgroup: app},
		{pid: 30, ppid: 1, start: 500, cgroup: "/user.slice/user@1000.service/app.slice/app-other-31.scope"}, // scope not named after it
		{pid: 31, ppid: 30, start: 510, cgroup: app},
		{pid: 40, ppid: 1, start: 500, cgroup: "/user.slice/user@1000.service/app.slice/app-code-40.scope"}, // another screen's app
		{pid: 41, ppid: 40, start: 510, cgroup: "/user.slice/user@1000.service/offstage.slice/offstage-hc_b.slice/x.scope"},
	}
	got := escapedScopes(procs, slice, 100)
	if !slices.Equal(got, []string{code}) {
		t.Fatalf("escapedScopes = %v, want [%s]", got, code)
	}
	if pids := scopeProcesses(procs, got); !slices.Equal(pids, []int{10, 12}) {
		t.Fatalf("scopeProcesses = %v, want [10 12]", pids)
	}
}

func TestParseProcEntry(t *testing.T) {
	stat := "42 (code (x)) S 7 42 42 0 -1 0 0 0 0 0 0 0 0 0 20 0 1 0 12345 0"
	e, ok := parseProcEntry(42, stat, "1:name=systemd:/x\n0::/app.slice/app-code-42.scope\n")
	if !ok || e.ppid != 7 || e.start != 12345 || e.cgroup != "/app.slice/app-code-42.scope" {
		t.Fatalf("parseProcEntry = %+v %v", e, ok)
	}
}
