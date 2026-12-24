package mcpserver

import (
	"context"
	"fmt"
	"image"
	"regexp"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/hexadecimil/offstage/internal/desktop"
	"github.com/hexadecimil/offstage/internal/hypr"
	"github.com/hexadecimil/offstage/internal/perceive"
	"github.com/hexadecimil/offstage/internal/registry"
	"github.com/hexadecimil/offstage/internal/screen"
)

type snapIn struct {
	Screen   string `json:"screen,omitempty"`
	Mode     string `json:"mode,omitempty" jsonschema:"interactive (default) or full"`
	Root     string `json:"root,omitempty" jsonschema:"subtree ref to read instead of the screen"`
	MaxNodes int    `json:"max_nodes,omitempty" jsonschema:"max elements, default 300"`
	Source   string `json:"source,omitempty" jsonschema:"auto (default), cdp, atspi, ocr, mixed (the tree plus OCR labels it lacks: icon views, terminals, canvas), or uia (windows-apps)"`
	Window   string `json:"window,omitempty" jsonschema:"screen desktop: window address; default all windows on visible workspaces"`
	Since    int    `json:"since,omitempty" jsonschema:"rev of one of the last 8 snapshots: return only what changed since"`
}

type actIn struct {
	Ack             string   `json:"ack,omitempty" jsonschema:"reason for an ack_required block"`
	Screen          string   `json:"screen,omitempty"`
	Ref             string   `json:"ref,omitempty" jsonschema:"element; key goes to the focused element, and so does type without a ref"`
	Op              string   `json:"op" jsonschema:"click, double_click, open (click then Return: opens a file or folder), type, fill (replaces the text of a field), key, hover or scroll"`
	Text            string   `json:"text,omitempty"`
	Keys            []string `json:"keys,omitempty"`
	Direction       string   `json:"direction,omitempty"`
	ScreenshotAfter bool     `json:"screenshot_after,omitempty"`
	Window          string   `json:"window,omitempty" jsonschema:"screen desktop: window of the snapshot"`
	Verify          *bool    `json:"verify,omitempty" jsonschema:"see act"`
	MaxChanges      int      `json:"max_changes,omitempty" jsonschema:"max added and max removed diff lines, each (default 50; negative all); the rest is +N more"`
	Expect          string   `json:"expect,omitempty" jsonschema:"check lines run after the action: LOC CHECK, e.g. role=button name=\"Save\" enabled; LOC also takes in=\"Container\" and nth=2; checks: visible hidden enabled disabled checked unchecked focused count N text= value~"`
}

type findIn struct {
	Screen    string `json:"screen,omitempty"`
	Text      string `json:"text" jsonschema:"regex on element name or value"`
	Role      string `json:"role,omitempty"`
	Root      string `json:"root,omitempty" jsonschema:"subtree ref to search; each match names its group"`
	TimeoutMs int    `json:"timeout_ms,omitempty" jsonschema:"ms to wait for a match, default 0"`
	Window    string `json:"window,omitempty" jsonschema:"screen desktop: window address; default all windows on visible workspaces"`
}

type readPageIn struct {
	Screen   string `json:"screen,omitempty"`
	Mode     string `json:"mode,omitempty" jsonschema:"interactive (default) or full"`
	MaxNodes int    `json:"max_nodes,omitempty" jsonschema:"max elements, default 1000"`
	MaxSteps int    `json:"max_steps,omitempty" jsonschema:"max scroll steps, default 30"`
	Source   string `json:"source,omitempty" jsonschema:"auto (default), cdp or atspi"`
}

const perceiveTimeout = 30 * time.Second

// registerPerceive adds snapshot, act and find.
func (s *Server) registerPerceive(srv *mcp.Server) {
	tool(s, srv, "snapshot", "List a screen's elements as text with refs and coordinates. Read this before a screenshot: it costs far fewer tokens.", s.snapshot)
	tool(s, srv, "act", "Click, type, press keys, hover or scroll an element by its ref from snapshot. Returns the screen change as text: at most max_changes (default 50, negative for all) added and as many removed lines, then +N more. Verify: "+verifyFull, s.act)
	tool(s, srv, "read_page", "Scroll an agent screen top to bottom, snapshot each step, and return every element once in page order. For pages longer than one viewport. Leaves the page scrolled to the bottom.", s.readPage)
	tool(s, srv, "find", "Find elements by name or value, optionally waiting for one. Controls, landmarks and headings match first, then page text. Use it instead of wait plus screenshot.", s.find)
}

