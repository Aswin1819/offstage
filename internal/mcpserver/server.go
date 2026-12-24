// Package mcpserver exposes offstage as an MCP server on stdio (cahier §6.2):
// one process per agent session, blocked on stdin, no Hyprland or Wayland
// connection until a screen exists (N1).
package mcpserver

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"io"
	"maps"
	"math"
	"os"
	"path/filepath"
	"regexp"
	"runtime/debug"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/hexadecimil/offstage/internal/audit"
	"github.com/hexadecimil/offstage/internal/config"
	"github.com/hexadecimil/offstage/internal/desktop"
	"github.com/hexadecimil/offstage/internal/devtools"
	"github.com/hexadecimil/offstage/internal/headless"
	"github.com/hexadecimil/offstage/internal/osfeat"
	"github.com/hexadecimil/offstage/internal/perceive"
	"github.com/hexadecimil/offstage/internal/record"
	"github.com/hexadecimil/offstage/internal/registry"
	"github.com/hexadecimil/offstage/internal/report"
	"github.com/hexadecimil/offstage/internal/screen"
	"github.com/hexadecimil/offstage/internal/session"
	"github.com/hexadecimil/offstage/internal/setup"
	"github.com/hexadecimil/offstage/internal/sysd"
	"github.com/hexadecimil/offstage/internal/version"
	"github.com/hexadecimil/offstage/internal/winapps"
	"github.com/hexadecimil/offstage/internal/wl"
)

const instructions = `offstage ships Bare, its own browser. Never use Chrome.
browser_* calls are headless and need no screen_create. To show it, pass a cage screen name as screen (one per screen); never window=true. End with browser_close, then screen_destroy.
Native apps: screen_create -> app_launch -> snapshot/act/find -> screen_destroy (snapshot, act and find are not for Bare pages). Launch GUI apps only in an offstage screen. Never change the human's focus, cursor or workspaces; desktop_* only for their own apps.
Servers: task_create, task_launch, task_id to screen_create, task_close.
Recording: record_start (crop none), record_stop. Warn the human before desktop recording.
` + bareLoop + reportNote

// bareLoop teaches the Bare loop. Bare's own initialize text does not reach the agent.
const bareLoop = `Bare loop: browser_open (unique session), browser_snapshot or browser_find for refs, browser_act with a fresh ref or loc, then check the page (browser_act expect, browser_read), never the click receipt alone. Read the error and page before you retry a side effect. Refs end at navigation. browser_eval reads only. Report Bare problems with report_issue, area bare: call, result, expected.
`

// reportNote tells the agent when to file a beta report, on every platform.
const reportNote = `Beta: call report_issue once per problem when offstage misbehaves (unexplained error, false success, touching the human's desktop, cursor or focus, crash). Type doubt when unsure how to use offstage, suggestion for a missing tool, feedback once after heavy use. Show the human the preview; once they agree, call report_issue with its preview_id and confirmed:true in this session. Never for the app under test, bad arguments or a guard block.`

// Server holds the per-session state.
type Server struct {
	bareSessionHints map[string]string        // guarded by hintMu
	reportPreviews   map[string]reportPreview // guarded by mu
	cfg              config.Config
	mu               sync.Mutex // one tool at a time: the Wayland client is single-threaded
	ctx              *screen.Ctx
	mutating         *mutationTarget // bound for one native call under mu
	// tables holds one ref table per screen instance (tableKey), guarded by mu.
	tables map[string]*perceive.Table
	// shots holds the last screenshot per screen instance (tableKey), guarded by mu.
	shots map[string]lastShot
	// devtools holds one DevTools session per screen instance (tableKey), guarded by mu.
	devtools map[string]*devtools.Session
	// browsers holds one headless Browser per headless screen instance (tableKey), guarded by mu.
	browsers map[string]*headless.Browser
	bare     map[string]*mcp.ClientSession
	// bareLife, bareSess guard the Bare calls in flight, see server_bare.go. They are guarded by mu.
	bareLife map[*mcp.ClientSession]*bareLife
	bareSess map[string]chan struct{}
	hintMu   sync.Mutex // guards bareSessionHints
	osf      osfeat.Set // backends that depend on the operating system
	activity activity   // requests in flight, for the idle restart after a self-update
}

// Run serves MCP on stdin/stdout until the client goes away, then applies
// mechanism M1 of cahier §5.3.
func Run() error {
	cfg, err := config.Load()
	if err != nil {
		return err
	}
	id := identity()
	audit.SetSession(id.SessionID, id.Client)
	defer report.CatchCrashes()()
	if n := len(report.Crashes()); n > 0 {
		note := fmt.Sprintf("Beta: offstage crashed earlier (%d crash file(s) in %s). Call report_issue with area crash, a title and what you were doing.", n, report.CrashDir())
		crashNotice.Store(&note)
	}
	s := newServer(cfg)
	s.adopt()
	srv := s.mcpServer()
	srv.AddReceivingMiddleware(s.activity.middleware)
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	if err := s.registerBare(ctx, srv); err != nil {
		return err
	}
	defer s.closeBare()
	stop := make(chan struct{})
	go s.heartbeat(stop)
	go flushReports(cfg.Report.URL, stop)
	wakeReports() // reports an earlier session left in the queue
	runCtx, restart := context.WithCancel(context.Background())
	defer restart()
	go s.selfUpdate(runCtx, restart)
	err = srv.Run(runCtx, &mcp.StdioTransport{})
	close(stop)
	screen.CloseAll()
	s.onDisconnect()
	if err != nil && !errors.Is(err, io.EOF) && !errors.Is(err, mcp.ErrConnectionClosed) && !errors.Is(err, context.Canceled) {
		return err
	}
	return nil
}

func newServer(cfg config.Config) *Server { return &Server{cfg: cfg, osf: osfeat.Detect(cfg)} }

// mcpServer builds the MCP server with every tool registered.
func (s *Server) mcpServer() *mcp.Server {
	text := instructions
	if goos != "linux" {
		text = instructionsOffLinux
	}
	if goos == "windows" {
		text += windowsInstructions
	}
	srv := mcp.NewServer(&mcp.Implementation{Name: "offstage", Version: version.Version},
		&mcp.ServerOptions{Instructions: text})
	s.register(srv)
	s.applyProfile(srv)
	return srv
}

// adopt takes over the records of this session left by a previous server
// process (restart after compaction or --resume), cahier §5.2.
func (s *Server) adopt() {
	id := session.Current()
	if id.SessionID == "" {
		return
	}
	recs, _ := registry.List()
	for _, rec := range recs {
		if rec.Owner.SessionID != id.SessionID {
			continue
		}
		rec.Owner = id.Owner()
		_ = registry.Save(rec)
	}
}

