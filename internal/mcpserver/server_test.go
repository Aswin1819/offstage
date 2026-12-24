package mcpserver

import (
	"context"
	"encoding/json"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/hexadecimil/offstage/internal/config"
	"github.com/hexadecimil/offstage/internal/notifyd"
	"github.com/hexadecimil/offstage/internal/perceive"
	"github.com/hexadecimil/offstage/internal/registry"
	"github.com/hexadecimil/offstage/internal/screen"
)

// connect lists every tool: the tests call the low-level ones that the default core profile hides.
func connect(t *testing.T) *mcp.ClientSession {
	cfg := config.Default()
	cfg.Tools = "all"
	return connectCfg(t, cfg)
}

func connectCfg(t *testing.T, cfg config.Config) *mcp.ClientSession {
	t.Helper()
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	srv := newServer(cfg).mcpServer()
	if _, err := srv.Connect(ctx, st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

func text(res *mcp.CallToolResult) string {
	var b strings.Builder
	for _, c := range res.Content {
		if tc, ok := c.(*mcp.TextContent); ok {
			b.WriteString(tc.Text)
		}
	}
	return b.String()
}

func TestToolsRegistered(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	cs := connect(t)
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"screen_create", "screen_destroy", "screen_list", "mirror", "app_launch", "app_close", "windows",
		"screenshot", "click", "double_click", "move", "scroll", "drag", "type", "key", "wait", "batch", "setup",
		"record_start", "record_stop", "clipboard_get", "clipboard_set", "read_selection",
		"desktop_windows", "desktop_focus", "desktop_move", "desktop_type", "desktop_key", "desktop_workspace",
		"snapshot", "act", "steps", "find", "watch", "read_page", "notify_list", "notify_act", "notify_wait", "report_issue", "browser_save_test", "task_create", "task_inspect", "task_launch", "task_close", "task_wait", "condition_wait", "condition_cursor", "task_timeline", "checkpoint_capture", "checkpoint_compare"}
	got := map[string]*mcp.Tool{}
	for _, tl := range res.Tools {
		got[tl.Name] = tl
	}
	for _, name := range want {
		if got[name] == nil {
			t.Errorf("tool %s missing", name)
		}
	}
	if len(res.Tools) != len(want) {
		t.Errorf("%d tools, want %d", len(res.Tools), len(want))
	}
	// x and y are required for click, screen is not (cahier F14).
	schema, _ := got["click"].InputSchema.(map[string]any)
	req, _ := schema["required"].([]any)
	var reqs []string
	for _, r := range req {
		reqs = append(reqs, r.(string))
	}
	joined := strings.Join(reqs, ",")
	if !strings.Contains(joined, "x") || !strings.Contains(joined, "y") || strings.Contains(joined, "screen") {
		t.Errorf("click required = %v", reqs)
	}
}

func TestScreenListEmpty(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	cs := connect(t)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "screen_list", Arguments: map[string]any{}})
	if err != nil {
		t.Fatal(err)
	}
	if res.IsError || strings.TrimSpace(text(res)) != "[]" {
		t.Errorf("screen_list: isError=%v text=%q", res.IsError, text(res))
	}
}

// A screen needs no Hyprland any more: without one, an action on a screen
// that does not exist is an ordinary not-found tool error, not a protocol
// error.
func TestActionWithoutHyprlandIsToolError(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("HYPRLAND_INSTANCE_SIGNATURE", "")
	cs := connect(t)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "click", Arguments: map[string]any{"x": 1, "y": 2}})
	if err != nil {
		t.Fatalf("protocol error instead of tool error: %v", err)
	}
	if !res.IsError || !strings.Contains(text(res), "screen_not_found") {
		t.Errorf("isError=%v text=%q", res.IsError, text(res))
	}
}

func TestInvalidArgumentsAreRejected(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	cs := connect(t)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "click", Arguments: map[string]any{"x": 1}})
	if err == nil && !res.IsError {
		t.Error("missing y should be rejected")
	}
}

