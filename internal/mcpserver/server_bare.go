package mcpserver

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"reflect"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/hexadecimil/offstage/internal/audit"
	"github.com/hexadecimil/offstage/internal/bare"
	"github.com/hexadecimil/offstage/internal/registry"
	"github.com/hexadecimil/offstage/internal/report"
	"github.com/hexadecimil/offstage/internal/screen"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// registerBare copies the bundled engine's schemas rather than maintaining
// another set of browser commands. Native app tools keep their screen schemas.
func (s *Server) registerBare(ctx context.Context, srv *mcp.Server) error {
	b, err := bare.Start(ctx, "")
	if err != nil {
		return err
	}
	if s.bare == nil {
		s.bare = map[string]*mcp.ClientSession{}
	}
	s.bare[""] = b
	for t, err := range b.Tools(ctx, nil) {
		if err != nil {
			s.closeBare()
			return err
		}
		original := t.Name
		copy := *t
		copy.Name = "browser_" + original
		copy.Description = t.Description
		raw, err := json.Marshal(t.InputSchema)
		if err != nil {
			s.closeBare()
			return err
		}
		var schema map[string]any
		if err := json.Unmarshal(raw, &schema); err != nil {
			s.closeBare()
			return err
		}
		props, _ := schema["properties"].(map[string]any)
		if props == nil {
			props = map[string]any{}
			schema["properties"] = props
		}
		props["screen"] = map[string]any{"type": "string", "description": "owned offstage cage screen for a visible browser; omit for headless"}
		copy.InputSchema = schema
		copy.OutputSchema = nil // replies are text, see briefReply
		_, hasWindow := props["window"]
		if hasWindow {
			props["window"] = map[string]any{"type": "boolean", "description": "Managed by offstage: pass screen to show the browser in a cage; headless otherwise"}
		}
		srv.AddTool(&copy, func(ctx context.Context, req *mcp.CallToolRequest) (result *mcp.CallToolResult, err error) {
			// Handler errors are tool failures, not JSON-RPC protocol failures.
			defer func() {
				if err != nil {
					result = plain(err.Error())
					result.IsError = true
					err = nil
				}
			}()
			var entry *audit.Entry
			// The timer starts before any wait, so the journal shows queue time.
			start := time.Now()
			var full *mcp.CallToolResult // the timeline keeps the reply of Bare, not the brief one
			defer func() {
				if entry != nil {
					s.recordTimeline(*entry, full)
				}
			}()
			var args map[string]any
			if err := json.Unmarshal(req.Params.Arguments, &args); err != nil {
				return nil, err
			}
			if args == nil {
				args = map[string]any{}
			}
			_, sized := args["max_chars"] // the caller chose the size: cut nothing
			metadata := timelineMetadata(args)
			journal := journalEntries(original, args)
			result, err = s.callBare(ctx, original, args, hasWindow)
			normalizeBareResult(original, result)
			full = result
			// The audit keeps only the code of err, never its text.
			failed := err
			if err == nil && result != nil && result.IsError {
				failed = fmt.Errorf("Bare tool failed")
				if strings.HasPrefix(textResultText(result), "withheld:") {
					failed = &screen.Error{Code: screen.CodeWithheld, Msg: "Bare withheld a capture"}
				} else if strings.HasPrefix(textResultText(result), "FAILED page: status ") {
					failed = &screen.Error{Code: screen.CodePageStatus, Msg: "the page answered with an HTTP error status"}
				} else if sc, ok := result.StructuredContent.(map[string]any); ok {
					if f, ok := sc["failure"].(map[string]any); ok && f["code"] == string(screen.CodeInvalidArgs) {
						failed = &screen.Error{Code: screen.CodeInvalidArgs, Msg: "Bare refused the arguments"}
					}
				}
			}
			// Bare arguments can contain credentials and scripts. Log metadata only.
			metadata = append(metadata, audit.WithDuration(time.Since(start)))
			recordedEntry := audit.Record(copy.Name, struct{}{}, failed, metadata...)
			entry = &recordedEntry
			writeJournal(journal, failed, result, time.Since(start))
			msg := ""
			if failed != nil {
				msg = logBlock(recordedEntry, err, result)
			}
			autoReport(recordedEntry, msg, []*Server{s})
			return briefReply(original, result, !sized && args["diff"] != false), err
		})
	}
	s.applyProfile(srv)
	return nil
}

// bareLife counts the calls in flight on one Bare client: a call holds the
// read lock while its RPC runs, and a close takes the write lock, so it waits
// for them. closed is read and written under that lock.
type bareLife struct {
	sync.RWMutex
	closed bool
}

var errBareClosed = errors.New("Bare session closed; retry the call")