// heartbeat touches the session's records every 30 s (cahier §5.2); with no
// owned screen it does nothing.
func (s *Server) heartbeat(stop <-chan struct{}) {
	t := time.NewTicker(30 * time.Second)
	defer t.Stop()
	for {
		select {
		case <-stop:
			return
		case <-t.C:
			s.touchAll()
		}
	}
}

func (s *Server) touchAll() {
	id := session.Current()
	recs, _ := registry.List()
	for _, rec := range recs {
		if screen.CheckOwner(rec, id) == nil {
			_ = registry.Touch(rec.Name)
		}
	}
}

// onDisconnect is M1: nothing while the parent lives (only the server
// restarted); otherwise a deferred gc, because Claude Desktop may relaunch
// the session under a new pid within the grace period.
func (s *Server) onDisconnect() {
	id := session.Current()
	if session.PIDAlive(id.PID, id.PIDStart) {
		return
	}
	exe, err := os.Executable()
	if err != nil {
		return
	}
	cmd := []string{exe, "gc"}
	if id.SessionID != "" {
		cmd = append(cmd, "--session", id.SessionID)
	}
	if sysd.Available() {
		if sysd.ScheduleOnce(s.cfg.SessionGrace, "", cmd) == nil {
			return
		}
	}
	time.Sleep(s.cfg.SessionGrace)
	_, _ = record.StopSession(id.SessionID)
	if c, err := screen.Connect(s.cfg); err == nil {
		_, _ = screen.GC(c, screen.GCOptions{Session: id.SessionID})
	}
}

func (s *Server) hypr() (*screen.Ctx, error) {
	if s.ctx == nil {
		c, err := screen.Connect(s.cfg)
		if err != nil {
			return nil, err
		}
		s.ctx = c
	}
	return s.ctx, nil
}

// resolve finds the screen (empty = the session's only one), checks the
// owner, touches the heartbeat and opens its Wayland connection, or the
// Browser of a headless screen, on demand.
func (s *Server) resolve(name string, withWL bool) (*registry.Screen, screen.Surface, error) {
	var rec *registry.Screen
	if target := s.mutating; target != nil && (name == target.request || (target.record != nil && name == target.record.Name)) {
		if target.resolveErr != nil {
			return nil, nil, target.resolveErr
		}
		rec = target.record
	} else {
		c, err := s.hypr()
		if err != nil {
			return nil, nil, err
		}
		id := session.Current()
		rec, err = screen.Resolve(c, name, id)
		if err != nil {
			return nil, nil, err
		}
		if err := screen.CheckOwner(rec, id); err != nil {
			return nil, nil, err
		}
		_ = registry.Touch(rec.Name)
	}
	if !withWL {
		return rec, nil, nil
	}
	if rec.Kind == screen.KindApps {
		if winapps.Refresh(rec) {
			if err := registry.Save(rec); err != nil {
				return nil, nil, err
			}
		}
		return rec, appsSurface{rec: rec}, nil
	}
	if rec.Kind == screen.KindHeadless {
		b, err := s.browserFor(rec)
		if err != nil {
			return nil, nil, err
		}
		return rec, b, nil
	}
	cl, err := screen.Open(rec)
	if err != nil {
		return nil, nil, err
	}
	return rec, cl, nil
}

// --- results ----------------------------------------------------------------

func textResult(v any) *mcp.CallToolResult {
	data, _ := json.MarshalIndent(v, "", "  ")
	return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: string(data)}}}
}

func imageResult(res *screen.ShotResult, name string, extra map[string]any) *mcp.CallToolResult {
	g := map[string]any{
		"screen": name, "width": res.Width, "height": res.Height, "scale": res.Scale,
		"screen_width": res.ScreenW, "screen_height": res.ScreenH, "region": res.Region,
		"note": "coordinates for click/move/drag are in screen pixels; divide image coordinates by scale",
	}
	if res.Origin != nil {
		g["origin"], g["logical_per_pixel"] = res.Origin, res.LogicalPerPixel
		g["note"] = "desktop coordinates are global logical pixels: x = origin[0] + (image_x/scale + region.x) * logical_per_pixel, same for y"
	}
	maps.Copy(g, extra)
	geom, _ := json.Marshal(g)
	return &mcp.CallToolResult{Content: []mcp.Content{
		&mcp.ImageContent{Data: res.Data, MIMEType: res.MIME},
		&mcp.TextContent{Text: string(geom)},
	}}
}

// shotResult returns the capture inline, or writes it to path ("auto" picks
// one in the cache dir) and returns the path as text. extra joins the geometry.
func shotResult(res *screen.ShotResult, name, path string, extra map[string]any) (*mcp.CallToolResult, error) {
	if path == "" {
		return imageResult(res, name, extra), nil
	}
	if path == "auto" {
		ext := "png"
		if res.MIME == "image/jpeg" {
			ext = "jpg"
		}
		dir, err := os.UserCacheDir()
		if err != nil {
			dir = os.TempDir()
		}
		path = filepath.Join(dir, "offstage", "shots", fmt.Sprintf("%s-%s.%s", name, time.Now().Format("20060102-150405"), ext))
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return nil, err
	}
	if err := os.WriteFile(path, res.Data, 0o600); err != nil {
		return nil, err
	}
	g := map[string]any{
		"path": path, "bytes": len(res.Data), "mime": res.MIME, "screen": name,
		"width": res.Width, "height": res.Height, "scale": res.Scale,
	}
	maps.Copy(g, extra)
	return textResult(g), nil
}

// afterAction optionally appends a screenshot to an action's result.
// v, when not nil, judges the action and adds its verdict to the result.
func (s *Server) afterAction(rec *registry.Screen, cl screen.Surface, want bool, settleMs int, v *verifier) (*mcp.CallToolResult, error) {
	ver := v.finish(verifySettle)
	if !want {
		res := textResult(map[string]string{"status": "ok"})
		noteVerdict(res, ver)
		return res, nil
	}
	if settleMs <= 0 {
		settleMs = 150
	}
	time.Sleep(time.Duration(settleMs) * time.Millisecond)
	res, err := screen.Shot(cl, screen.ShotOptions{Cursor: true, MaxSide: s.cfg.ShotMaxSide, MaxBytes: s.cfg.ShotMaxBytes})
	if err != nil {
		return nil, err
	}
	out := imageResult(res, rec.Name, nil)
	noteVerdict(out, ver)
	return out, nil
}

// --- tool inputs ------------------------------------------------------------

type createIn struct {
	TaskID string `json:"task_id,omitempty" jsonschema:"Linux task owner"`
	Name   string `json:"name,omitempty" jsonschema:"optional [a-z0-9-]{1,32}"`
	Size   string `json:"size,omitempty" jsonschema:"WxH, default 1280x800; each side at most 2000"`
	Mirror *bool  `json:"mirror,omitempty" jsonschema:"open a mirror window for the human. Linux: omit to follow their configuration. Windows: opens only when true. True when they asked to watch, false otherwise"`
	Kind   string `json:"kind,omitempty" jsonschema:"cage: native apps and visible Bare (Linux). windows-chrome: headed Chrome on a private Windows desktop. windows-apps: native apps on the Windows desktop, behind the human's windows"`
}

