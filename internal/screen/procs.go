package screen

import (
	"bytes"
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/hexadecimil/offstage/internal/cdp"
	"github.com/hexadecimil/offstage/internal/proc"
	"github.com/hexadecimil/offstage/internal/registry"
	"github.com/hexadecimil/offstage/internal/session"
)

// ScreenProcesses lists the processes that belong to a screen, by the
// OFFSTAGE_SCREEN variable every one of them carries: cage, the mirror,
// the applications. It is the inventory when systemd is not there to keep
// one, and the last resort after it.
func ScreenProcesses(name string) []int {
	want := []byte("OFFSTAGE_SCREEN=" + name + "\x00")
	self := os.Getpid()
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return nil
	}
	var pids []int
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil || pid == self {
			continue
		}
		env, err := os.ReadFile(filepath.Join("/proc", e.Name(), "environ"))
		if err != nil {
			continue
		}
		if bytes.Contains(env, want) {
			pids = append(pids, pid)
		}
	}
	return pids
}

// killScreenProcesses signals every process of the screen. Applications
// must see their SIGTERM before their compositor dies, so cage, the parent
// of every other process's session, is signalled last.
func killScreenProcesses(name string, sig syscall.Signal) {
	pids := ScreenProcesses(name)
	var cage int
	for _, pid := range pids {
		if cmd, err := os.ReadFile(filepath.Join("/proc", strconv.Itoa(pid), "comm")); err == nil && string(bytes.TrimSpace(cmd)) == "cage" {
			cage = pid
			continue
		}
		_ = proc.Kill(pid, sig)
	}
	if cage != 0 {
		_ = proc.Kill(cage, sig)
	}
}

type procEntry struct {
	pid, ppid int
	start     uint64 // clock ticks since boot
	cgroup    string // the cgroup v2 path
}

// readProcs lists every process with its parent, start time and cgroup.
func readProcs() []procEntry {
	entries, _ := os.ReadDir("/proc")
	var out []procEntry
	for _, e := range entries {
		pid, err := strconv.Atoi(e.Name())
		if err != nil {
			continue
		}
		stat, err1 := os.ReadFile(filepath.Join("/proc", e.Name(), "stat"))
		cg, err2 := os.ReadFile(filepath.Join("/proc", e.Name(), "cgroup"))
		if err1 != nil || err2 != nil {
			continue
		}
		if p, ok := parseProcEntry(pid, string(stat), string(cg)); ok {
			out = append(out, p)
		}
	}
	return out
}

// parseProcEntry reads the parent (field 4) and start time (field 22) of a
// /proc/<pid>/stat line and the cgroup v2 line of /proc/<pid>/cgroup.
func parseProcEntry(pid int, stat, cgroup string) (procEntry, bool) {
	i := strings.LastIndex(stat, ")")
	if i < 0 {
		return procEntry{}, false
	}
	f := strings.Fields(stat[i+1:])
	if len(f) < 20 {
		return procEntry{}, false
	}
	ppid, err1 := strconv.Atoi(f[1])
	start, err2 := strconv.ParseUint(f[19], 10, 64)
	if err1 != nil || err2 != nil {
		return procEntry{}, false
	}
	for _, line := range strings.Split(cgroup, "\n") {
		if path, ok := strings.CutPrefix(line, "0::"); ok {
			return procEntry{pid: pid, ppid: ppid, start: start, cgroup: path}, true
		}
	}
	return procEntry{}, false
}

// escapedScopes returns the cgroups that a screen's applications moved
// into. Chromium-based applications (VS Code, Chrome) move their main
// process from the screen's slice into a scope named after its PID and
// overwrite its environment, so neither the slice nor OFFSTAGE_SCREEN
// finds it. The children it started before the move stay in the slice and
// name it as their parent. A parent older than the screen (after is the
// start time of cage) is never taken.
func escapedScopes(procs []procEntry, slice string, after uint64) []string {
	byPID := make(map[int]procEntry, len(procs))
	for _, p := range procs {
		byPID[p.pid] = p
	}
	in := func(p procEntry) bool { return strings.Contains(p.cgroup, "/"+slice+"/") }
	var out []string
	for _, p := range procs {
		parent, ok := byPID[p.ppid]
		if !ok || !in(p) || in(parent) || parent.start <= after ||
			!strings.HasSuffix(parent.cgroup, "-"+strconv.Itoa(parent.pid)+".scope") || slices.Contains(out, parent.cgroup) {
			continue
		}
		out = append(out, parent.cgroup)
	}
	return out
}

// scopeProcesses lists the processes in the given cgroups.
func scopeProcesses(procs []procEntry, cgroups []string) []int {
	var pids []int
	for _, p := range procs {
		if slices.Contains(cgroups, p.cgroup) {
			pids = append(pids, p.pid)
		}
	}
	return pids
}

