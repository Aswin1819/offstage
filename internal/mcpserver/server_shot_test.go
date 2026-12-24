package mcpserver

import (
	"bytes"
	"context"
	"encoding/json"
	"image"
	"image/png"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/hexadecimil/offstage/internal/config"
	"github.com/hexadecimil/offstage/internal/perceive"
	"github.com/hexadecimil/offstage/internal/screen"
)

func TestMarksKeepControls(t *testing.T) {
	n := func(key, ref, role string) perceive.Node {
		return perceive.Node{Key: key, Ref: ref, Role: role, X: 50, Y: 40, W: 20, H: 10}
	}
	off, noBox := n("a", "e8", "button"), n("b", "e9", "button")
	off.Offscreen, noBox.W = true, 0
	got := marks([]perceive.Node{n("k", "e1", "button"), n("m", "e2", "main"), n("h", "e3", "heading"), n("ocr:0", "o1", "text"), off, noBox}, 0)
	if len(got) != 2 || got[0].Label != "e1" || got[1].Label != "o1" || got[0].Box != image.Rect(40, 35, 60, 45) {
		t.Errorf("marks %+v", got)
	}
	// Two windows of one windows-apps screen have their own coordinates.
	got = marks([]perceive.Node{n("uia:1f:1", "e1", "button"), n("uia:2a:1", "e2", "button")}, 0x2a)
	if len(got) != 1 || got[0].Label != "e2" {
		t.Errorf("window marks %+v", got)
	}
}

func TestRefRegion(t *testing.T) {
	r, err := refRegion("e1", perceive.Node{X: 10, Y: 100, W: 20, H: 10})
	if err != nil || *r != (screen.Rect{X: 0, Y: 79, W: 36, H: 42}) {
		t.Errorf("%+v %v", r, err)
	}
	for _, n := range []perceive.Node{{X: 1, Y: 1}, {W: 5, H: 5, Offscreen: true}, {W: 5, H: 5, ActionOnly: true}} {
		if _, err := refRegion("e1", n); err == nil {
			t.Errorf("%+v: no error", n)
		}
	}
}

func TestCompareShot(t *testing.T) {
	s := &Server{}
	a, b := image.NewRGBA(image.Rect(0, 0, 100, 100)), image.NewRGBA(image.Rect(0, 0, 100, 100))
	for y := 40; y < 50; y++ {
		for x := 30; x < 60; x++ {
			b.Pix[b.PixOffset(x, y)] = 200
		}
	}
	if same, r := s.compareShot("k", "v", a, nil); same || r != nil {
		t.Error("a first shot has nothing to compare with")
	}
	s.keepShot("k", "v", a)
	if same, _ := s.compareShot("k", "v", a, nil); !same {
		t.Error("the same frame is not the same")
	}
	want := screen.Rect{X: 30, Y: 40, W: 30, H: 10}
	if same, r := s.compareShot("k", "v", b, nil); same || r == nil || *r != want {
		t.Errorf("changed %v %+v", same, r)
	}
	if same, r := s.compareShot("k", "v", b, &screen.Rect{X: 20, Y: 20, W: 50, H: 50}); same || r == nil || *r != want {
		t.Errorf("changed in a region %v %+v: want screen pixels", same, r)
	}
	if same, _ := s.compareShot("k", "v", b, &screen.Rect{X: 0, Y: 0, W: 20, H: 20}); !same {
		t.Error("a change outside the region counts")
	}
	if same, _ := s.compareShot("k", "other", a, nil); same {
		t.Error("another view compares")
	}
}

const agentPage = `<!doctype html><title>Checkout</title><style>body{margin:20px;font:16px sans-serif}form{margin:20px 0}</style>
<form aria-label="Shipping"><label>Street <input value="Old street 1"></label> <button type=button onclick="out.textContent='shipping:'+document.querySelectorAll('input')[0].value">Save</button></form>
<form aria-label="Billing"><label>Street <input value="Old street 2"></label> <button type=button onclick="out.textContent='billing:'+document.querySelectorAll('input')[1].value">Save</button></form>
<p id=out role=status>none</p>`