type mirrorIn struct {
	Screen string `json:"screen,omitempty" jsonschema:"optional with one screen"`
	Open   *bool  `json:"open,omitempty" jsonschema:"true opens the mirror window (default), false closes it"`
}

type screenIn struct {
	Screen string `json:"screen,omitempty" jsonschema:"optional with one screen"`
}

type listIn struct {
	All bool `json:"all,omitempty" jsonschema:"include screens of other sessions"`
}

type launchIn struct {
	Screen       string            `json:"screen,omitempty" jsonschema:"optional with one screen"`
	Command      []string          `json:"command" jsonschema:"argv, e.g. [\"foot\"]; web pages: browser_open"`
	Cwd          string            `json:"cwd,omitempty" jsonschema:"working directory"`
	Env          map[string]string `json:"env,omitempty" jsonschema:"extra environment variables"`
	WaitWindowMs *int              `json:"wait_window_ms,omitempty" jsonschema:"ms to wait for a window (default 10000, 0 = none)"`
	Debug        bool              `json:"debug,omitempty" jsonschema:"Electron: open the DevTools port snapshot, act and find read"`
	Workspace    int               `json:"workspace,omitempty" jsonschema:"desktop: workspace to launch on, no switch (default active)"`
}

type closeIn struct {
	Screen   string `json:"screen,omitempty" jsonschema:"optional with one screen"`
	Toplevel uint32 `json:"toplevel" jsonschema:"window id from the windows tool"`
}

type shotIn struct {
	Screen    string       `json:"screen,omitempty" jsonschema:"optional with one screen"`
	Scale     float64      `json:"scale,omitempty" jsonschema:"0.25 to 1 (default 1); the reply gives the scale used"`
	Region    *screen.Rect `json:"region,omitempty" jsonschema:"rectangle in screen pixels"`
	Format    string       `json:"format,omitempty" jsonschema:"png (default) or jpeg"`
	Cursor    *bool        `json:"cursor,omitempty" jsonschema:"draw the pointer (default true)"`
	SettleMs  int          `json:"settle_ms,omitempty" jsonschema:"ms to wait before capturing (default 0)"`
	Window    string       `json:"window,omitempty" jsonschema:"screen desktop: window address from desktop_windows. windows-apps: window id from windows (default newest)"`
	Path      string       `json:"path,omitempty" jsonschema:"file to write, no inline image; auto picks a cache path"`
	Ref       string       `json:"ref,omitempty" jsonschema:"capture only this element of the last snapshot, plus a margin"`
	Annotate  bool         `json:"annotate,omitempty" jsonschema:"draw a box and its ref (for act) on each control"`
	IfChanged bool         `json:"if_changed,omitempty" jsonschema:"no image when the pixels equal your last screenshot of this view; else the reply adds changed_region"`
}

type clickIn struct {
	Ack             string   `json:"ack,omitempty" jsonschema:"reason for an ack_required block"`
	Screen          string   `json:"screen,omitempty" jsonschema:"optional with one screen"`
	Window          string   `json:"window,omitempty" jsonschema:"desktop window address; x,y stay global"`
	X               int      `json:"x" jsonschema:"screen pixel x"`
	Y               int      `json:"y" jsonschema:"screen pixel y"`
	Button          string   `json:"button,omitempty" jsonschema:"left (default), right or middle"`
	Count           int      `json:"count,omitempty" jsonschema:"1 (default), 2 double, 3 triple"`
	Modifiers       []string `json:"modifiers,omitempty" jsonschema:"held modifiers: ctrl, shift, alt, super"`
	ScreenshotAfter bool     `json:"screenshot_after,omitempty" jsonschema:"screenshot after the action"`
	SettleMs        int      `json:"settle_ms,omitempty" jsonschema:"ms before that screenshot, default 150"`
	Verify          *bool    `json:"verify,omitempty" jsonschema:"see act"`
}

type moveIn struct {
	Ack    string `json:"ack,omitempty" jsonschema:"reason for an ack_required block"`
	Screen string `json:"screen,omitempty" jsonschema:"optional with one screen"`
	Window string `json:"window,omitempty" jsonschema:"desktop window address; x,y stay global"`
	X      int    `json:"x" jsonschema:"screen pixel x"`
	Y      int    `json:"y" jsonschema:"screen pixel y"`
	Verify *bool  `json:"verify,omitempty" jsonschema:"see act"`
}

type scrollIn struct {
	Ack             string `json:"ack,omitempty" jsonschema:"reason for an ack_required block"`
	Screen          string `json:"screen,omitempty" jsonschema:"optional with one screen"`
	Window          string `json:"window,omitempty" jsonschema:"desktop window address; x,y stay global"`
	X               int    `json:"x" jsonschema:"screen pixel x"`
	Y               int    `json:"y" jsonschema:"screen pixel y"`
	Direction       string `json:"direction" jsonschema:"up, down, left or right"`
	Amount          int    `json:"amount,omitempty" jsonschema:"wheel clicks, default 3"`
	ScreenshotAfter bool   `json:"screenshot_after,omitempty" jsonschema:"screenshot after the action"`
	SettleMs        int    `json:"settle_ms,omitempty" jsonschema:"ms before that screenshot, default 150"`
	Verify          *bool  `json:"verify,omitempty" jsonschema:"see act"`
}

type dragIn struct {
	Ack             string `json:"ack,omitempty" jsonschema:"reason for an ack_required block"`
	Screen          string `json:"screen,omitempty" jsonschema:"optional with one screen"`
	Window          string `json:"window,omitempty" jsonschema:"desktop window address; x,y stay global"`
	X1              int    `json:"x1"`
	Y1              int    `json:"y1"`
	X2              int    `json:"x2"`
	Y2              int    `json:"y2"`
	DurationMs      int    `json:"duration_ms,omitempty" jsonschema:"ms between press and release, default 250"`
	ScreenshotAfter bool   `json:"screenshot_after,omitempty" jsonschema:"screenshot after the action"`
	SettleMs        int    `json:"settle_ms,omitempty" jsonschema:"ms before that screenshot, default 150"`
	Verify          *bool  `json:"verify,omitempty" jsonschema:"see act"`
}

