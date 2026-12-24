package mcpserver

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/hexadecimil/offstage/internal/desktop"
	"github.com/hexadecimil/offstage/internal/perceive"
	"github.com/hexadecimil/offstage/internal/registry"
	"github.com/hexadecimil/offstage/internal/reviewhtml"
	"github.com/hexadecimil/offstage/internal/screen"
	"github.com/hexadecimil/offstage/internal/session"
)

type stepsIn struct {
	Ack              string `json:"ack,omitempty" jsonschema:"reason for an ack_required block"`
	Screen           string `json:"screen,omitempty"`
	Window           string `json:"window,omitempty" jsonschema:"screen desktop: window of the snapshot"`
	Steps            string `json:"steps" jsonschema:"one step per line; # starts a comment"`
	Source           string `json:"source,omitempty" jsonschema:"source to read: default the source of the last snapshot; mixed adds OCR text the tree lacks (icon views, terminals)"`
	TimeoutMs        int    `json:"timeout_ms,omitempty" jsonschema:"ms an expect line or a missing LOC waits, default 2000"`
	ReportPath       string `json:"report_path,omitempty" jsonschema:"write a private offline review to this new .html file"`
	BeforeCheckpoint string `json:"before_checkpoint,omitempty" jsonschema:"select an owned checkpoint RUN/NAME for the report"`
	AfterCheckpoint  string `json:"after_checkpoint,omitempty" jsonschema:"select an owned checkpoint RUN/NAME for the report"`
}

const (
	stepsTimeout    = 2 * time.Minute
	defaultExpectMs = 2000
)

// stepsPoll is the wait between two reads of an expect line.
var stepsPoll = 100 * time.Millisecond

func (s *Server) registerSteps(srv *mcp.Server) {
	tool(s, srv, "steps", `Run native-app steps in one call, by locator instead of ref. One per line: click|double_click|open|hover LOC (open = click then Return), fill LOC "text" (replaces the text of a field), type LOC "text" (type "text" alone goes to the focused element: a terminal, an editor), scroll LOC up|down, key ctrl+s, expect LOC CHECK (retries until timeout_ms). LOC is role=button name="Save" (name~"part" for a substring); in="Billing" keeps the matches inside that container and nth=2 picks one. A LOC that matches nothing is read again until timeout_ms, so a step can target the view that the step before it opens. Stops at the first failure: a missing or ambiguous LOC fails. Put try before a step to skip it when its LOC is absent (try click name="Accept cookies"). The reply starts with "ok (" or "FAILED line N". Set report_path to export a local HTML review.`, s.steps)
}

// step is one parsed line.
type step struct {
	n      int // line number in the script, from 1
	raw    string
	verb   string // click, double_click, open, hover, type, fill, scroll, key or expect
	try    bool   // skip the step when its locator matches nothing
	loc    perceive.ExpectLine
	text   string
	focus  bool // type without a locator: the text goes to the focused element
	dir    string
	keys   []string
	expect []perceive.ExpectLine
}

// parseSteps parses the script. An error reads "FAILED line N: ..." so that
// a bad line reports like a failed one, and before any step runs.
func parseSteps(script string) ([]step, error) {
	var out []step
	for i, raw := range strings.Split(script, "\n") {
		raw = strings.TrimSpace(raw)
		if raw == "" || strings.HasPrefix(raw, "#") {
			continue
		}
		st, err := parseStep(raw)
		if err != nil {
			return nil, fmt.Errorf("FAILED line %d: %s: %v", i+1, raw, err)
		}
		st.n = i + 1
		out = append(out, st)
	}
	if len(out) == 0 {
		return nil, fmt.Errorf("FAILED line 0: steps has no step")
	}
	return out, nil
}