// The agent features together, through the MCP tools, on a real page.
func TestAgentFeaturesOnChrome(t *testing.T) {
	requireChrome(t)
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	web := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("content-type", "text/html")
		w.Write([]byte(agentPage))
	}))
	t.Cleanup(web.Close)
	cfg := config.Default()
	cfg.Tools = "all"
	s := newServer(cfg)
	cs := connectServer(t, s)
	rec := createHeadlessScreen(t, cs)
	openNativeTestPage(t, s, rec, web.URL)
	call := func(name string, args map[string]any) *mcp.CallToolResult {
		t.Helper()
		args["screen"] = rec.Name
		return hcall(t, cs, name, args)
	}
	ok := func(res *mcp.CallToolResult) string {
		t.Helper()
		if res.IsError {
			t.Fatal(text(res))
		}
		return text(res)
	}
	shot := func(res *mcp.CallToolResult) (image.Image, map[string]any) {
		t.Helper()
		ok(res)
		var g map[string]any
		if err := json.Unmarshal([]byte(text(res)), &g); err != nil {
			t.Fatal(err)
		}
		for _, c := range res.Content {
			if ic, is := c.(*mcp.ImageContent); is {
				m, err := png.Decode(bytes.NewReader(ic.Data))
				if err != nil {
					t.Fatal(err)
				}
				if dir := os.Getenv("OFFSTAGE_TEST_SHOTS"); dir != "" { // to look at them
					os.WriteFile(filepath.Join(dir, strings.ReplaceAll(t.Name(), "/", "-")+"-"+regexp.MustCompile(`\W+`).ReplaceAllString(text(res), "")[:40]+".png"), ic.Data, 0o600)
				}
				return m, g
			}
		}
		return nil, g
	}

	snap := ok(call("snapshot", map[string]any{}))

	// A locator that fits both forms fails and names the way out.
	if out := text(call("steps", map[string]any{"steps": `click role=button name="Save"`})); !strings.Contains(out, `in="Billing"`) || !strings.Contains(out, "passed 0 of 1 steps") {
		t.Errorf("ambiguous: %s", out)
	}
	// fill replaces, in= picks the form, try skips the banner that is not there.
	out := ok(call("steps", map[string]any{"steps": `try click name="Accept cookies"
fill role=textbox in="Billing" "New street 2"
click role=button name="Save" in="Billing"
expect name="billing:New street 2" visible
fill role=textbox nth=1 "New street 1"
click role=button name="Save" nth=1
expect name="shipping:New street 1" visible`}))
	if !strings.HasPrefix(out, "ok (7 steps") || !strings.HasSuffix(out, "line 1") {
		t.Errorf("steps: %s", out)
	}
	if out = ok(call("find", map[string]any{"text": "Sav$"})); !strings.HasPrefix(out, "matches=0\nnearest: button \"Save\"") {
		t.Errorf("find: %s", out)
	}
	// rev 1 still answers after a second snapshot.
	ok(call("snapshot", map[string]any{}))
	if out = ok(call("snapshot", map[string]any{"since": 1})); !strings.Contains(out, "New street 2") || strings.Contains(out, "unknown rev") {
		t.Errorf("since 1: %s", out)
	}

	full, g := shot(call("screenshot", map[string]any{"cursor": false, "if_changed": true}))
	if full == nil || g["changed_region"] != nil {
		t.Fatalf("first shot: %v", g)
	}
	if m, g := shot(call("screenshot", map[string]any{"cursor": false, "if_changed": true})); m != nil || g["unchanged"] != true {
		t.Errorf("still page: %v", g)
	}
	evalNativeTestPage(t, s, rec, `out.textContent = "something else entirely"`)
	if m, g := shot(call("screenshot", map[string]any{"cursor": false, "if_changed": true})); m == nil || g["changed_region"] == nil {
		t.Errorf("changed page: %v", g)
	}

	marked, g := shot(call("screenshot", map[string]any{"annotate": true, "cursor": false}))
	if g["annotated"] != float64(4) || marked.Bounds() != full.Bounds() {
		t.Errorf("annotate: %v", g)
	}
	ref := regexp.MustCompile(`\[(e\d+)\] button "Save"`).FindStringSubmatch(snap)
	if ref == nil {
		t.Fatalf("no Save in %s", snap)
	}
	crop, g := shot(call("screenshot", map[string]any{"ref": ref[1]}))
	if b := crop.Bounds(); b.Dx() < 40 || b.Dx() > 200 || b.Dy() > 100 {
		t.Errorf("ref shot is %v (%v)", b, g)
	}
	for _, bad := range []map[string]any{{"ref": "e999"}, {"ref": ref[1], "region": map[string]any{"x": 0, "y": 0, "w": 9, "h": 9}}} {
		if res := call("screenshot", bad); !res.IsError {
			t.Errorf("%v: no error", bad)
		}
	}
}

func connectServer(t *testing.T, s *Server) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	if _, err := s.mcpServer().Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}
