package mcpserver

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/hexadecimil/offstage/internal/perceive"
)

// stepsSrc is a source whose nodes the test changes. reads counts Nodes calls.
type stepsSrc struct {
	mu     sync.Mutex
	nodes  []perceive.Node
	reads  int
	onRead func(reads int, add func(perceive.Node))
}

func (s *stepsSrc) Name() string { return "atspi" }
func (s *stepsSrc) Nodes(context.Context) ([]perceive.Node, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.reads++
	if s.onRead != nil {
		s.onRead(s.reads, func(n perceive.Node) { s.nodes = append(s.nodes, n) })
	}
	return append([]perceive.Node(nil), s.nodes...), nil
}
func (*stepsSrc) Reveal(context.Context, string) (perceive.Node, error) { return perceive.Node{}, nil }
func (*stepsSrc) Press(context.Context, string) error                   { return nil }
func (*stepsSrc) Close() error                                          { return nil }

func (s *stepsSrc) add(n perceive.Node) {
	s.mu.Lock()
	s.nodes = append(s.nodes, n)
	s.mu.Unlock()
}

// newStepEnv returns an env whose act records the calls. Clicking a button
// named Save adds a "Saved" label, as a real app would.
func newStepEnv(t *testing.T, nodes ...perceive.Node) (stepEnv, *stepsSrc, *[]actIn) {
	t.Helper()
	old := stepsPoll
	stepsPoll = 5 * time.Millisecond
	t.Cleanup(func() { stepsPoll = old })
	src := &stepsSrc{nodes: nodes}
	tb := perceive.NewTable()
	var calls []actIn
	env := stepEnv{src: src, t: tb, in: stepsIn{Screen: "s"}}
	env.act = func(_ context.Context, in actIn) (*mcp.CallToolResult, error) {
		calls = append(calls, in)
		n, ok := tb.Lookup(in.Ref)
		if !ok && in.Ref != "" {
			t.Errorf("act got ref %q, which the table does not know", in.Ref)
		}
		if in.Op == "click" && n.Name == "Save" {
			src.add(perceive.Node{Key: "atspi:1:/saved", Role: "text", Name: "Saved", X: 1, Y: 1})
		}
		return plain("ok"), nil
	}
	return env, src, &calls
}

func button(key, name string) perceive.Node {
	return perceive.Node{Key: "atspi:1:/" + key, Role: "button", Name: name, X: 5, Y: 5}
}

func runScript(t *testing.T, env stepEnv, script string, wait time.Duration) string {
	t.Helper()
	steps, err := parseSteps(script)
	if err != nil {
		t.Fatal(err)
	}
	return env.run(context.Background(), steps, wait)
}

func TestStepsPass(t *testing.T) {
	env, _, calls := newStepEnv(t, button("save", "Save"), button("cancel", "Cancel"),
		perceive.Node{Key: "atspi:1:/name", Role: "textbox", Name: "Name", X: 9, Y: 9})
	script := "# save it\n\nclick role=button name=\"Save\"\nexpect role=text name=\"Saved\" visible\n" +
		"type role=textbox name=\"Name\" \"hello \\\"world\\\"\"\nkey ctrl+s Return\nscroll role=button name~\"cance\" down\nhover name=\"Cancel\"\n"
	if why := runScript(t, env, script, time.Second); why != "" {
		t.Fatalf("failed: %s", why)
	}
	var ops []string
	for _, c := range *calls {
		ops = append(ops, c.Op)
		if (c.Ref == "") != (c.Op == "key") || c.Screen != "s" || c.Verify == nil || *c.Verify {
			t.Errorf("bad call %+v", c)
		}
	}
	if got := strings.Join(ops, " "); got != "click type key scroll hover" {
		t.Errorf("ops = %q", got)
	}
	if c := (*calls)[1]; c.Text != `hello "world"` {
		t.Errorf("type text = %q", c.Text)
	}
	if c := (*calls)[2]; strings.Join(c.Keys, ",") != "ctrl+s,Return" {
		t.Errorf("keys = %v", c.Keys)
	}
	if c := (*calls)[3]; c.Direction != "down" {
		t.Errorf("direction = %q", c.Direction)
	}
}

// A terminal has no elements: text and keys go to the focus.
func TestStepsTypeAtFocus(t *testing.T) {
	env, _, calls := newStepEnv(t)
	if why := runScript(t, env, "type \"ls 'a b' | wc \\\"x\\\"\"\nkey Return", time.Second); why != "" {
		t.Fatal(why)
	}
	if c := *calls; len(c) != 2 || c[0].Op != "type" || c[0].Ref != "" || c[0].Text != `ls 'a b' | wc "x"` || c[1].Op != "key" {
		t.Errorf("calls = %+v", c)
	}
	env.in.Screen = "desktop"
	if why := runScript(t, env, `type "ls"`, time.Second); !strings.Contains(why, "needs a locator on the desktop") {
		t.Errorf("desktop: %q", why)
	}
	if len(*calls) != 2 {
		t.Errorf("the desktop got text without a target")
	}
}