func parseStep(raw string) (step, error) {
	verb, rest, _ := strings.Cut(raw, " ")
	rest = strings.TrimSpace(rest)
	st := step{raw: raw, verb: verb}
	var err error
	switch verb {
	case "try":
		if st, err = parseStep(rest); err != nil {
			return st, err
		}
		if st.try || st.focus || st.verb == "key" || st.verb == "expect" {
			return st, fmt.Errorf("try needs a step with a LOC, for example try click name=\"Accept\"")
		}
		st.raw, st.try = raw, true
	case "click", "double_click", "open", "hover":
		st.loc, err = perceive.ParseLoc(rest)
	case "type", "fill":
		i := quotedStart(rest)
		if i < 0 && verb == "type" {
			return st, fmt.Errorf(`type needs LOC "text", or only "text" for the focused element`)
		}
		if i <= 0 && verb == "fill" {
			return st, fmt.Errorf(`fill needs LOC "text"`)
		}
		if st.text, err = strconv.Unquote(rest[i:]); err != nil {
			return st, fmt.Errorf(`the text is not a quoted string (write \\ for a backslash and \" for a quote): %v`, err)
		}
		if st.focus = i == 0; !st.focus {
			st.loc, err = perceive.ParseLoc(rest[:i])
		}
	case "scroll":
		i := strings.LastIndex(rest, " ")
		if i < 0 || !slices.Contains([]string{"up", "down", "left", "right"}, rest[i+1:]) {
			return st, fmt.Errorf("scroll needs LOC up, down, left or right")
		}
		st.dir = rest[i+1:]
		st.loc, err = perceive.ParseLoc(rest[:i])
	case "key":
		if st.keys = strings.Fields(rest); len(st.keys) == 0 {
			return st, fmt.Errorf("key needs keys, for example ctrl+s")
		}
	case "expect":
		if st.expect, err = perceive.ParseExpect(rest); err == nil && len(st.expect) == 0 {
			err = fmt.Errorf("expect needs LOC CHECK")
		}
	default:
		err = fmt.Errorf("unknown step %q (click, double_click, open, hover, type, fill, scroll, key, expect, try)", verb)
	}
	return st, err
}

// quotedStart returns the index of the first quote that starts a word, so
// that the quotes of name="..." do not count, or -1.
func quotedStart(s string) int {
	in := false
	for i := 0; i < len(s); i++ {
		switch {
		case in && s[i] == '\\':
			i++
		case in && s[i] == '"':
			in = false
		case s[i] == '"' && (i == 0 || s[i-1] == ' '):
			return i
		case s[i] == '"':
			in = true
		}
	}
	return -1
}

// stepEnv is what the steps run against. act is the act tool.
type stepEnv struct {
	src    perceive.Source
	t      *perceive.Table
	in     stepsIn
	act    func(context.Context, actIn) (*mcp.CallToolResult, error)
	review *reviewhtml.Run
	// skipped, when set, gets the line of each try step that found nothing.
	skipped *[]int
}

// tryWait is how long a try step waits for its element at most: a banner that
// is usually absent must not cost the whole timeout on each run.
const tryWait = 500 * time.Millisecond

const reasonNotFound = "Element not found"

// run runs the steps. It returns "" when all pass, else the report of the
// first failure, which starts with "FAILED line N".
func (e stepEnv) run(ctx context.Context, steps []step, expectWait time.Duration) string {
	for i, st := range steps {
		var why, reason string
		if st.verb == "expect" {
			why = e.expect(ctx, st, expectWait)
			reason = "Expectation not met"
		} else {
			wait := expectWait
			if st.try {
				wait = min(wait, tryWait)
			}
			why, reason = e.action(ctx, st, wait)
			if st.try && reason == reasonNotFound {
				if e.skipped != nil {
					*e.skipped = append(*e.skipped, st.n)
				}
				if e.review != nil {
					e.review.Rows[i].Reason = "Optional element absent"
				}
				continue
			}
		}
		if why != "" {
			if e.review != nil {
				e.review.Status = reviewhtml.Failed
				e.review.Rows[i].Status, e.review.Rows[i].Reason = reviewhtml.Failed, reason
			}
			return fmt.Sprintf("FAILED line %d: %s: %s\npassed %d of %d steps", st.n, st.raw, why, i, len(steps))
		}
		if e.review != nil {
			e.review.Rows[i].Status = reviewhtml.Passed
		}
	}
	return ""
}