type typeIn struct {
	Ack             string `json:"ack,omitempty" jsonschema:"reason for an ack_required block"`
	Screen          string `json:"screen,omitempty" jsonschema:"optional with one screen"`
	Text            string `json:"text" jsonschema:"Unicode text to type; \\n presses Return, \\t presses Tab"`
	ScreenshotAfter bool   `json:"screenshot_after,omitempty" jsonschema:"screenshot after the action"`
	SettleMs        int    `json:"settle_ms,omitempty" jsonschema:"ms before that screenshot, default 150"`
	Verify          *bool  `json:"verify,omitempty" jsonschema:"see act"`
}

type keyIn struct {
	Ack             string   `json:"ack,omitempty" jsonschema:"reason for an ack_required block"`
	Screen          string   `json:"screen,omitempty" jsonschema:"optional with one screen"`
	Keys            []string `json:"keys" jsonschema:"xkb keysym combinations in order, e.g. [\"ctrl+l\",\"Return\"]"`
	ScreenshotAfter bool     `json:"screenshot_after,omitempty" jsonschema:"screenshot after the action"`
	SettleMs        int      `json:"settle_ms,omitempty" jsonschema:"ms before that screenshot, default 150"`
	Verify          *bool    `json:"verify,omitempty" jsonschema:"see act"`
}

type waitIn struct {
	Screen    string `json:"screen,omitempty" jsonschema:"optional with one screen"`
	Ms        int    `json:"ms,omitempty" jsonschema:"plain delay in milliseconds"`
	StableMs  int    `json:"stable_ms,omitempty" jsonschema:"return once the image is unchanged for this many ms"`
	Title     string `json:"title,omitempty" jsonschema:"return once a window title matches this regex"`
	TimeoutMs int    `json:"timeout_ms,omitempty" jsonschema:"ms; default 5000"`
}

type batchAction struct {
	Op        string   `json:"op" jsonschema:"click, double_click, move, scroll, drag, type, key or wait"`
	X         int      `json:"x,omitempty"`
	Y         int      `json:"y,omitempty"`
	X2        int      `json:"x2,omitempty"`
	Y2        int      `json:"y2,omitempty"`
	Button    string   `json:"button,omitempty"`
	Count     int      `json:"count,omitempty"`
	Modifiers []string `json:"modifiers,omitempty"`
	Direction string   `json:"direction,omitempty"`
	Amount    int      `json:"amount,omitempty"`
	Text      string   `json:"text,omitempty"`
	Keys      []string `json:"keys,omitempty"`
	Ms        int      `json:"ms,omitempty"`
	StableMs  int      `json:"stable_ms,omitempty"`
	Title     string   `json:"title,omitempty"`
	TimeoutMs int      `json:"timeout_ms,omitempty"`
}

type batchIn struct {
	Ack             string        `json:"ack,omitempty" jsonschema:"reason for an ack_required block"`
	Screen          string        `json:"screen,omitempty" jsonschema:"optional with one screen"`
	Actions         []batchAction `json:"actions" jsonschema:"actions executed in order; stops at the first error"`
	ScreenshotAfter bool          `json:"screenshot_after,omitempty" jsonschema:"screenshot after the last action"`
	SettleMs        int           `json:"settle_ms,omitempty" jsonschema:"ms before that screenshot, default 150"`
	Verify          *bool         `json:"verify,omitempty" jsonschema:"see act"`
	Expect          string        `json:"expect,omitempty" jsonschema:"check lines run after the last action; see act"`
}

type batchResult struct {
	Op     string `json:"op"`
	Status string `json:"status"` // ok, error, skipped
	Error  string `json:"error,omitempty"`
}

// --- registration -----------------------------------------------------------

type handler[In any] func(in In) (*mcp.CallToolResult, error)

// tool wraps a handler: serialised, errors become isError results. Before
// a pointer action or act, it reads the target from the last snapshot for
// the audit log.
func tool[In any](s *Server, srv *mcp.Server, name, desc string, h handler[In]) {
	add(srv, name, desc, func(in In) (*mcp.CallToolResult, []audit.Option, error) {
		s.mu.Lock()
		defer s.mu.Unlock()
		if nativeMutators[name] {
			// Held for the whole call, a batch included: a takeover waits for it.
			release, err := s.gateScreen(in)
			if err != nil {
				return nil, nil, err
			}
			defer release()
		}
		var opts []audit.Option
		if t := s.targets(name, in); t != nil {
			opts = append(opts, audit.WithTarget(t))
		}
		res, err := h(in)
		return res, opts, err
	}, s)
}

// unlocked registers a handler that runs outside the server lock. Only a
// handler that touches no Server state may use it, for example a long wait
// on a file.
func unlocked[In any](srv *mcp.Server, name, desc string, h handler[In]) {
	add(srv, name, desc, func(in In) (*mcp.CallToolResult, []audit.Option, error) {
		res, err := h(in)
		return res, nil, err
	})
}

// recorded, when set, receives each audit line. A replay reads the outcome
// of its calls from it.
var recorded func(audit.Entry)

// safely runs a handler and turns a panic into an internal error. The crash
// file it writes goes into the next report with area crash.
func safely[In any](name string, h func(In) (*mcp.CallToolResult, []audit.Option, error), in In) (res *mcp.CallToolResult, opts []audit.Option, err error) {
	defer func() {
		if v := recover(); v != nil {
			p := report.RecordPanic(name, v, debug.Stack())
			res, opts = nil, nil
			err = screen.Errf(screen.CodeInternal, "call report_issue with area crash", "offstage panicked in %s: %v (crash file %s)", name, v, p)
		}
	}()
	return h(in)
}

// crashNotice tells the agent, in the first result of this server, that
// crash files from earlier servers wait for a report.
var crashNotice atomic.Pointer[string]

// add registers a handler and writes its audit line with the options it
// returns.
func add[In any](srv *mcp.Server, name, desc string, h func(In) (*mcp.CallToolResult, []audit.Option, error), servers ...*Server) {
	addContext(srv, name, desc, func(_ context.Context, in In) (*mcp.CallToolResult, []audit.Option, error) { return h(in) }, servers...)
}

// addContext preserves request cancellation for handlers that wait outside the UI lock.
func addContext[In any](srv *mcp.Server, name, desc string, h func(context.Context, In) (*mcp.CallToolResult, []audit.Option, error), servers ...*Server) {
	addRequest(srv, name, desc, func(ctx context.Context, _ *mcp.CallToolRequest, in In) (*mcp.CallToolResult, []audit.Option, error) {
		return h(ctx, in)
	}, servers...)
}

