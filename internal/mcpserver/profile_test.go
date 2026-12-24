package mcpserver

import (
	"context"
	"encoding/json"
	"slices"
	"testing"
	"time"

	"github.com/hexadecimil/offstage/internal/bare"
	"github.com/hexadecimil/offstage/internal/config"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// listWithBare lists the tools of a server that has the native tools and
// the proxied Bare tools. It skips when Bare is not installed.
func listWithBare(t *testing.T, tools string) (names []string, chars int) {
	t.Helper()
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	if _, err := bare.Find(); err != nil {
		t.Skip(err)
	}
	cfg := config.Default()
	cfg.Tools = tools
	s := newServer(cfg)
	srv := s.mcpServer()
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.registerBare(ctx, srv); err != nil {
		t.Fatal(err)
	}
	defer s.closeBare()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := srv.Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, nil).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	res, err := cs.ListTools(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(res)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range res.Tools {
		names = append(names, tl.Name)
	}
	return names, len(raw)
}

func TestToolProfiles(t *testing.T) {
	all, allChars := listWithBare(t, "all")
	core, coreChars := listWithBare(t, "core")
	t.Logf("tools/list: all=%d tools %d chars, core=%d tools %d chars", len(all), allChars, len(core), coreChars)
	for _, name := range coreHidden {
		if !slices.Contains(all, name) {
			t.Errorf("hidden name %s is not a tool in the all profile", name)
		}
		if slices.Contains(core, name) {
			t.Errorf("core still lists %s", name)
		}
	}
	for _, name := range []string{"act", "steps", "snapshot", "find", "screen_create", "app_launch",
		"browser_open", "browser_act", "browser_snapshot", "browser_run_steps"} {
		if !slices.Contains(core, name) {
			t.Errorf("core lacks %s", name)
		}
	}
	if len(all)-len(core) != len(coreHidden) {
		t.Errorf("core hides %d tools, want %d", len(all)-len(core), len(coreHidden))
	}
	if coreChars >= allChars {
		t.Errorf("core is not smaller: %d >= %d chars", coreChars, allChars)
	}
}

// The native filter needs no Bare: all lists the low-level tools, the default (core) does not.
func TestNativeProfile(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	cfg := config.Default()
	if got := toolNames(t); !slices.Contains(got, "click") || !slices.Contains(got, "mirror") {
		t.Errorf("all lacks click or mirror: %v", got)
	}
	res, err := connectCfg(t, cfg).ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, tl := range res.Tools {
		if slices.Contains(coreHidden, tl.Name) {
			t.Errorf("core lists %s", tl.Name)
		}
	}
	if len(res.Tools) == 0 {
		t.Error("core lists no tools")
	}
}

// The lean profile starts with one tool, and load_tools adds a group and
// tells the client.
func TestLeanProfile(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	cfg := config.Default()
	cfg.Tools = "lean"
	ctx := context.Background()
	st, ct := mcp.NewInMemoryTransports()
	ss, err := newServer(cfg).mcpServer().Connect(ctx, st, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer ss.Close()
	changed := make(chan struct{}, 8)
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "0"}, &mcp.ClientOptions{
		ToolListChangedHandler: func(context.Context, *mcp.ToolListChangedRequest) { changed <- struct{}{} },
	}).Connect(ctx, ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	list := func() (names []string) {
		res, err := cs.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, tl := range res.Tools {
			names = append(names, tl.Name)
		}
		return names
	}
	if got := list(); !slices.Equal(got, []string{loadTools}) {
		t.Fatalf("first list = %v, want load_tools only", got)
	}
	call := func(groups ...string) *mcp.CallToolResult {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: loadTools, Arguments: map[string]any{"groups": groups}})
		if err != nil {
			t.Fatal(err)
		}
		return res
	}
	for len(changed) > 0 {
		<-changed
	}
	if res := call("screen"); res.IsError {
		t.Fatal(textResultText(res))
	}
	select {
	case <-changed:
	case <-time.After(5 * time.Second):
		t.Error("the client was not told that the list changed")
	}
	got := list()
	for _, name := range []string{loadTools, "screen_create", "snapshot", "act", "steps"} {
		if !slices.Contains(got, name) {
			t.Errorf("after screen, the list lacks %s: %v", name, got)
		}
	}
	if slices.Contains(got, "mirror") {
		t.Error("mirror is listed, but the group more is not loaded")
	}
	if !call("nope").IsError || !call().IsError {
		t.Error("an unknown or empty group gave no error")
	}
}

// A renamed tool must not fall out of its group without notice.
func TestLeanGroupsNameRealTools(t *testing.T) {
	all, _ := listWithBare(t, "all")
	for _, g := range leanGroups {
		for _, name := range g.tools {
			if !slices.Contains(all, name) && available(name) {
				t.Errorf("group %s names %s, which is no tool", g.name, name)
			}
		}
	}
	core, coreChars := listWithBare(t, "core")
	lean, leanChars := listWithBare(t, "lean")
	t.Logf("tools/list: core=%d tools %d chars, lean=%d tools %d chars", len(core), coreChars, len(lean), leanChars)
	if leanChars*20 > coreChars {
		t.Errorf("the lean list has %d chars, core has %d", leanChars, coreChars)
	}
}