func TestPerceiveToolsListed(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	res, err := connect(t).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, tl := range res.Tools {
		got[tl.Name] = true
	}
	for _, name := range []string{"snapshot", "act", "find", "read_page"} {
		if !got[name] {
			t.Errorf("tool %s missing", name)
		}
	}
}

func TestSnapshotUnknownScreen(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("HYPRLAND_INSTANCE_SIGNATURE", "")
	res, err := connect(t).CallTool(context.Background(), &mcp.CallToolParams{Name: "snapshot", Arguments: map[string]any{"screen": "nope"}})
	if err != nil {
		t.Fatalf("protocol error instead of tool error: %v", err)
	}
	if !res.IsError || !strings.Contains(text(res), "screen_not_found") {
		t.Errorf("isError=%v text=%q", res.IsError, text(res))
	}
}

func TestActMissingRef(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	res, err := connect(t).CallTool(context.Background(), &mcp.CallToolParams{Name: "act", Arguments: map[string]any{"op": "click"}})
	msg := ""
	if err != nil {
		msg = err.Error()
	} else if res.IsError {
		msg = text(res)
	}
	if !strings.Contains(msg, "ref") {
		t.Errorf("act without ref: err=%v text=%q", err, msg)
	}
}

func TestSnapshotBadMode(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	res, err := connect(t).CallTool(context.Background(), &mcp.CallToolParams{Name: "snapshot", Arguments: map[string]any{"mode": "tiny"}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(text(res), "unknown mode") {
		t.Errorf("isError=%v text=%q", res.IsError, text(res))
	}
}

// screenDestroy needs a live screen, so this tests the table key and
// dropTable, which screenDestroy calls.
func TestTablePerScreenInstance(t *testing.T) {
	s := newServer(config.Default())
	a := &registry.Screen{Name: "hc-1", CreatedAt: time.Unix(1, 0)}
	b := &registry.Screen{Name: "hc-1", CreatedAt: time.Unix(2, 0)}
	ta := s.table(a)
	if s.table(a) != ta {
		t.Error("same screen, new table")
	}
	if s.table(b) == ta {
		t.Error("reused name inherits the old table")
	}
	s.dropTable(a)
	if _, ok := s.tables[tableKey(a)]; ok {
		t.Error("dropTable left the table")
	}
	if _, ok := s.tables[tableKey(b)]; !ok {
		t.Error("dropTable removed another screen's table")
	}
}

func TestDesktopTablesAreSeparate(t *testing.T) {
	s := newServer(config.Default())
	s.tableAt(desktopKey("0xa")).Assign([]perceive.Node{{Key: "atspi:1:/b", Role: "button", Name: "Back"}})
	if _, ok := s.tableAt(desktopKey("0xa")).Lookup("e1"); !ok {
		t.Fatal("e1 unknown on its own table")
	}
	for _, tb := range []*perceive.Table{
		s.tableAt(desktopKey("0xb")),
		s.tableAt(desktopKey("")),
		s.table(&registry.Screen{Name: "hc-1", CreatedAt: time.Unix(1, 0)}),
	} {
		if _, ok := tb.Lookup("e1"); ok {
			t.Error("a ref from desktop:0xa resolves on another table")
		}
	}
}

func TestFindInvalidRegexp(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	res, err := connect(t).CallTool(context.Background(), &mcp.CallToolParams{Name: "find", Arguments: map[string]any{"text": "("}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(text(res), "regular expression") {
		t.Errorf("isError=%v text=%q", res.IsError, text(res))
	}
}

func TestDesktopRefusedByScreenTools(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	cs := connect(t)
	for _, c := range []struct {
		tool string
		args map[string]any
		hint string
	}{
		{"key", map[string]any{"keys": []string{"Return"}}, "desktop_key"},
		{"type", map[string]any{"text": "a"}, "desktop_type"},
		{"windows", nil, "desktop_windows"},
		{"wait", map[string]any{"ms": 1}, "no desktop"},
		{"batch", map[string]any{"actions": []any{}}, "desktop_"},
		{"app_close", map[string]any{"toplevel": 1}, "no desktop"},
		{"clipboard_get", nil, "no desktop"},
		{"clipboard_set", map[string]any{"text": "a"}, "no desktop"},
		{"read_selection", nil, "no desktop"},
		{"mirror", nil, "no desktop"},
		{"screen_create", nil, "reserved"},
	} {
		args := map[string]any{"screen": "desktop"}
		if c.tool == "screen_create" {
			args = map[string]any{"name": "desktop"}
		}
		for k, v := range c.args {
			args[k] = v
		}
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: c.tool, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", c.tool, err)
		}
		got := text(res)
		if !res.IsError || !strings.Contains(got, c.hint) {
			t.Errorf("%s: isError=%v text=%q, want %q", c.tool, res.IsError, got, c.hint)
		}
		if c.tool != "screen_create" && !strings.Contains(got, "unsupported_input") {
			t.Errorf("%s: %q, want unsupported_input", c.tool, got)
		}
	}
}

func TestWindowRefusedOnAgentScreen(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	cs := connect(t)
	xy := map[string]any{"x": 1, "y": 1}
	for tool, args := range map[string]map[string]any{
		"click": xy, "double_click": xy, "move": xy, "screenshot": {},
		"scroll": {"x": 1, "y": 1, "direction": "down"},
		"drag":   {"x1": 1, "y1": 1, "x2": 2, "y2": 2},
	} {
		args = maps.Clone(args)
		args["screen"], args["window"] = "hc1", "0xa"
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: tool, Arguments: args})
		if err != nil {
			t.Fatalf("%s: %v", tool, err)
		}
		if !res.IsError || !strings.Contains(text(res), "window applies to screen desktop only") {
			t.Errorf("%s: isError=%v text=%q", tool, res.IsError, text(res))
		}
	}
}

func TestDesktopLaunchRefusesDebug(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	res, err := connect(t).CallTool(context.Background(), &mcp.CallToolParams{Name: "app_launch",
		Arguments: map[string]any{"screen": "desktop", "command": []string{"chromium"}, "debug": true}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(text(res), "unsupported_input") {
		t.Errorf("isError=%v text=%q", res.IsError, text(res))
	}
}

func TestActRefusesNotLatest(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	path := filepath.Join(t.TempDir(), "n.jsonl")
	t.Setenv("OFFSTAGE_NOTIFY_FILE", path)
	now := time.Now()
	for _, e := range []notifyd.Entry{
		{ID: 1, Event: "notify", Actions: []string{"ok", "OK"}, Time: now},
		{ID: 2, Event: "notify", Actions: []string{"ok", "OK"}, Time: now.Add(time.Second)},
	} {
		if err := notifyd.Append(path, e); err != nil {
			t.Fatal(err)
		}
	}
	res, err := connect(t).CallTool(context.Background(), &mcp.CallToolParams{Name: "notify_act", Arguments: map[string]any{"id": 1, "action": "ok"}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(text(res), "no_action") {
		t.Errorf("isError=%v text=%q", res.IsError, text(res))
	}
}

func TestNotifydDown(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("OFFSTAGE_NOTIFY_FILE", filepath.Join(t.TempDir(), "missing.jsonl"))
	cs := connect(t)
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"notify_list", map[string]any{}},
		{"notify_act", map[string]any{"id": 1}},
		{"notify_wait", map[string]any{"timeout_ms": 0}},
	} {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: c.tool, Arguments: c.args})
		if err != nil {
			t.Fatalf("%s: %v", c.tool, err)
		}
		if !res.IsError || !strings.Contains(text(res), "notifyd_down") {
			t.Errorf("%s: isError=%v text=%q", c.tool, res.IsError, text(res))
		}
	}
}

func TestShotResultPath(t *testing.T) {
	cache := t.TempDir()
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("LocalAppData", cache) // the cache directory on Windows
	res := &screen.ShotResult{Data: []byte("png-bytes"), MIME: "image/png", Width: 4, Height: 3, Scale: 1}

	inline, err := shotResult(res, "hc1", "", nil)
	if err != nil || len(inline.Content) != 2 {
		t.Fatalf("no path: err=%v content=%d, want the image plus geometry", err, len(inline.Content))
	}

	explicit := filepath.Join(t.TempDir(), "a", "b", "x.png")
	for _, path := range []string{explicit, "auto"} {
		out, err := shotResult(res, "hc1", path, nil)
		if err != nil {
			t.Fatal(err)
		}
		if len(out.Content) != 1 {
			t.Fatalf("path %q: %d content items, want text only", path, len(out.Content))
		}
		var got struct{ Path string }
		if err := json.Unmarshal([]byte(text(out)), &got); err != nil {
			t.Fatal(err)
		}
		if path == "auto" {
			if want := filepath.Join(cache, "offstage", "shots", "hc1-"); !strings.HasPrefix(got.Path, want) || !strings.HasSuffix(got.Path, ".png") {
				t.Errorf("auto path %q, want prefix %q and .png", got.Path, want)
			}
		} else if got.Path != explicit {
			t.Errorf("path %q, want %q", got.Path, explicit)
		}
		if b, err := os.ReadFile(got.Path); err != nil || string(b) != "png-bytes" {
			t.Errorf("file %q: %q, %v", got.Path, b, err)
		}
	}
}

func TestToolCallsAreAudited(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	cs := connect(t)
	ctx := context.Background()
	secret := "hunter2-SECRET"
	for _, c := range []struct {
		tool string
		args map[string]any
	}{
		{"click", map[string]any{"screen": "nope", "x": 1, "y": 2}},
		{"key", map[string]any{"screen": "nope", "keys": []string{"Return"}}},
		{"type", map[string]any{"screen": "nope", "text": secret}},
		{"screen_list", map[string]any{}},
	} {
		if _, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: c.tool, Arguments: c.args}); err != nil {
			t.Fatal(err)
		}
	}
	raw, err := os.ReadFile(filepath.Join(os.Getenv("XDG_STATE_HOME"), "offstage", "actions.jsonl"))
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), secret) {
		t.Fatalf("typed text leaked: %s", raw)
	}
	ls := strings.Split(strings.TrimSpace(string(raw)), "\n")
	if len(ls) != 4 {
		t.Fatalf("%d lines: %s", len(ls), raw)
	}
	for i, tool := range []string{"click", "key", "type", "screen_list"} {
		var e map[string]any
		json.Unmarshal([]byte(ls[i]), &e)
		if e["tool"] != tool {
			t.Errorf("line %d tool %v, want %s", i, e["tool"], tool)
		}
		wantErr := tool != "screen_list"
		if (e["error"] != nil) != wantErr {
			t.Errorf("line %d error %v", i, e["error"])
		}
	}
	if !strings.Contains(ls[0], `"error":"screen_not_found"`) {
		t.Errorf("click line lacks the error code: %s", ls[0])
	}
}

// TestMain keeps the tests away from the real action log.
func TestMain(m *testing.M) {
	dir, err := os.MkdirTemp("", "offstage-state")
	if err != nil {
		panic(err)
	}
	os.Setenv("XDG_STATE_HOME", dir)
	autoEnabled = false // tests of automatic reports turn it on
	code := m.Run()
	os.RemoveAll(dir)
	os.Exit(code)
}

func TestReadPageRefusesDesktop(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	res, err := connect(t).CallTool(context.Background(), &mcp.CallToolParams{Name: "read_page", Arguments: map[string]any{"screen": "desktop"}})
	if err != nil {
		t.Fatal(err)
	}
	if !res.IsError || !strings.Contains(text(res), "agent screens") {
		t.Errorf("isError=%v text=%q", res.IsError, text(res))
	}
}
