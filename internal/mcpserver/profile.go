package mcpserver

import (
	"context"
	"fmt"
	"slices"
	"strings"
	"sync"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// coreHidden lists the tools the core profile (the default) does not
// register. They are low-level; act, steps and browser_act cover their use.
// click stays for a canvas with no refs, mirror for a human who asks to
// watch, and browser_eval because the instructions name it.
var coreHidden = []string{
	"double_click", "move", "type", "key", "scroll", "drag", "batch",
	"browser_route", "browser_emulate", "browser_storage",
	"browser_downloads", "browser_notifications", "browser_links",
}

// applyProfile removes the tools that the configured profile hides. Names
// that are not registered are ignored.
func (s *Server) applyProfile(srv *mcp.Server) {
	if s.cfg.Tools == "core" {
		srv.RemoveTools(coreHidden...)
	}
}

const loadTools = "load_tools"

// leanInstructions goes before the instructions, which name tools that the
// lean profile does not list yet.
const leanInstructions = "Offstage lists its tools on demand: call load_tools with the groups you need first.\n"

// leanGroups are the groups of the lean profile. A tool that is in none of
// them is in the group more.
var leanGroups = []struct {
	name, use string
	tools     []string
}{
	{"browser", "drive a web page", []string{"browser_open", "browser_act", "browser_snapshot", "browser_find",
		"browser_read", "browser_screenshot", "browser_eval", "browser_close"}},
	{"browser_debug", "console, network and page errors", []string{"browser_console", "browser_network", "browser_diagnose"}},
	{"browser_test", "scripted runs, saved tests, login state", []string{"browser_step", "browser_run_steps", "browser_run_suite",
		"browser_save_test", "browser_save_state", "browser_ensure_session", "browser_sessions"}},
	{"screen", "native apps and headed Chrome", []string{"screen_create", "screen_destroy", "screen_list", "app_launch", "app_close",
		"chrome_navigate", "snapshot", "act", "find", "steps", "screenshot", "click", "wait", "windows"}},
}

const moreGroup = "more"

func leanGroup(tool string) string {
	for _, g := range leanGroups {
		if slices.Contains(g.tools, tool) {
			return g.name
		}
	}
	return moreGroup
}

// lean is the state of the lean profile. Every tool stays registered, so that
// a client with an old list can still call it; only tools/list is shorter.
type lean struct {
	srv *mcp.Server

	mu     sync.Mutex
	loaded map[string]bool // by group
}

type loadIn struct {
	Groups []string `json:"groups" jsonschema:"browser, browser_debug, browser_test, screen, more"`
}

// addLean gives srv the load_tools tool and the short list.
func addLean(srv *mcp.Server) {
	l := &lean{srv: srv, loaded: map[string]bool{}}
	srv.AddReceivingMiddleware(l.middleware)
	l.register()
}

// register adds load_tools. The SDK tells the client that the list changed
// when a tool is added, also when it replaces one, so load calls it again.
func (l *lean) register() {
	var b strings.Builder
	b.WriteString("Add offstage tools to your tool list. Groups: ")
	for _, g := range leanGroups {
		fmt.Fprintf(&b, "%s (%s), ", g.name, g.use)
	}
	b.WriteString(moreGroup + " (mirror, recording, clipboard, desktop, checkpoints, low-level input, report_issue).")
	mcp.AddTool(l.srv, &mcp.Tool{Name: loadTools, Description: b.String()}, l.load)
}

func (l *lean) load(_ context.Context, _ *mcp.CallToolRequest, in loadIn) (*mcp.CallToolResult, any, error) {
	known := []string{moreGroup}
	for _, g := range leanGroups {
		known = append(known, g.name)
	}
	if len(in.Groups) == 0 {
		return nil, nil, fmt.Errorf("groups must name one or more of: %s", strings.Join(known, ", "))
	}
	for _, g := range in.Groups {
		if !slices.Contains(known, g) {
			return nil, nil, fmt.Errorf("unknown group %q (%s)", g, strings.Join(known, ", "))
		}
	}
	l.mu.Lock()
	for _, g := range in.Groups {
		l.loaded[g] = true
	}
	l.mu.Unlock()
	l.register()
	return plain("loaded: " + strings.Join(in.Groups, ", ")), nil, nil
}

// middleware drops the tools of the groups that are not loaded from tools/list.
func (l *lean) middleware(next mcp.MethodHandler) mcp.MethodHandler {
	return func(ctx context.Context, method string, req mcp.Request) (mcp.Result, error) {
		res, err := next(ctx, method, req)
		list, ok := res.(*mcp.ListToolsResult)
		if err != nil || !ok {
			return res, err
		}
		short := *list
		short.Tools = nil
		l.mu.Lock()
		defer l.mu.Unlock()
		for _, t := range list.Tools {
			if t.Name == loadTools || l.loaded[leanGroup(t.Name)] {
				short.Tools = append(short.Tools, t)
			}
		}
		return &short, nil
	}
}