// lifeOf returns the in-flight guard of b. The caller holds s.mu.
func (s *Server) lifeOf(b *mcp.ClientSession) *bareLife {
	if s.bareLife == nil {
		s.bareLife = map[*mcp.ClientSession]*bareLife{}
	}
	l := s.bareLife[b]
	if l == nil {
		l = &bareLife{}
		s.bareLife[b] = l
	}
	return l
}

// sessLock returns the one-slot queue of a Bare session, keyed by backend and
// session name. The caller holds s.mu.
func (s *Server) sessLock(key, session string) chan struct{} {
	if s.bareSess == nil {
		s.bareSess = map[string]chan struct{}{}
	}
	k := key + "\x00" + session
	c := s.bareSess[k]
	if c == nil {
		c = make(chan struct{}, 1)
		s.bareSess[k] = c
	}
	return c
}

// closeClient closes b after the calls in flight on it end. The caller holds
// s.mu. A call in flight never takes s.mu, so the wait ends with its RPC.
func (s *Server) closeClient(b *mcp.ClientSession) {
	l := s.lifeOf(b)
	l.Lock()
	l.closed = true
	_ = b.Close()
	l.Unlock()
	delete(s.bareLife, b)
}

func (s *Server) hint(key string) string {
	s.hintMu.Lock()
	defer s.hintMu.Unlock()
	return s.bareSessionHints[key]
}

// setHint remembers the Bare session of the last call on a backend; an empty
// name forgets it.
func (s *Server) setHint(key, name string) {
	s.hintMu.Lock()
	defer s.hintMu.Unlock()
	if name == "" {
		delete(s.bareSessionHints, key)
		return
	}
	if s.bareSessionHints == nil {
		s.bareSessionHints = map[string]string{}
	}
	s.bareSessionHints[key] = name
}

// journalMu keeps the journal file whole when calls of several sessions end together.
var journalMu sync.Mutex

// bareClient finds, or starts, the Bare client for the call and removes the
// screen argument. The caller holds s.mu.
func (s *Server) bareClient(ctx context.Context, args map[string]any, hasWindow bool, rec *registry.Screen) (*mcp.ClientSession, string, error) {
	key := ""
	if rec != nil {
		if rec.Headed {
			return nil, "", fmt.Errorf("use chrome_navigate, snapshot and act on a headed Chrome screen")
		}
		if rec.Kind == screen.KindHeadless || rec.Kind == screen.KindApps {
			return nil, "", fmt.Errorf("use browser_open without screen for a headless Bare session")
		}
		key = tableKey(rec)
		if s.bare[key] == nil {
			display := rec.InnerDisplay
			if display == "" {
				inner, err := registry.ReadInner(rec.Name)
				if err != nil {
					return nil, "", err
				}
				display = inner["WAYLAND_DISPLAY"]
			}
			if display == "" {
				return nil, "", fmt.Errorf("screen %s has no Wayland socket", rec.Name)
			}
			b, err := bare.Start(ctx, display)
			if err != nil {
				return nil, "", err
			}
			s.bare[key] = b
		}
	}
	delete(args, "screen")
	// Window creation is controlled by the cage binding, never by the host desktop.
	if hasWindow {
		args["window"] = key != ""
	}
	b := s.bare[key]
	if b == nil {
		return nil, "", fmt.Errorf("Bare is unavailable; restart the offstage MCP server")
	}
	return b, key, nil
}

