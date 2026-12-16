package agent

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"testing"
	"time"

	"github.com/hexadecimil/offstage/internal/mcpserver"
)

// TestStaleRefLive clicks a ref after the page changed under it: the agent
// finds the element again by role and name. It needs a Firefox window on
// en.wikipedia.org and OFFSTAGE_LIVE=1.
func TestStaleRefLive(t *testing.T) {
	if os.Getenv("OFFSTAGE_LIVE") == "" {
		t.Skip("needs OFFSTAGE_LIVE=1 and a Firefox window on Wikipedia")
	}
	out, _ := exec.Command("hyprctl", "clients", "-j").Output()
	var wins []struct{ Address, Class string }
	_ = json.Unmarshal(out, &wins)
	var win string
	for _, w := range wins {
		if w.Class == "firefox" {
			win = w.Address
		}
	}
	if win == "" {
		t.Skip("no Firefox window")
	}
	ctx := context.Background()
	cs, err := mcpserver.Connect(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	o := Options{Screen: "desktop", Window: win, Log: os.Stderr, seen: new(string), Browser: func(string) bool { return true }}
	view, err := look(ctx, cs, o)
	if err != nil {
		t.Fatal(err)
	}
	m := regexp.MustCompile(`\[(e\d+)\] link "Wikipedia The Free Encyclopedia"`).FindStringSubmatch(view)
	if m == nil {
		t.Fatalf("no logo link in view:\n%s", view)
	}
	t0 := time.Now()
	// change the page: its refs go stale
	if _, ok := call(ctx, cs, o, "steps", map[string]any{"steps": "key ctrl+l\ntype role=combobox name~\"Search with\" \"en.wikipedia.org/wiki/India\"\nkey Return"}); ok {
		t.Fatal("navigation failed")
	}
	t.Logf("navigate %v", time.Since(t0))
	time.Sleep(3 * time.Second)
	t0 = time.Now()
	*o.seen = view // the model still has the old view
	content, isErr := call(ctx, cs, o, "steps", map[string]any{"steps": "click ref=" + m[1]})
	if isErr {
		t.Fatalf("click failed: %v", content)
	}
	t.Logf("stale click with retry %v", time.Since(t0))
	t0 = time.Now()
	view, _ = waitLoaded(ctx, cs, o, 8*time.Second)
	t.Logf("wait_loaded %v", time.Since(t0))
	out, _ = exec.Command("hyprctl", "activewindow", "-j").Output()
	if !strings.Contains(string(out), "Wikipedia, the free encyclopedia") {
		t.Fatalf("not on the main page: %s", out)
	}
}