// okLine is the reply of a run that passed. It names the try steps that did
// nothing, so that "ok" never hides them.
func okLine(steps int, took time.Duration, skipped []int) string {
	s := fmt.Sprintf("ok (%d steps, %d ms)", steps, took.Milliseconds())
	if len(skipped) > 0 {
		s += fmt.Sprintf("; skipped, element absent: line %s", strings.Trim(strings.ReplaceAll(fmt.Sprint(skipped), " ", ", "), "[]"))
	}
	return s
}

// action resolves the one node of the step and acts on it as act does. A
// key step, and a type step without a locator, go to the focus, so they need
// no node: a screen that shows no element (a terminal) takes them too. On
// the desktop act needs a ref, so any node serves for key. A locator that matches nothing is read again until wait ends, so a step can
// target a view that the step before it opens.
func (e stepEnv) action(ctx context.Context, st step, wait time.Duration) (string, string) {
	if st.focus || st.verb == "key" {
		if !desktop.IsDesktop(e.in.Screen) {
			return e.send(ctx, st, "")
		}
		if st.focus {
			return `type needs a locator on the desktop`, "Type needs a locator"
		}
	}
	deadline := time.Now().Add(wait)
	got, near, err := perceive.Locate(ctx, e.src, e.t, st.loc)
	for err == nil && len(got) == 0 && st.verb != "key" && time.Now().Before(deadline) && ctx.Err() == nil {
		select {
		case <-ctx.Done():
		case <-time.After(stepsPoll):
		}
		got, near, err = perceive.Locate(ctx, e.src, e.t, st.loc)
	}
	switch {
	case err != nil:
		return err.Error(), "Could not read the target"
	case len(got) == 0 && st.verb == "key":
		return "not_found: no element on the screen", "No element on the screen"
	case len(got) == 0:
		why := "not_found: no element matches"
		if len(near) > 0 {
			why += "\nnearest: " + strings.Join(near, ", ")
		}
		return why, reasonNotFound
	case len(got) > 1 && st.verb != "key":
		return fmt.Sprintf("duplicate: %d elements match (%s); add nth=, in=, role= or an exact name=",
			len(got), strings.Join(perceive.Candidates(got[:min(len(got), 4)]), ", ")), "Multiple elements matched"
	}
	return e.send(ctx, st, got[0].Ref)
}

// send runs the step through act. An empty ref means the focused element.
func (e stepEnv) send(ctx context.Context, st step, ref string) (string, string) {
	off := false // the expect lines are the check
	res, err := e.act(ctx, actIn{Ack: e.in.Ack, Screen: e.in.Screen, Window: e.in.Window, Ref: ref, Op: st.verb,
		Text: st.text, Keys: st.keys, Direction: st.dir, Verify: &off})
	switch {
	case err != nil:
		return err.Error(), "Native action failed"
	case res != nil && res.IsError:
		return resultText(res), "Native action failed"
	}
	return "", ""
}

// expect reads the screen every stepsPoll until the line holds or wait ends.
func (e stepEnv) expect(ctx context.Context, st step, wait time.Duration) string {
	deadline := time.Now().Add(wait)
	for {
		report, ok := perceive.CheckExpect(ctx, e.src, e.t, st.expect)
		if ok {
			return ""
		}
		if !time.Now().Before(deadline) || ctx.Err() != nil {
			return fmt.Sprintf("not met after %d ms\n%s", wait.Milliseconds(), report)
		}
		select {
		case <-ctx.Done():
		case <-time.After(stepsPoll):
		}
	}
}