// tableKey names one screen instance: a reused screen name never inherits
// the refs of an older screen.
func tableKey(rec *registry.Screen) string {
	return fmt.Sprintf("%s@%d", rec.Name, rec.CreatedAt.UnixNano())
}

// table returns the screen's ref table. s.mu guards s.tables: every tool
// call holds it.
func (s *Server) table(rec *registry.Screen) *perceive.Table { return s.tableAt(tableKey(rec)) }

// desktopKey names the ref table of a desktop window, or of every visible
// window when window is empty.
func desktopKey(window string) string {
	if window == "" {
		window = "*"
	}
	return desktop.Name + ":" + window
}

// tableAt returns the ref table of key.
func (s *Server) tableAt(k string) *perceive.Table {
	if s.tables == nil {
		s.tables = map[string]*perceive.Table{}
	}
	t := s.tables[k]
	if t == nil {
		t = perceive.NewTable()
		s.tables[k] = t
	}
	return t
}

func (s *Server) dropTable(rec *registry.Screen) { delete(s.tables, tableKey(rec)) }

// source resolves the screen and chooses a source: want, or the source of
// the table's last read when want is empty. The caller closes it.
func (s *Server) source(ctx context.Context, name, want string) (screen.Surface, perceive.Source, *perceive.Table, *registry.Screen, error) {
	rec, cl, err := s.resolve(name, true)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	t := s.table(rec)
	if want == "" {
		want = t.SourceName()
	}
	src, err := perceive.Choose(ctx, rec, cl, want)
	if err != nil {
		return nil, nil, nil, nil, err
	}
	return cl, src, t, rec, nil
}

// desktopTarget opens the desktop and resolves window, or every window on
// a visible workspace when window is empty. It refuses while the session
// is locked. The caller closes conn.CL.
func (s *Server) desktopTarget(window string) (*desktop.Conn, perceive.Target, error) {
	d, err := s.desktop()
	if err != nil {
		return nil, perceive.Target{}, err
	}
	conn, err := desktop.Open(d.H)
	if err != nil {
		return nil, perceive.Target{}, err
	}
	var wins []hypr.Client
	if window != "" {
		var w hypr.Client
		w, err = conn.Window(window)
		wins = []hypr.Client{w}
	} else {
		wins, err = conn.VisibleWindows()
	}
	if err != nil {
		conn.CL.Close()
		return nil, perceive.Target{}, err
	}
	return conn, perceive.Target{Windows: wins, Named: window != ""}, nil
}

// noWindow refuses window on an agent screen.
func noWindow(name, window string) error {
	if goos != "linux" && desktop.IsDesktop(name) {
		return fmt.Errorf("the desktop target is available only on Linux")
	}
	if window != "" && !desktop.IsDesktop(name) {
		return fmt.Errorf("window applies to screen desktop only")
	}
	return nil
}

func plain(text string) *mcp.CallToolResult {
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}
}

func (s *Server) snapshot(in snapIn) (*mcp.CallToolResult, error) {
	m, err := perceive.ParseMode(in.Mode)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), perceiveTimeout)
	defer cancel()
	if err := noWindow(in.Screen, in.Window); err != nil {
		return nil, err
	}
	want := in.Source
	if want == "" {
		want = "auto"
	}
	var src perceive.Source
	var t *perceive.Table
	var extra string
	if desktop.IsDesktop(in.Screen) {
		conn, target, err := s.desktopTarget(in.Window)
		if err != nil {
			return nil, err
		}
		defer conn.CL.Close()
		if src, err = perceive.ChooseDesktop(ctx, conn, target, want); err != nil {
			return nil, err
		}
		t = s.tableAt(desktopKey(in.Window))
		addrs := []string{}
		for _, w := range target.Windows {
			addrs = append(addrs, w.Address)
		}
		extra = "windows=" + strings.Join(addrs, ",") // the header lists the desktop windows read
	} else if _, src, t, _, err = s.source(ctx, in.Screen, want); err != nil {
		return nil, err
	}
	defer src.Close()
	out, err := perceive.SnapshotRev(ctx, src, t, perceive.SnapOpts{Mode: m, RootRef: in.Root, MaxNodes: in.MaxNodes, HeaderExtra: extra}, in.Since)
	if err != nil {
		return nil, err
	}
	return plain(out), nil
}