// callBare runs one Bare call. It takes s.mu only to find the client. Calls on
// one Bare session run in order; calls on other sessions run at the same time.
func (s *Server) callBare(ctx context.Context, name string, args map[string]any, hasWindow bool) (*mcp.CallToolResult, error) {
	sessionName, _ := args["session"].(string)
	if sessionName == "" {
		sessionName = "main"
	}
	s.mu.Lock()
	var rec *registry.Screen
	if v, ok := args["screen"]; ok {
		nameArg, ok := v.(string)
		if !ok || nameArg == "" {
			s.mu.Unlock()
			return nil, fmt.Errorf("screen must name an owned cage screen")
		}
		var err error
		rec, _, err = s.resolve(nameArg, false)
		if err != nil {
			s.mu.Unlock()
			return nil, err
		}
		if bareMutates(name) {
			// Gate the resolved cage before starting its client and hold
			// the gate through the end of the call.
			release, err := screen.Gate(rec.Name)
			if err != nil {
				s.mu.Unlock()
				return nil, err
			}
			defer release()
		}
	}
	b, key, err := s.bareClient(ctx, args, hasWindow, rec)
	var life *bareLife
	var queue chan struct{}
	if err == nil {
		life, queue = s.lifeOf(b), s.sessLock(key, sessionName)
	}
	s.mu.Unlock()
	if err != nil {
		return nil, err
	}
	select {
	case queue <- struct{}{}:
		defer func() { <-queue }()
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	life.RLock()
	if life.closed {
		life.RUnlock()
		return nil, errBareClosed
	}
	result, err := b.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	life.RUnlock()
	if err == nil && result != nil {
		if name == "close" && !result.IsError {
			s.setHint(key, "")
		} else {
			s.setHint(key, sessionName)
		}
	}
	return result, err
}

func (s *Server) closeBare() {
	s.mu.Lock()
	defer s.mu.Unlock()
	for key, b := range s.bare {
		s.closeClient(b)
		delete(s.bare, key)
	}
}

// Bare's report tools use a documented compact receipt or a JSON report.
// Page text and diagnostic tools must never be classified from their contents.
func normalizeBareResult(name string, result *mcp.CallToolResult) {
	if result == nil {
		return
	}
	switch name {
	case "open", "act", "step", "run_steps", "run_suite", "close":
	default:
		return
	}
	text := strings.TrimSpace(textResultText(result))
	var report struct {
		OK *bool `json:"ok"`
	}
	failed := false
	known := false
	if json.Unmarshal([]byte(text), &report) == nil && report.OK != nil {
		failed = !*report.OK
		known = true
	} else if strings.HasPrefix(text, "FAILED ") {
		failed = true
		known = true
	} else if strings.HasPrefix(text, "ok (") {
		known = true
	}
	if failed {
		result.IsError = true
	}
	if known && result.StructuredContent == nil {
		// Some MCP clients show only the structured content, so it carries the receipt text too.
		result.StructuredContent = map[string]any{"ok": !failed, "result_source": "bare_report", "text": text}
	} else if sc, ok := result.StructuredContent.(map[string]any); ok {
		dropJSONCopy(result, sc)
	}
	if sc, ok := result.StructuredContent.(map[string]any); ok && text != "" && sc["text"] == nil {
		// Bare's act sends a status object; the receipt and diff are only in the text block.
		sc["text"] = text
	}
}

// maxDiffLines is how many element lines of a page diff reach the agent.
const maxDiffLines = 40

var (
	diffLine    = regexp.MustCompile(`^\s*\*?\[e\d+\] `)
	moreRemoved = regexp.MustCompile(`… (\d+) more removed`)
)

// briefReply returns what the agent reads of a Bare reply: the text only. The
// structured content holds the same text again, plus a second list of the
// refs, and clients show it instead of the text. A status that the text does
// not tell becomes one line. fold also cuts a long page diff.
func briefReply(tool string, res *mcp.CallToolResult, fold bool) *mcp.CallToolResult {
	if res == nil {
		return nil
	}
	sc, ok := res.StructuredContent.(map[string]any)
	if !ok {
		return res
	}
	switch tool {
	case "open", "act", "step", "run_steps", "run_suite", "close":
	default:
		return res
	}
	text := textResultText(res)
	if text == "" {
		return res
	}
	brief := *res
	brief.StructuredContent = nil
	short := text
	if fold {
		short = foldDiff(text)
	}
	var notes []string
	if v, _ := sc["action_status"].(string); v != "" && v != "completed" {
		notes = append(notes, "action: "+v)
	}
	if v, _ := sc["page_status"].(string); v != "" && v != "ready" {
		notes = append(notes, "page: "+v)
	}
	if v, _ := sc["verification"].(string); v != "" && v != "not_requested" && !strings.Contains(text, "verification:") {
		notes = append(notes, "verification: "+v)
	}
	if len(notes) > 0 {
		short += "\n" + strings.Join(notes, ", ")
	}
	brief.Content = append([]mcp.Content(nil), res.Content...)
	for i, c := range brief.Content {
		if _, ok := c.(*mcp.TextContent); ok {
			brief.Content[i] = &mcp.TextContent{Text: short}
			break
		}
	}
	return &brief
}

// foldDiff keeps the first maxDiffLines element lines of a reply and counts
// the rest, and gives the number of a long list of removed refs: a removed
// ref answers with a clear error when it is used.
func foldDiff(text string) string {
	var out []string
	seen, at := 0, 0
	for _, l := range strings.Split(text, "\n") {
		if diffLine.MatchString(l) {
			if seen++; seen > maxDiffLines {
				continue
			}
			at = len(out) + 1
		} else if list, ok := strings.CutPrefix(l, "removed: "); ok {
			n := strings.Count(list, ",") + 1
			if m := moreRemoved.FindStringSubmatch(list); m != nil {
				more, _ := strconv.Atoi(m[1])
				n += more
			}
			if n > 5 {
				l = fmt.Sprintf("removed: %d refs", n)
			}
		}
		out = append(out, l)
	}
	if seen > maxDiffLines {
		out = slices.Insert(out, at, fmt.Sprintf("… %d more lines: browser_find, or browser_snapshot for the whole outline", seen-maxDiffLines))
	}
	return strings.Join(out, "\n")
}

// dropJSONCopy removes the text blocks after the first that only repeat the
// structured content as JSON. The receipt block stays.
func dropJSONCopy(res *mcp.CallToolResult, sc map[string]any) {
	raw, err := json.Marshal(sc)
	if err != nil {
		return
	}
	var want any
	if json.Unmarshal(raw, &want) != nil {
		return
	}
	kept := res.Content[:0]
	for i, c := range res.Content {
		if t, ok := c.(*mcp.TextContent); ok && i > 0 {
			var got any
			if json.Unmarshal([]byte(t.Text), &got) == nil && reflect.DeepEqual(got, want) {
				continue
			}
		}
		kept = append(kept, c)
	}
	res.Content = kept
}

func textResultText(res *mcp.CallToolResult) string {
	for _, c := range res.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			return t.Text
		}
	}
	return ""
}