func TestStepsMissingLocator(t *testing.T) {
	env, _, calls := newStepEnv(t, button("save", "Save"))
	why := runScript(t, env, "click role=button name=\"Save\"\nclick role=button name=\"Sav\"\nclick role=button name=\"Save\"", time.Second)
	if !strings.HasPrefix(why, `FAILED line 2: click role=button name="Sav": not_found: no element matches`) || !strings.Contains(why, `nearest: button "Save"`) {
		t.Errorf("why = %q", why)
	}
	if len(*calls) != 1 {
		t.Errorf("%d actions ran, want 1: the run stops at the first failure", len(*calls))
	}
}

func TestStepsAmbiguousLocator(t *testing.T) {
	env, _, calls := newStepEnv(t, button("a", "Save"), button("b", "Save"))
	why := runScript(t, env, `click role=button name="Save"`, time.Second)
	if !strings.HasPrefix(why, "FAILED line 1: ") || !strings.Contains(why, "duplicate: 2 elements match") {
		t.Errorf("why = %q", why)
	}
	if len(*calls) != 0 {
		t.Errorf("act ran on an ambiguous locator")
	}
}

func TestStepsExpectRetries(t *testing.T) {
	env, src, _ := newStepEnv(t, button("save", "Save"))
	src.onRead = func(reads int, add func(perceive.Node)) {
		if reads == 4 {
			add(perceive.Node{Key: "atspi:1:/late", Role: "text", Name: "Late", X: 1, Y: 1})
		}
	}
	if why := runScript(t, env, `expect role=text name="Late" visible`, time.Second); why != "" {
		t.Errorf("a late element failed the expect: %s", why)
	}
	why := runScript(t, env, "expect role=text name=\"Never\" visible", 40*time.Millisecond)
	if !strings.HasPrefix(why, `FAILED line 1: expect role=text name="Never" visible: not met after 40 ms`) || !strings.Contains(why, "expect: FAILED") {
		t.Errorf("why = %q", why)
	}
}

func TestParseStepsErrors(t *testing.T) {
	for script, want := range map[string]string{
		"click role=button\nclick":               "FAILED line 2: click: no locator",
		"# c\nclick name=\"A\"\nflip name=\"A\"": `FAILED line 3: flip name="A": unknown step "flip"`,
		`type role=textbox name="A" hello`:       `FAILED line 1: `,
		`scroll role=list sideways`:              "FAILED line 1: scroll role=list sideways: scroll needs",
		"key":                                    "FAILED line 1: key: key needs keys",
		"expect role=button flying":              "FAILED line 1: expect role=button flying: ",
		"expect role=button":                     "FAILED line 1: expect role=button: ",
		"# only a comment\n\n":                   "FAILED line 0: steps has no step",
		`click role=button name="Save" visible`:  "FAILED line 1: ",
	} {
		_, err := parseSteps(script)
		if err == nil || !strings.HasPrefix(err.Error(), want) {
			t.Errorf("%q: err = %v, want prefix %q", script, err, want)
		}
	}
}

// A bad script is refused before any screen is touched, and the reply has the
// FAILED prefix that callers look for.
func TestStepsToolParseError(t *testing.T) {
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	res, err := connect(t).CallTool(context.Background(), &mcp.CallToolParams{Name: "steps", Arguments: map[string]any{"screen": "nope", "steps": "click role=button name=\"A\"\nflip x"}})
	if err != nil || !res.IsError || !strings.HasPrefix(text(res), "FAILED line 2: flip x") {
		t.Errorf("err=%v res=%+v", err, res)
	}
}

// An OCR pin, often left by a snapshot taken before the app joined AT-SPI,
// has no roles, so steps chooses the source again. Other pins hold.
func TestStepsSourceDropsOCRPin(t *testing.T) {
	for pin, want := range map[string]string{"ocr": "auto", "auto": "auto", "atspi": "atspi", "cdp": "cdp", "uia": "uia"} {
		if got := stepsSource(pin); got != want {
			t.Errorf("stepsSource(%q) = %q, want %q", pin, got, want)
		}
	}
}