// applyExpect reads the screen once more and adds the expect report to res.
// A failed line sets isError, yet the action has run: the report says so.
func applyExpect(ctx context.Context, res *mcp.CallToolResult, src perceive.Source, t *perceive.Table, lines []perceive.ExpectLine) {
	if len(lines) == 0 {
		return
	}
	report, ok := perceive.CheckExpect(ctx, src, t, lines)
	if !ok {
		res.IsError = true
		report += "\nthe action ran; look at the screen before you retry"
	}
	res.Content = append(res.Content, &mcp.TextContent{Text: "\n" + report})
}

func (s *Server) act(in actIn) (*mcp.CallToolResult, error) {
	return s.actContext(context.Background(), in)
}
func (s *Server) actContext(parent context.Context, in actIn) (*mcp.CallToolResult, error) {
	if err := noWindow(in.Screen, in.Window); err != nil {
		return nil, err
	}
	if in.Ref == "" && (desktop.IsDesktop(in.Screen) || (in.Op != "key" && in.Op != "type")) {
		return nil, fmt.Errorf("ref must not be empty: take it from snapshot or find")
	}
	if !perceive.ValidOp(in.Op) {
		return nil, fmt.Errorf("unknown op %q (click, double_click, open, type, fill, key, hover, scroll)", in.Op)
	}
	lines, err := perceive.ParseExpect(in.Expect)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(parent, perceiveTimeout)
	defer cancel()
	op := perceive.ActOp{Ref: in.Ref, Op: in.Op, Text: in.Text, Keys: in.Keys, Direction: in.Direction, MaxChanges: in.MaxChanges}
	if err := s.guard(guardCall{Screen: in.Screen, Window: in.Window, Ref: in.Ref, Op: in.Op, Keys: in.Keys, Ack: in.Ack}); err != nil {
		return nil, err
	}
	if desktop.IsDesktop(in.Screen) {
		return s.desktopAct(ctx, in, op, lines)
	}
	cl, src, t, rec, err := s.source(ctx, in.Screen, "")
	if err != nil {
		return nil, err
	}
	defer src.Close()
	var pts []image.Point
	if n, ok := t.Lookup(in.Ref); ok && in.Op != "key" {
		pts = append(pts, image.Pt(n.X, n.Y))
		cl = onWindow(cl, n.Key)
	}
	v := s.startVerify(in.Verify, cl, pts...)
	d, err := perceive.Act(ctx, cl, src, t, op)
	if err != nil {
		return nil, err
	}
	res := plain(d.String())
	noteVerdict(res, v.finish(0)) // Act has already waited for the tree to settle
	if in.ScreenshotAfter {
		shot, err := s.afterAction(rec, cl, true, 0, nil)
		if err != nil {
			return nil, err
		}
		res.Content = append(res.Content, shot.Content...)
	}
	applyExpect(ctx, res, src, t, lines)
	return res, nil
}

// desktopAct acts on a desktop window with the source of the table's last read.
func (s *Server) desktopAct(ctx context.Context, in actIn, op perceive.ActOp, lines []perceive.ExpectLine) (*mcp.CallToolResult, error) {
	d, err := s.desktop()
	if err != nil {
		return nil, err
	}
	conn, target, err := s.desktopTarget(in.Window)
	if err != nil {
		return nil, err
	}
	defer conn.CL.Close()
	t := s.tableAt(desktopKey(in.Window))
	src, err := perceive.ChooseDesktop(ctx, conn, target, t.SourceName())
	if err != nil {
		return nil, err
	}
	defer src.Close()
	var pts []image.Point
	if n, ok := t.Lookup(in.Ref); ok && in.Op != "key" {
		pts = append(pts, image.Pt(n.X, n.Y))
	}
	v := s.startDesktopVerify(in.Verify, conn, in.Window, pts...)
	out, err := perceive.DesktopAct(ctx, desktop.Pointer{C: conn, D: d.D}, d, target.Windows, src, t, op)
	if err != nil {
		return nil, err
	}
	res := plain(out)
	noteVerdict(res, v.finish(verifySettle))
	if in.ScreenshotAfter {
		shot, err := s.desktopShot(in.Window, 150, "", screen.ShotOptions{MaxSide: s.cfg.ShotMaxSide, MaxBytes: s.cfg.ShotMaxBytes})
		if err != nil {
			return nil, err
		}
		res.Content = append(res.Content, shot.Content...)
	}
	applyExpect(ctx, res, src, t, lines)
	return res, nil
}