// journalEntries builds the journal lines of one Bare call from a copy of its
// arguments. It keeps no typed text, eval code, URL query, cookie or secret:
// only the arguments named here are read. A steps call gives one line per step.
func journalEntries(tool string, args map[string]any) []report.JournalEntry {
	str := func(k string) string { v, _ := args[k].(string); return v }
	browser := str("session")
	if browser == "" {
		browser = "main"
	}
	e := report.JournalEntry{Browser: browser, Tool: tool, Op: str("op"), Key: str("key")}
	if u := str("url"); u != "" && (tool == "open" || e.Op == "goto") {
		e.URL = report.URLPath(u)
	}
	if v, ok := args["dy"].(float64); ok {
		e.DY = v
	}
	if ref := str("ref"); ref != "" {
		e.Loc = "ref=" + ref
	} else if loc := str("loc"); loc != "" {
		e.Loc = loc
	} else if tool == "find" {
		var parts []string
		for _, k := range []string{"role", "name", "label", "text", "placeholder", "css"} {
			if v := str(k); v != "" {
				parts = append(parts, fmt.Sprintf("%s=%q", k, v))
			}
		}
		e.Loc = strings.Join(parts, " ")
	}
	if e.Op == "type" || e.Op == "fill" {
		e.TextLen = len([]rune(str("text")))
	}
	if code := str("js"); tool == "eval" && code != "" {
		e.CodeLen, e.CodeHash = len([]rune(code)), report.CodeHash(code)
	}
	if ex := str("expect"); ex != "" {
		var lines []string
		for _, l := range strings.Split(ex, "\n") {
			if l = report.StepLine(l); l != "" {
				lines = append(lines, l)
			}
		}
		e.Expect = strings.Join(lines, "; ")
	}
	if steps := str("steps"); steps != "" && (tool == "step" || tool == "run_steps") {
		var out []report.JournalEntry
		for _, l := range strings.Split(steps, "\n") {
			l = report.StepLine(l)
			if l == "" || strings.HasPrefix(l, "#") {
				continue
			}
			se := report.JournalEntry{Browser: browser, Tool: tool, Op: strings.Fields(l)[0], Loc: l}
			out = append(out, se)
		}
		if len(out) > 0 {
			return out
		}
	}
	return []report.JournalEntry{e}
}

var fallbackJournalID = "mcp-stdio-" + rand.Text()

// journalIdentity keeps calls from stdio processes without a session ID separate.
func journalIdentity() (id, client string) {
	id, client = audit.Session()
	if id == "" {
		id = fallbackJournalID
	}
	return id, client
}

// writeJournal finishes the journal lines with the result and writes them.
// A write error never fails the tool call.
func writeJournal(entries []report.JournalEntry, failed error, result *mcp.CallToolResult, d time.Duration) {
	status, page, failure := "ok", "", ""
	if result != nil {
		if sc, ok := result.StructuredContent.(map[string]any); ok {
			page, _ = sc["page_status"].(string)
			if f, ok := sc["failure"].(map[string]any); ok {
				failure, _ = f["code"].(string)
			}
		}
	}
	if failed != nil {
		status = "error"
		var se *screen.Error
		if errors.As(failed, &se) {
			status = string(se.Code)
		} else if failure != "" {
			status = failure
		}
	}
	id, client := journalIdentity()
	journalMu.Lock()
	defer journalMu.Unlock()
	for _, e := range entries {
		e.Session, e.Client = id, client
		e.Status, e.PageStatus, e.Failure = status, page, failure
		if len(entries) == 1 {
			e.Ms = d.Milliseconds()
		}
		_ = report.LogJournal(e)
	}
}