// signalScopes signals every process in the given cgroups.
func signalScopes(cgroups []string, sig syscall.Signal) {
	if len(cgroups) == 0 {
		return
	}
	for _, pid := range scopeProcesses(readProcs(), cgroups) {
		_ = proc.Kill(pid, sig)
	}
}

// listenInode returns the socket inode that listens on 127.0.0.1:port,
// or "" when nothing listens there.
func listenInode(port int) (string, error) {
	data, err := os.ReadFile("/proc/net/tcp")
	if err != nil {
		return "", err
	}
	local := fmt.Sprintf("0100007F:%04X", port)
	for _, line := range strings.Split(string(data), "\n")[1:] {
		f := strings.Fields(line)
		if len(f) > 9 && f[1] == local && f[3] == "0A" { // 0A is LISTEN
			return f[9], nil
		}
	}
	return "", nil
}

// holds reports whether one of the fds of pid is the socket inode.
func holds(pid int, inode string) bool {
	fds, _ := filepath.Glob(fmt.Sprintf("/proc/%d/fd/*", pid))
	target := "socket:[" + inode + "]"
	for _, fd := range fds {
		if link, err := os.Readlink(fd); err == nil && link == target {
			return true
		}
	}
	return false
}

// ListenerPID returns the PID of the process that listens on
// 127.0.0.1:port, or 0 when nothing listens there. It returns an error
// when a listener exists but its owner is not visible to this user.
// Linux only. It scans the fds of every process: call it once per port,
// not per read.
func ListenerPID(port int) (int, error) {
	inode, err := listenInode(port)
	if err != nil || inode == "" {
		return 0, err
	}
	target := "socket:[" + inode + "]"
	fds, _ := filepath.Glob("/proc/[0-9]*/fd/*")
	for _, fd := range fds {
		if link, err := os.Readlink(fd); err == nil && link == target {
			return strconv.Atoi(strings.Split(fd, "/")[2])
		}
	}
	return 0, fmt.Errorf("the owner of 127.0.0.1:%d is not visible", port)
}

// OwnsPort reports whether the process recorded as the owner of
// rec.DebugPort still listens on it: same PID, same start time. It reads
// only that process's fds. A headless screen owns its port while its Chrome runs.
func OwnsPort(rec *registry.Screen) bool {
	if rec.Kind == KindHeadless { // its Chrome owns the port while it runs
		return rec.DebugPort > 0 && headlessAlive(rec)
	}
	if rec.DebugPID <= 0 || rec.DebugPIDStart == 0 {
		return false
	}
	inode, err := listenInode(rec.DebugPort)
	if err != nil || inode == "" || !holds(rec.DebugPID, inode) {
		return false
	}
	st, err := session.ProcStart(rec.DebugPID)
	return err == nil && st == rec.DebugPIDStart
}

// killDebug stops the process recorded as the owner of the DevTools port
// when it is still the same process. It asks the browser to close through
// DevTools first: Chrome then flushes its cookies to the profile before it
// exits, and a SIGTERM stops it before that flush. After up to 5 s it falls
// back to SIGTERM, up to 2 s, then SIGKILL.
// Chromium leaves the screen's cgroup and environment, so
// killScreenProcesses misses it.
func killDebug(rec *registry.Screen) {
	alive := func() bool {
		st, err := session.ProcStart(rec.DebugPID)
		return err == nil && st == rec.DebugPIDStart
	}
	if rec.DebugPID <= 0 || rec.DebugPIDStart == 0 || !alive() {
		return
	}
	if closeBrowser(rec.DebugPort) {
		for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
			if !alive() || zombie(rec.DebugPID) {
				return
			}
		}
	}
	_ = proc.Kill(rec.DebugPID, syscall.SIGTERM)
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if !alive() || zombie(rec.DebugPID) {
			return
		}
	}
	_ = proc.Kill(rec.DebugPID, syscall.SIGKILL)
}

// closeBrowser sends Browser.close to the DevTools port and reports whether
// the browser accepted it.
func closeBrowser(port int) bool {
	if port == 0 {
		return false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	c, err := cdp.Dial(ctx, port, nil)
	if err != nil {
		return false
	}
	defer c.Close()
	_, err = c.Call(ctx, "", "Browser.close", nil)
	return err == nil
}

// zombie reports whether pid has exited and waits for its parent to reap it.
func zombie(pid int) bool {
	data, err := os.ReadFile(fmt.Sprintf("/proc/%d/stat", pid))
	if err != nil {
		return false
	}
	s := string(data)
	i := strings.LastIndex(s, ")")
	return i >= 0 && strings.HasPrefix(s[i+1:], " Z")
}