func (s *Server) find(in findIn) (*mcp.CallToolResult, error) {
	re, err := regexp.Compile(in.Text)
	if err != nil {
		return nil, fmt.Errorf("text is not a valid regular expression: %v", err)
	}
	timeout := time.Duration(max(in.TimeoutMs, 0)) * time.Millisecond
	ctx, cancel := context.WithTimeout(context.Background(), timeout+perceiveTimeout)
	defer cancel()
	if err := noWindow(in.Screen, in.Window); err != nil {
		return nil, err
	}
	var t *perceive.Table
	var choose func(ctx context.Context, want string) (perceive.Source, error)
	if desktop.IsDesktop(in.Screen) {
		conn, target, err := s.desktopTarget(in.Window)
		if err != nil {
			return nil, err
		}
		defer conn.CL.Close()
		t = s.tableAt(desktopKey(in.Window))
		choose = func(ctx context.Context, want string) (perceive.Source, error) {
			return perceive.ChooseDesktop(ctx, conn, target, want)
		}
	} else {
		rec, cl, err := s.resolve(in.Screen, true)
		if err != nil {
			return nil, err
		}
		t = s.table(rec)
		choose = func(ctx context.Context, want string) (perceive.Source, error) {
			return perceive.Choose(ctx, rec, cl, want)
		}
	}
	var nodes []perceive.Node
	if want := t.SourceName(); want != "auto" {
		var src perceive.Source
		if src, err = choose(ctx, want); err != nil {
			return nil, err
		}
		defer src.Close()
		nodes, err = perceive.Find(ctx, src, t, re, in.Role, in.Root, timeout)
	} else {
		// No recorded source: the app may not be on the a11y bus yet, so choose on every poll.
		auto := func(ctx context.Context) (perceive.Source, error) { return choose(ctx, "auto") }
		nodes, err = perceive.FindAuto(ctx, auto, t, re, in.Role, in.Root, timeout)
	}
	if err != nil {
		return nil, err
	}
	out := perceive.RenderMatches(nodes)
	if len(nodes) == 0 {
		if near := perceive.NearMisses(t, in.Text); len(near) > 0 {
			out += "\nnearest: " + strings.Join(near, ", ")
		}
	}
	return plain(out), nil
}

// readPageTimeout bounds one read_page call: up to 30 scroll steps.
const readPageTimeout = 2 * time.Minute

// readPageSettle is the wait after a scroll step, before the next snapshot.
const readPageSettle = 250 * time.Millisecond

func (s *Server) readPage(in readPageIn) (*mcp.CallToolResult, error) {
	if desktop.IsDesktop(in.Screen) {
		return nil, fmt.Errorf("read_page works on agent screens only; use snapshot with a window for the desktop")
	}
	m, err := perceive.ParseMode(in.Mode)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(context.Background(), readPageTimeout)
	defer cancel()
	want := in.Source
	if want == "" {
		want = "auto"
	}
	cl, src, t, rec, err := s.source(ctx, in.Screen, want)
	if err != nil {
		return nil, err
	}
	defer src.Close()
	// Scroll with the pointer in the middle of the screen, a full step per read.
	// The read starts at the top, so a page that is scrolled down still returns all nodes.
	scroll := func(dir string) func(context.Context) error {
		return func(ctx context.Context) error {
			if err := screen.ScrollAt(cl, rec.Width/2, rec.Height/2, dir, 10); err != nil {
				return err
			}
			select {
			case <-time.After(readPageSettle):
				return nil
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	out, _, err := perceive.ReadPage(ctx, src, t, perceive.ReadOpts{Mode: m, MaxNodes: in.MaxNodes, MaxSteps: in.MaxSteps}, scroll("down"), scroll("up"))
	if err != nil {
		return nil, err
	}
	return plain(out), nil
}