func addRequest[In any](srv *mcp.Server, name, desc string, h func(context.Context, *mcp.CallToolRequest, In) (*mcp.CallToolResult, []audit.Option, error), servers ...*Server) {
	if !available(name) {
		return
	}
	mcp.AddTool(srv, &mcp.Tool{Name: name, Description: desc},
		func(ctx context.Context, req *mcp.CallToolRequest, in In) (*mcp.CallToolResult, any, error) {
			start := time.Now()
			metadata := timelineMetadata(in)
			res, opts, err := safely(name, func(in In) (*mcp.CallToolResult, []audit.Option, error) { return h(ctx, req, in) }, in)
			opts = append(opts, audit.WithDuration(time.Since(start)))
			opts = append(opts, metadata...)
			failed := err
			if failed == nil && res != nil && res.IsError {
				failed = errors.New("tool result is an error")
			}
			if v := takeVerdict(res); v != nil {
				opts = append(opts, audit.WithVerdict(v))
			}
			e := audit.Record(name, in, failed, opts...)
			msg := ""
			if failed != nil {
				msg = logBlock(e, err, res)
			}
			autoReport(e, msg, servers)
			for _, server := range servers {
				server.recordTimeline(e, res)
			}
			if recorded != nil {
				recorded(e)
			}
			if err != nil {
				return nil, nil, err
			}
			if res != nil && !res.IsError {
				if n := crashNotice.Swap(nil); n != nil {
					res.Content = append(res.Content, &mcp.TextContent{Text: *n})
				}
			}
			return res, nil, nil
		})
}

func (s *Server) register(srv *mcp.Server) {
	tool(s, srv, "setup", "Install cage, ffmpeg, wl-clipboard and tesseract through the package manager. A password dialog opens on the human's screen: tell the human first. Use it when screen_create fails with cage_missing, or when recording, the clipboard or the OCR snapshot fails for a missing tool; then retry.", s.setup)
	tool(s, srv, "screen_create", "Create your own screen; pass its returned name to other tools; destroy it when done. Headless Bare needs none. mirror_note says why the human has no mirror window.", s.screenCreate)
	tool(s, srv, "screen_destroy", "Close a screen you created: its applications, its mirror window and its compositor.", s.screenDestroy)
	tool(s, srv, "chrome_navigate", "Open a URL in the page on a Windows headed Chrome screen.", s.chromeNavigate)
	tool(s, srv, "screen_list", "List your screens (or every session's with all=true).", s.screenList)
	tool(s, srv, "mirror", "Open (default) or close (open=false) the human's mirror window for a screen. Use it when the human asks to watch or to stop.", s.mirror)
	launchDesc := "Run a graphical app inside a screen. Returns its pid and, once it appears, its window."
	if goos == "windows" {
		launchDesc += launchNoteWindows
	}
	tool(s, srv, "app_launch", launchDesc, s.appLaunch)
	tool(s, srv, "app_close", "Ask a window to close gracefully. Take the id from windows; ids change when a window remaps.", s.appClose)
	tool(s, srv, "windows", "List the windows of a screen with their ids, titles and app ids.", s.windows)
	tool(s, srv, "screenshot", "Capture the screen: image plus geometry, or with path the file path as text. Coordinates for other tools are screen pixels. With screen desktop: the human's output, or one of the human's windows on any workspace (window), without switching; the geometry adds origin and logical_per_pixel, mapping image pixels to global logical coordinates.", s.screenshot)
	tool(s, srv, "click", "Click at screen coordinates. Verify: "+verifyDoc, s.click)
	tool(s, srv, "double_click", "Double-click at screen coordinates with the left button. Verify: "+verifyDoc, s.doubleClick)
	tool(s, srv, "move", "Move the pointer to screen coordinates without clicking (hover). Verify: "+verifyDoc, s.move)
	tool(s, srv, "scroll", "Scroll the mouse wheel at screen coordinates. Verify: "+verifyDoc, s.scroll)
	tool(s, srv, "drag", "Drag from (x1,y1) to (x2,y2) with the left button. Verify: "+verifyDoc, s.drag)
	tool(s, srv, "type", "Type Unicode text (accents and emoji included). Verify: "+verifyDoc, s.typeText)
	tool(s, srv, "key", "Press key combinations such as ctrl+l, Return, alt+F4. Verify: "+verifyDoc, s.key)
	tool(s, srv, "wait", "Wait for a delay, for the image to stop changing (stable_ms) or for a window title (regexp).", s.wait)
	tool(s, srv, "batch", "Run several actions in one call; stops at the first error. Verify: "+verifyDoc, s.batch)
	s.registerFork(srv)
	s.registerPerceive(srv)
	s.registerSteps(srv)
	s.registerReport(srv)
	s.registerSaveTest(srv)
	s.registerWatch(srv)
	s.registerTasks(srv)
	s.registerConditions(srv)
	s.registerScreenConditions(srv)
	s.registerTimeline(srv)
	s.registerCheckpoint(srv)
}

// --- handlers ---------------------------------------------------------------

func (s *Server) screenCreate(in createIn) (*mcp.CallToolResult, error) {
	if err := validateTask(in.TaskID); err != nil {
		return nil, err
	}
	if in.Kind == screen.KindHeadless {
		return nil, fmt.Errorf("use browser_open without screen for a headless Bare session")
	}
	if desktop.IsDesktop(in.Name) {
		return nil, screen.Errf(screen.CodeInvalidName, "choose another name", "%q is reserved for the human's desktop", in.Name)
	}
	c, err := s.hypr()
	if err != nil {
		return nil, err
	}
	var w, h int
	if in.Size != "" {
		if _, err := fmt.Sscanf(in.Size, "%dx%d", &w, &h); err != nil || w <= 0 || h <= 0 {
			return nil, fmt.Errorf("size must be WxH, got %q", in.Size)
		}
	}
	opts := screen.CreateOptions{Name: in.Name, Width: w, Height: h, Mirror: in.Mirror, Owner: session.Current().Owner()}
	var rec *registry.Screen
	switch {
	case goos == "windows" && in.Kind == "windows-chrome":
		if in.TaskID != "" {
			return nil, fmt.Errorf("task_id is available only on Linux")
		}
		rec, err = s.createHeaded(c, opts)
	case goos == "windows" && in.Kind == screen.KindApps:
		rec, err = s.createApps(c, opts)
	case goos == "linux" && (in.Kind == "" || in.Kind == screen.KindCage):
		rec, err = screen.Create(c, opts)
	default:
		return nil, fmt.Errorf("use kind=cage on Linux, or kind=windows-chrome or kind=windows-apps on Windows; headless Bare browsing uses browser_open")
	}
	if err != nil {
		return nil, err
	}
	if err := s.attachTask(in.TaskID, rec); err != nil {
		return nil, err
	}
	out := map[string]any{
		"screen": rec.Name, "width": rec.Width, "height": rec.Height,
		"workspace_mirror": rec.WorkspaceMirror, "renderer": rec.Renderer,
		"note": "coordinates are screen pixels; call screen_destroy when done",
	}
	if rec.Headed {
		out["kind"] = "windows-chrome"
		out["note"] = "coordinates are page pixels; call screen_destroy when done"
	}
	if rec.Kind == screen.KindApps {
		out["kind"] = screen.KindApps
		out["note"] = windowsAppsNote
	}
	if rec.MirrorNote != "" {
		out["mirror_note"] = rec.MirrorNote
	}
	return textResult(out), nil
}