// stepsSource is the source steps reads, given the screen's pinned one.
// Steps finds each node again by locator, so it needs no pin for its refs.
// An OCR pin has no roles, and a snapshot taken before the app joined
// AT-SPI leaves one, so steps chooses again.
func stepsSource(pin string) string {
	if pin == "ocr" {
		return "auto"
	}
	return pin
}

func (s *Server) steps(in stepsIn) (result *mcp.CallToolResult, runErr error) {
	var review *reviewhtml.Run
	if in.ReportPath != "" {
		review = &reviewhtml.Run{Title: "Native run", Item: "Steps", Status: reviewhtml.Incomplete, Reason: "Could not open the target."}
		defer func() {
			selection := reviewhtml.Selection{Before: in.BeforeCheckpoint, After: in.AfterCheckpoint}
			if err := reviewhtml.Write(in.ReportPath, *review, selection, session.Current()); err != nil {
				warning := fmt.Errorf("HTML review: %w", err)
				switch {
				case runErr != nil:
					runErr = fmt.Errorf("%w\n%s", runErr, warning)
				case result != nil:
					result.Content = append(result.Content, &mcp.TextContent{Text: warning.Error()})
				default:
					runErr = warning
				}
			} else if result != nil {
				result.Content = append(result.Content, &mcp.TextContent{Text: "HTML review saved: " + in.ReportPath})
			}
		}()
	} else if in.BeforeCheckpoint != "" || in.AfterCheckpoint != "" {
		return nil, fmt.Errorf("checkpoint selection needs report_path")
	}
	if err := noWindow(in.Screen, in.Window); err != nil {
		return nil, err
	}
	steps, err := parseSteps(in.Steps)
	if err != nil {
		if review != nil {
			var line int
			_, _ = fmt.Sscanf(err.Error(), "FAILED line %d:", &line)
			review.Status, review.Reason = reviewhtml.Failed, ""
			review.Rows = []reviewhtml.Row{{Name: "Script", Status: reviewhtml.Failed, Line: line, Reason: "Invalid step"}}
		}
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: err.Error()}}}, nil
	}
	if review != nil {
		for _, st := range steps {
			review.Rows = append(review.Rows, reviewhtml.Row{Name: st.verb, Line: st.n, Status: reviewhtml.NotRun})
		}
	}
	ctx, cancel := context.WithTimeout(context.Background(), stepsTimeout)
	defer cancel()
	var src perceive.Source
	var t *perceive.Table
	if desktop.IsDesktop(in.Screen) {
		conn, target, err := s.desktopTarget(in.Window)
		if err != nil {
			return nil, err
		}
		defer conn.CL.Close()
		t = s.tableAt(desktopKey(in.Window))
		want := stepsSource(t.SourceName())
		if in.Source != "" {
			want = in.Source
		}
		if src, err = perceive.ChooseDesktop(ctx, conn, target, want); err != nil {
			return nil, err
		}
	} else {
		var cl screen.Surface
		var rec *registry.Screen
		if cl, src, t, rec, err = s.source(ctx, in.Screen, in.Source); err != nil {
			return nil, err
		}
		if want := stepsSource(src.Name()); want != src.Name() {
			if again, err := perceive.Choose(ctx, rec, cl, want); err == nil {
				src.Close()
				src = again
			}
		}
	}
	defer src.Close()
	wait := defaultExpectMs * time.Millisecond
	if in.TimeoutMs > 0 {
		wait = time.Duration(in.TimeoutMs) * time.Millisecond
	}
	start := time.Now()
	var skipped []int
	env := stepEnv{src: src, t: t, in: in, act: s.actContext, review: review, skipped: &skipped}
	if review != nil {
		review.Status, review.Reason = reviewhtml.Passed, ""
	}
	if why := env.run(ctx, steps, wait); why != "" {
		return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: why}}}, nil
	}
	return plain(okLine(len(steps), time.Since(start), skipped)), nil
}
