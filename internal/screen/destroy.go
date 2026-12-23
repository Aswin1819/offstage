package screen

import (
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/hexadecimil/offstage/internal/lock"
	"github.com/hexadecimil/offstage/internal/notify"
	"github.com/hexadecimil/offstage/internal/osfeat"
	"github.com/hexadecimil/offstage/internal/registry"
	"github.com/hexadecimil/offstage/internal/session"
	"github.com/hexadecimil/offstage/internal/sysd"
	"github.com/hexadecimil/offstage/internal/winapps"
)

// Destroy closes a screen: its applications, its mirror, then cage, in that
// order so that the applications see their SIGTERM before their compositor
// is gone. Nothing here touches the human's compositor: the screen's output
// was cage's own. Ownership is checked by the caller.
func Destroy(c *Ctx, rec *registry.Screen) error {
	if rec.Version < RecordVersion {
		return destroyLegacy(c, rec)
	}
	release, err := lock.Acquire(30 * time.Second)
	if err != nil {
		return err
	}
	defer release()

	if rec.Kind == KindApps {
		// The apps share the human's desktop: close them, end the
		// processes they left, and keep the record when one survives.
		if err := winapps.End(rec); err != nil {
			return err
		}
		return registry.Delete(rec.Name)
	}
	if rec.Kind == KindHeadless {
		StopMirror(rec.Name)
		if err := destroyHeadless(rec); err != nil {
			return err
		}
		if c.Cfg.Notify {
			notify.Send("Agent screen closed", rec.Name)
		}
		return nil
	}
	CloseConn(rec.Name)
	StopMirror(rec.Name)
	killDebug(rec) // before cage: Chromium left the slice and survives it
	// Read before the slice stops: its processes are the only link to the
	// scopes that Chromium-based applications moved into.
	escaped := escapedScopes(readProcs(), sysd.SliceName(rec.Name), rec.CagePIDStart)
	signalScopes(escaped, syscall.SIGTERM)
	if sysd.Available() {
		sysd.StopScreen(rec.Name) // applications, mirror, cage, slice, reset-failed
		sysd.DisarmTimer(sysd.GCTimerName(rec.Name))
	}
	// With or without systemd, whatever still carries the screen's name
	// gets a SIGTERM, then a SIGKILL if it lingers.
	killScreenProcesses(rec.Name, syscall.SIGTERM)
	if !waitNoProcesses(rec.Name, 3*time.Second) {
		killScreenProcesses(rec.Name, syscall.SIGKILL)
		waitNoProcesses(rec.Name, time.Second)
	}
	for deadline := time.Now().Add(3 * time.Second); len(scopeProcesses(readProcs(), escaped)) > 0; time.Sleep(100 * time.Millisecond) {
		if time.Now().After(deadline) {
			signalScopes(escaped, syscall.SIGKILL)
			break
		}
	}
	_ = os.Remove(registry.InnerPath(rec.Name))
	removeProfiles(rec.Name)
	if a := osfeat.Detect(c.Cfg).Audio; a != nil {
		_ = a.Remove(rec.Name)
	}
	if err := deleteCageRecord(rec.Name); err != nil {
		return err
	}
	if c.Cfg.Notify {
		notify.Send("Agent screen closed", rec.Name)
	}
	return nil
}

// Alive reports whether a screen's cage, or the Chrome of a headless screen, still runs.
// A windows-apps screen has no process of its own and is always alive.
func Alive(rec *registry.Screen) bool {
	if rec.Kind == KindApps {
		return true
	}
	if rec.Kind == KindHeadless {
		return headlessAlive(rec)
	}
	if rec.CagePID <= 0 {
		return false
	}
	return session.PIDAlive(rec.CagePID, rec.CagePIDStart)
}

func waitNoProcesses(name string, timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for {
		if len(ScreenProcesses(name)) == 0 {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}

// ProfilePrefix is the temp directory prefix of the agent Chrome profile of
// a screen. os.MkdirTemp appends only digits to it.
func ProfilePrefix(name string) string { return "hc-chrome-" + name + "-" }

// removeProfiles deletes the Chrome profiles of a screen. The digits check
// keeps the profiles of a screen whose name extends this one.
func removeProfiles(name string) {
	for _, d := range profileDirs(name) {
		_ = os.RemoveAll(d)
	}
}

// profileDirs lists the Chrome profiles of a screen that exist.
func profileDirs(name string) []string {
	prefix := filepath.Join(os.TempDir(), ProfilePrefix(name))
	dirs, _ := filepath.Glob(prefix + "*")
	var out []string
	for _, d := range dirs {
		suffix := strings.TrimPrefix(d, prefix)
		if suffix != "" && strings.Trim(suffix, "0123456789") == "" {
			out = append(out, d)
		}
	}
	return out
}