func (s *Server) setup(in struct{}) (*mcp.CallToolResult, error) {
	rep, err := setup.Run()
	note, nerr := setup.Notifyd()
	rep.Notifyd, err = note, errors.Join(err, nerr)
	if err != nil {
		rep.Manual = err.Error()
		data, _ := json.MarshalIndent(rep, "", "  ")
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: string(data)}}}, nil
	}
	return textResult(rep), nil
}

func (s *Server) screenDestroy(in screenIn) (*mcp.CallToolResult, error) {
	rec, _, err := s.resolve(in.Screen, false)
	if err != nil {
		return nil, err
	}
	screen.CloseConn(rec.Name)
	s.dropTable(rec)
	s.dropShot(rec)
	s.dropDevtools(rec)
	s.dropBrowser(rec)
	if b := s.bare[tableKey(rec)]; b != nil {
		s.closeClient(b)
		delete(s.bare, tableKey(rec))
		s.setHint(tableKey(rec), "")
	}
	if err := screen.Destroy(s.ctx, rec); err != nil {
		return nil, err
	}
	return textResult(map[string]string{"destroyed": rec.Name}), nil
}

func (s *Server) screenList(in listIn) (*mcp.CallToolResult, error) {
	recs, err := registry.List()
	if err != nil {
		return nil, err
	}
	id := session.Current()
	type row struct {
		Name    string `json:"screen"`
		Width   int    `json:"width"`
		Height  int    `json:"height"`
		State   string `json:"state"`
		Kind    string `json:"kind,omitempty"`
		Mine    bool   `json:"mine"`
		Alive   bool   `json:"alive"`
		Mirror  int    `json:"workspace_mirror"`
		Created string `json:"created_at"`
	}
	rows := []row{}
	for _, r := range recs {
		mine := screen.CheckOwner(r, id) == nil
		if !in.All && !mine {
			continue
		}
		hb, _ := registry.Heartbeat(r.Name)
		kind := r.Kind
		if r.Headed {
			kind = "windows-chrome"
		}
		rows = append(rows, row{r.Name, r.Width, r.Height, r.State, kind, mine, session.IsAlive(r.Owner, hb, s.cfg.SessionGrace), r.WorkspaceMirror, r.CreatedAt.Format(time.RFC3339)})
	}
	return textResult(rows), nil
}

