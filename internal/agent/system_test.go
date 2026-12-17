package agent

import (
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSystem(t *testing.T) {
	dir := t.TempDir()
	notes := filepath.Join(dir, "system.md")
	os.WriteFile(notes, []byte("# Machine\nintro\n\n## Audio\nHeadphones: Sony WH-1000XM5, pair with bluetoothctl connect AA:BB\n\n## Printers\nNone.\n"), 0o600)
	o := Options{Log: io.Discard, SystemFiles: []string{notes}, Howtos: filepath.Join(dir, "howto")}
	text := func(args map[string]any) string {
		res, isErr := systemCall(o, args)
		if isErr {
			t.Fatalf("%v: %v", args, res)
		}
		return res[0]["text"].(string)
	}
	if got := text(map[string]any{"words": "sony headphones"}); !strings.Contains(got, "bluetoothctl connect AA:BB") || strings.Contains(got, "Printers") {
		t.Fatalf("search = %q", got)
	}
	text(map[string]any{"action": "save_howto", "name": "Open the VPN", "text": "Run vpn-up, then check with ip a that tun0 is up."})
	if got := text(map[string]any{"words": "vpn tun0"}); !strings.Contains(got, "[open-the-vpn.md] # Open the VPN") {
		t.Fatalf("how-to search = %q", got)
	}
	if idx := o.systemIndex(); !strings.Contains(idx, "system: Machine; Audio; Printers") || !strings.Contains(idx, "open-the-vpn: Open the VPN") {
		t.Fatalf("index = %q", idx)
	}
	if got := text(map[string]any{"words": "nothing-like-this"}); !strings.HasPrefix(got, "Nothing about that") {
		t.Fatalf("miss = %q", got)
	}
}

func TestSystemLongSection(t *testing.T) {
	dir := t.TempDir()
	f := filepath.Join(dir, "inventory.md")
	long := "## Apps\n" + strings.Repeat("Some App: some-app\n", 200) + "Firefox: firefox\n"
	os.WriteFile(f, []byte(long), 0o600)
	res, _ := systemCall(Options{Log: io.Discard, SystemFiles: []string{f}}, map[string]any{"words": "firefox"})
	got := res[0]["text"].(string)
	if !strings.Contains(got, "Firefox: firefox") || strings.Contains(got, "Some App") {
		t.Fatalf("long section = %q", got)
	}
}

func TestSystemReadOnly(t *testing.T) {
	if readOnlyRefusal("system", map[string]any{"action": "save_howto"}) == "" || readOnlyRefusal("system", map[string]any{"words": "audio"}) != "" {
		t.Fatal("read-only task must search but not save how-tos")
	}
}