func TestStepsToolHTMLReport(t *testing.T) {
	t.Setenv("XDG_STATE_HOME", t.TempDir())
	t.Setenv("XDG_RUNTIME_DIR", t.TempDir())
	path := filepath.Join(t.TempDir(), "review.html")
	cs := connect(t)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "steps",
		Arguments: map[string]any{
			"screen": "nope", "steps": "click role=button\nflip raw-command-secret", "report_path": path,
		},
	})
	if err != nil || !res.IsError || !strings.HasPrefix(text(res), "FAILED line 2: flip raw-command-secret") {
		t.Fatalf("err=%v res=%+v", err, res)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if got := string(data); !strings.Contains(got, "Line 2") || !strings.Contains(got, "Invalid step") || strings.Contains(got, "raw-command-secret") {
		t.Fatal(got)
	}

	// A report write error must preserve the original failed result.
	res, err = cs.CallTool(context.Background(), &mcp.CallToolParams{
		Name: "steps",
		Arguments: map[string]any{
			"screen": "nope", "steps": "flip x", "report_path": path,
		},
	})
	if err != nil || !res.IsError || !strings.HasPrefix(text(res), "FAILED line 1: flip x") || !strings.Contains(text(res), "HTML review") {
		t.Fatalf("err=%v res=%+v", err, res)
	}
}

func TestParseStepOpen(t *testing.T) {
	st, err := parseStep(`open name="beta"`)
	if err != nil || st.verb != "open" {
		t.Fatalf("step %+v, err %v", st, err)
	}
}

func TestStepsWaitForLocator(t *testing.T) {
	env, src, calls := newStepEnv(t, button("open", "Open"))
	src.onRead = func(reads int, add func(perceive.Node)) {
		if reads == 4 {
			add(button("next", "Next"))
		}
	}
	if why := runScript(t, env, "click name=\"Open\"\nclick name=\"Next\"", time.Second); why != "" {
		t.Fatalf("failed: %s", why)
	}
	if len(*calls) != 2 {
		t.Fatalf("%d actions ran, want 2", len(*calls))
	}
}

func TestStepsFill(t *testing.T) {
	env, _, calls := newStepEnv(t, perceive.Node{Key: "atspi:1:/name", Role: "textbox", Name: "Name", X: 9, Y: 9})
	if why := runScript(t, env, "fill role=textbox name=\"Name\" \"Ada\"\nfill name=\"Name\" \"\"", time.Second); why != "" {
		t.Fatal(why)
	}
	if c := *calls; len(c) != 2 || c[0].Op != "fill" || c[0].Text != "Ada" || c[0].Ref == "" || c[1].Text != "" {
		t.Errorf("calls = %+v", c)
	}
}

func TestStepsTry(t *testing.T) {
	env, _, calls := newStepEnv(t, button("save", "Save"))
	var skipped []int
	env.skipped = &skipped
	start := time.Now()
	if why := runScript(t, env, "try click name=\"Accept cookies\"\ntry click name=\"Save\"\nexpect name=\"Saved\" visible", 10*time.Second); why != "" {
		t.Fatal(why)
	}
	if len(*calls) != 1 || len(skipped) != 1 || skipped[0] != 1 {
		t.Errorf("%d calls, skipped %v", len(*calls), skipped)
	}
	if took := time.Since(start); took > 3*time.Second {
		t.Errorf("an absent optional element cost %s", took)
	}
	if got := okLine(3, 40*time.Millisecond, []int{1, 7}); got != "ok (3 steps, 40 ms); skipped, element absent: line 1, 7" {
		t.Errorf("ok line %q", got)
	}
}

// try forgives an absent element only: an ambiguous one is still a mistake.
func TestStepsTryAmbiguousFails(t *testing.T) {
	env, _, calls := newStepEnv(t, button("a", "Save"), button("b", "Save"))
	why := runScript(t, env, `try click name="Save"`, time.Second)
	if !strings.Contains(why, "duplicate: 2 elements match") || !strings.Contains(why, "nth=2") || len(*calls) != 0 {
		t.Errorf("why = %q", why)
	}
	if why = runScript(t, env, `click name="Save" nth=2`, time.Second); why != "" || len(*calls) != 1 {
		t.Errorf("nth=2: %q", why)
	}
}

func TestStepsFailureSaysWhatRan(t *testing.T) {
	env, _, _ := newStepEnv(t, button("save", "Save"))
	if why := runScript(t, env, "click name=\"Save\"\nclick name=\"Nope\"\nkey Return", 20*time.Millisecond); !strings.HasSuffix(why, "\npassed 1 of 3 steps") {
		t.Errorf("why = %q", why)
	}
}

func TestParseTryAndFillErrors(t *testing.T) {
	for _, s := range []string{"try", "try key Return", `try type "x"`, `try expect name="A" visible`, `try try click name="A"`, `fill "x"`, `fill name="A"`} {
		if _, err := parseSteps(s); err == nil || !strings.HasPrefix(err.Error(), "FAILED line 1: ") {
			t.Errorf("%s: %v", s, err)
		}
	}
}