func (s *Server) appLaunch(in launchIn) (*mcp.CallToolResult, error) {
	if len(in.Command) == 0 {
		return nil, fmt.Errorf("command must not be empty")
	}
	if desktop.IsDesktop(in.Screen) {
		return s.desktopLaunch(in)
	}
	rec, _, err := s.resolve(in.Screen, false)
	if err != nil {
		return nil, err
	}
	if rec.Kind == screen.KindApps {
		return s.appsLaunch(rec, in)
	}
	if err := screen.RefuseHeadless(rec, "app_launch"); err != nil {
		return nil, err
	}
	wait := int(s.cfg.WindowTimeout / time.Millisecond)
	if in.WaitWindowMs != nil {
		wait = *in.WaitWindowMs
	}
	var before map[uint32]bool
	cl, clErr := screen.Open(rec)
	if clErr == nil {
		before = map[uint32]bool{}
		if tls, err := cl.Toplevels(); err == nil {
			for _, t := range tls {
				before[t.ID] = true
			}
		}
	}
	command, port := in.Command, 0
	if in.Debug {
		if command, port, err = screen.PrepareDebug(rec, command); err != nil {
			return nil, err
		}
	}
	pid, logPath, err := screen.Launch(s.ctx, rec, command, in.Cwd, in.Env)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"pid": pid, "screen": rec.Name, "log": logPath}
	if in.Debug {
		if err := screen.ConfirmDebug(rec, port, 10*time.Second); err != nil {
			// The app keeps running: the agent can still drive it.
			if se := (*screen.Error)(nil); errors.As(err, &se) {
				se.Msg = fmt.Sprintf("%s; the app runs as pid %d, log %s", se.Msg, pid, logPath)
			}
			return nil, err
		}
		out["debug_port"] = port
		s.startDevtools(rec)
	}
	if clErr != nil || wait <= 0 {
		if clErr != nil {
			out["note"] = "launched; window tracking unavailable: " + clErr.Error()
		}
		return textResult(out), nil
	}
	deadline := time.Now().Add(time.Duration(wait) * time.Millisecond)
	for {
		tls, err := cl.Toplevels()
		if err == nil {
			for _, t := range tls {
				if !before[t.ID] {
					out["window"] = t
					return textResult(out), nil
				}
			}
		}
		if time.Now().After(deadline) {
			out["note"] = fmt.Sprintf("no new window within %d ms; the app may still be starting (use wait with title=...)", wait)
			return textResult(out), nil
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func (s *Server) appClose(in closeIn) (*mcp.CallToolResult, error) {
	if err := refuseDesktop(in.Screen, "app_close has no desktop equivalent"); err != nil {
		return nil, err
	}
	_, cl, err := s.resolve(in.Screen, true)
	if err != nil {
		return nil, err
	}
	closed, err := screen.CloseWindow(cl, in.Toplevel)
	if err != nil {
		return nil, err
	}
	out := map[string]any{"closed": closed}
	if closed != in.Toplevel {
		out["note"] = "the window had remapped and carried a new id, the only window of the screen was closed"
	}
	return textResult(out), nil
}

func (s *Server) mirror(in mirrorIn) (*mcp.CallToolResult, error) {
	if err := refuseDesktop(in.Screen, "mirror has no desktop equivalent"); err != nil {
		return nil, err
	}
	rec, _, err := s.resolve(in.Screen, false)
	if err != nil {
		return nil, err
	}
	if rec.Kind == screen.KindApps {
		return nil, fmt.Errorf("a windows-apps screen has no mirror: use screenshot")
	}
	if in.Open != nil && !*in.Open {
		screen.StopMirror(rec.Name)
		return textResult(map[string]any{"screen": rec.Name, "mirror": "closed"}), nil
	}
	c, err := s.hypr()
	if err != nil {
		return nil, err
	}
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	if err := screen.StartMirror(c, rec, exe, sysd.Available()); err != nil {
		return nil, err
	}
	out := map[string]any{"screen": rec.Name, "mirror": "open"}
	if st, alive := screen.ReadMirror(rec.Name); alive {
		out["workspace_mirror"] = st.Workspace
	}
	return textResult(out), nil
}

func (s *Server) windows(in screenIn) (*mcp.CallToolResult, error) {
	if err := refuseDesktop(in.Screen, "use desktop_windows"); err != nil {
		return nil, err
	}
	_, cl, err := s.resolve(in.Screen, true)
	if err != nil {
		return nil, err
	}
	tls, err := cl.Toplevels()
	if err != nil {
		return nil, err
	}
	if tls == nil {
		tls = []wl.Toplevel{}
	}
	return textResult(tls), nil
}

func (s *Server) screenshot(in shotIn) (*mcp.CallToolResult, error) {
	// window also names a window of a windows-apps screen.
	appsWindow := goos == "windows" && in.Window != "" && !desktop.IsDesktop(in.Screen)
	if err := noWindow(in.Screen, in.Window); err != nil && !appsWindow {
		return nil, err
	}
	cursor := true
	if in.Cursor != nil {
		cursor = *in.Cursor
	}
	o := screen.ShotOptions{Scale: in.Scale, Region: in.Region, Format: in.Format, Cursor: cursor,
		MaxSide: s.cfg.ShotMaxSide, MaxBytes: s.cfg.ShotMaxBytes}
	if in.Path != "" {
		o.MaxBytes = math.MaxInt32 // a file has no inline size budget, so png never falls back to jpeg
	}
	if desktop.IsDesktop(in.Screen) {
		if in.Ref != "" || in.Annotate || in.IfChanged {
			return nil, screen.Errf(screen.CodeUnsupported, "use region or window", "ref, annotate and if_changed work on agent screens, not on the desktop")
		}
		return s.desktopShot(in.Window, in.SettleMs, in.Path, o)
	}
	return s.screenShot(in, o)
}

func (s *Server) click(in clickIn) (*mcp.CallToolResult, error) {
	if err := noWindow(in.Screen, in.Window); err != nil {
		return nil, err
	}
	if err := s.guard(guardCall{Screen: in.Screen, Window: in.Window, At: &[2]int{in.X, in.Y}, Ack: in.Ack}); err != nil {
		return nil, err
	}
	if desktop.IsDesktop(in.Screen) {
		b, err := screen.ParseButton(in.Button)
		if err != nil {
			return nil, err
		}
		return s.desktopPointer(in.Window, in.ScreenshotAfter, in.SettleMs, in.Verify, []image.Point{image.Pt(in.X, in.Y)}, func(p screen.PointerInput) error {
			return screen.Click(p, in.X, in.Y, b, in.Count, in.Modifiers)
		})
	}
	rec, cl, err := s.resolve(in.Screen, true)
	if err != nil {
		return nil, err
	}
	b, err := screen.ParseButton(in.Button)
	if err != nil {
		return nil, err
	}
	v := s.startVerify(in.Verify, cl, image.Pt(in.X, in.Y))
	if err := screen.Click(cl, in.X, in.Y, b, in.Count, in.Modifiers); err != nil {
		return nil, err
	}
	return s.afterAction(rec, cl, in.ScreenshotAfter, in.SettleMs, v)
}

func (s *Server) doubleClick(in moveIn) (*mcp.CallToolResult, error) {
	if err := noWindow(in.Screen, in.Window); err != nil {
		return nil, err
	}
	if err := s.guard(guardCall{Screen: in.Screen, Window: in.Window, At: &[2]int{in.X, in.Y}, Ack: in.Ack}); err != nil {
		return nil, err
	}
	if desktop.IsDesktop(in.Screen) {
		return s.desktopPointer(in.Window, false, 0, in.Verify, []image.Point{image.Pt(in.X, in.Y)}, func(p screen.PointerInput) error {
			return screen.Click(p, in.X, in.Y, wl.ButtonLeft, 2, nil)
		})
	}
	rec, cl, err := s.resolve(in.Screen, true)
	if err != nil {
		return nil, err
	}
	v := s.startVerify(in.Verify, cl, image.Pt(in.X, in.Y))
	if err := screen.Click(cl, in.X, in.Y, wl.ButtonLeft, 2, nil); err != nil {
		return nil, err
	}
	return s.afterAction(rec, cl, false, 0, v)
}

func (s *Server) move(in moveIn) (*mcp.CallToolResult, error) {
	if err := noWindow(in.Screen, in.Window); err != nil {
		return nil, err
	}
	if err := s.guard(guardCall{Screen: in.Screen, Window: in.Window, At: &[2]int{in.X, in.Y}, Ack: in.Ack}); err != nil {
		return nil, err
	}
	if desktop.IsDesktop(in.Screen) {
		return s.desktopHover(in.Window, in.X, in.Y, in.Verify)
	}
	rec, cl, err := s.resolve(in.Screen, true)
	if err != nil {
		return nil, err
	}
	v := s.startVerify(in.Verify, cl, image.Pt(in.X, in.Y))
	if err := cl.Move(in.X, in.Y); err != nil {
		return nil, err
	}
	return s.afterAction(rec, cl, false, 0, v)
}

func (s *Server) scroll(in scrollIn) (*mcp.CallToolResult, error) {
	if err := noWindow(in.Screen, in.Window); err != nil {
		return nil, err
	}
	if err := s.guard(guardCall{Screen: in.Screen, Window: in.Window, At: &[2]int{in.X, in.Y}, Ack: in.Ack}); err != nil {
		return nil, err
	}
	if desktop.IsDesktop(in.Screen) {
		return s.desktopPointer(in.Window, in.ScreenshotAfter, in.SettleMs, in.Verify, []image.Point{image.Pt(in.X, in.Y)}, func(p screen.PointerInput) error {
			return screen.ScrollAt(p, in.X, in.Y, in.Direction, in.Amount)
		})
	}
	rec, cl, err := s.resolve(in.Screen, true)
	if err != nil {
		return nil, err
	}
	v := s.startVerify(in.Verify, cl, image.Pt(in.X, in.Y))
	if err := screen.ScrollAt(cl, in.X, in.Y, in.Direction, in.Amount); err != nil {
		return nil, err
	}
	return s.afterAction(rec, cl, in.ScreenshotAfter, in.SettleMs, v)
}

func (s *Server) drag(in dragIn) (*mcp.CallToolResult, error) {
	if err := noWindow(in.Screen, in.Window); err != nil {
		return nil, err
	}
	// Both ends can be the destructive part: a drop on "Trash" deletes.
	for _, at := range [][2]int{{in.X1, in.Y1}, {in.X2, in.Y2}} {
		if err := s.guard(guardCall{Screen: in.Screen, Window: in.Window, At: &at, Ack: in.Ack}); err != nil {
			return nil, err
		}
	}
	if desktop.IsDesktop(in.Screen) {
		return s.desktopPointer(in.Window, in.ScreenshotAfter, in.SettleMs, in.Verify, []image.Point{image.Pt(in.X1, in.Y1), image.Pt(in.X2, in.Y2)}, func(p screen.PointerInput) error {
			return screen.Drag(p, in.X1, in.Y1, in.X2, in.Y2, time.Duration(in.DurationMs)*time.Millisecond)
		})
	}
	rec, cl, err := s.resolve(in.Screen, true)
	if err != nil {
		return nil, err
	}
	v := s.startVerify(in.Verify, cl, image.Pt(in.X1, in.Y1), image.Pt(in.X2, in.Y2))
	if err := screen.Drag(cl, in.X1, in.Y1, in.X2, in.Y2, time.Duration(in.DurationMs)*time.Millisecond); err != nil {
		return nil, err
	}
	return s.afterAction(rec, cl, in.ScreenshotAfter, in.SettleMs, v)
}

func (s *Server) typeText(in typeIn) (*mcp.CallToolResult, error) {
	if err := s.guard(guardCall{Screen: in.Screen, Ack: in.Ack}); err != nil {
		return nil, err
	}
	if err := refuseDesktop(in.Screen, "use desktop_type"); err != nil {
		return nil, err
	}
	rec, cl, err := s.resolve(in.Screen, true)
	if err != nil {
		return nil, err
	}
	v := s.startVerify(in.Verify, cl)
	if err := cl.Type(in.Text); err != nil {
		return nil, err
	}
	return s.afterAction(rec, cl, in.ScreenshotAfter, in.SettleMs, v)
}

func (s *Server) key(in keyIn) (*mcp.CallToolResult, error) {
	if err := s.guard(guardCall{Screen: in.Screen, Keys: in.Keys, Ack: in.Ack}); err != nil {
		return nil, err
	}
	if err := refuseDesktop(in.Screen, "use desktop_key"); err != nil {
		return nil, err
	}
	rec, cl, err := s.resolve(in.Screen, true)
	if err != nil {
		return nil, err
	}
	v := s.startVerify(in.Verify, cl)
	if err := screen.Keys(cl, in.Keys); err != nil {
		return nil, err
	}
	return s.afterAction(rec, cl, in.ScreenshotAfter, in.SettleMs, v)
}

func (s *Server) wait(in waitIn) (*mcp.CallToolResult, error) {
	if err := refuseDesktop(in.Screen, "wait has no desktop equivalent"); err != nil {
		return nil, err
	}
	if in.Ms > 0 {
		time.Sleep(time.Duration(in.Ms) * time.Millisecond)
	}
	if in.StableMs <= 0 && in.Title == "" {
		return textResult(map[string]string{"status": "ok"}), nil
	}
	_, cl, err := s.resolve(in.Screen, true)
	if err != nil {
		return nil, err
	}
	return s.doWait(cl, in.StableMs, in.Title, in.TimeoutMs)
}

func (s *Server) doWait(cl screen.Surface, stableMs int, title string, timeoutMs int) (*mcp.CallToolResult, error) {
	timeout := 5 * time.Second
	if timeoutMs > 0 {
		timeout = time.Duration(timeoutMs) * time.Millisecond
	}
	out := map[string]any{"status": "ok"}
	if stableMs > 0 {
		if err := screen.WaitStable(cl, time.Duration(stableMs)*time.Millisecond, timeout, s.cfg.StableThreshold); err != nil {
			return nil, err
		}
		out["stable"] = true
	}
	if title != "" {
		re, err := regexp.Compile(title)
		if err != nil {
			return nil, fmt.Errorf("title: %v", err)
		}
		t, err := screen.WaitTitle(cl, re, timeout)
		if err != nil {
			return nil, err
		}
		out["window"] = t
	}
	return textResult(out), nil
}

func (s *Server) batch(in batchIn) (*mcp.CallToolResult, error) {
	if err := refuseDesktop(in.Screen, "call desktop_type and desktop_key one by one"); err != nil {
		return nil, err
	}
	if err := s.guardBatch(in); err != nil {
		return nil, err
	}
	lines, err := perceive.ParseExpect(in.Expect)
	if err != nil {
		return nil, err
	}
	rec, cl, err := s.resolve(in.Screen, true)
	if err != nil {
		return nil, err
	}
	v := s.startVerify(in.Verify, cl)
	results := make([]batchResult, len(in.Actions))
	failed := false
	for i, a := range in.Actions {
		results[i].Op = a.Op
		if failed {
			results[i].Status = "skipped"
			continue
		}
		if err := s.runAction(cl, a); err != nil {
			results[i].Status, results[i].Error = "error", err.Error()
			failed = true
			continue
		}
		results[i].Status = "ok"
	}
	if failed {
		data, _ := json.MarshalIndent(results, "", "  ")
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: string(data)}}}, nil
	}
	var res *mcp.CallToolResult
	if !in.ScreenshotAfter {
		res = textResult(results)
		noteVerdict(res, v.finish(verifySettle))
	} else {
		if res, err = s.afterAction(rec, cl, true, in.SettleMs, v); err != nil {
			return nil, err
		}
		data, _ := json.MarshalIndent(results, "", "  ")
		res.Content = append(res.Content, &mcp.TextContent{Text: string(data)})
	}
	if len(lines) > 0 {
		ctx, cancel := context.WithTimeout(context.Background(), perceiveTimeout)
		defer cancel()
		t := s.table(rec)
		src, err := perceive.Choose(ctx, rec, cl, t.SourceName())
		if err != nil {
			return nil, fmt.Errorf("the actions ran, but expect cannot read the screen: %v", err)
		}
		defer src.Close()
		applyExpect(ctx, res, src, t, lines)
	}
	return res, nil
}

func (s *Server) runAction(cl screen.Surface, a batchAction) error {
	switch strings.ToLower(a.Op) {
	case "click":
		b, err := screen.ParseButton(a.Button)
		if err != nil {
			return err
		}
		return screen.Click(cl, a.X, a.Y, b, a.Count, a.Modifiers)
	case "double_click":
		return screen.Click(cl, a.X, a.Y, wl.ButtonLeft, 2, nil)
	case "move":
		return cl.Move(a.X, a.Y)
	case "scroll":
		return screen.ScrollAt(cl, a.X, a.Y, a.Direction, a.Amount)
	case "drag":
		return screen.Drag(cl, a.X, a.Y, a.X2, a.Y2, 0)
	case "type":
		return cl.Type(a.Text)
	case "key":
		return screen.Keys(cl, a.Keys)
	case "wait":
		if a.Ms > 0 {
			time.Sleep(time.Duration(a.Ms) * time.Millisecond)
		}
		if a.StableMs > 0 || a.Title != "" {
			_, err := s.doWait(cl, a.StableMs, a.Title, a.TimeoutMs)
			return err
		}
		return nil
	}
	return fmt.Errorf("unknown op %q (click, double_click, move, scroll, drag, type, key, wait)", a.Op)
}
