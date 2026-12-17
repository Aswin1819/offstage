package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type toolIn struct {
	Screen string `json:"screen"`
	Source string `json:"source,omitempty"`
	Steps  string `json:"steps,omitempty"`
	Ack    string `json:"ack,omitempty"`
	Window string `json:"window,omitempty"`
}

// fakeTools serves the agent's tools. steps is blocked by the guard until it
// gets an ack when guarded is set.
func fakeTools(t *testing.T, guarded bool, calls *[]toolIn) Session {
	t.Helper()
	srv := mcp.NewServer(&mcp.Implementation{Name: "fake"}, nil)
	for _, name := range Tools {
		mcp.AddTool(srv, &mcp.Tool{Name: name, Description: name}, func(_ context.Context, _ *mcp.CallToolRequest, in toolIn) (*mcp.CallToolResult, any, error) {
			*calls = append(*calls, in)
			text := "ok"
			switch {
			case name == "snapshot":
				text = `[o1] text "beta" (10,10)`
			case name == "steps" && guarded && in.Ack == "":
				return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: "ack_required: Delete"}}}, nil, nil
			}
			return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: text}}}, nil, nil
		})
	}
	ct, st := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(context.Background(), st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c"}, nil).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { cs.Close() })
	return cs
}

// fakeModel answers a steps call first, then a text answer. It keeps the
// request bodies.
func fakeModel(t *testing.T, bodies *[]map[string]any) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		var body map[string]any
		_ = json.Unmarshal(raw, &body)
		*bodies = append(*bodies, body)
		out := `{"content":[{"type":"tool_use","id":"t1","name":"steps","input":{"steps":"open name=\"beta\""}}],"usage":{"input_tokens":10,"output_tokens":5}}`
		if len(*bodies) > 1 {
			out = `{"content":[{"type":"text","text":"Opened beta."}],"usage":{"input_tokens":3,"cache_read_input_tokens":20,"output_tokens":4}}`
		}
		_, _ = w.Write([]byte(out))
	}))
	t.Cleanup(s.Close)
	return s
}

func TestRunStepsThenAnswer(t *testing.T) {
	var calls []toolIn
	var bodies []map[string]any
	api := fakeModel(t, &bodies)
	answer, st, err := Run(context.Background(), fakeTools(t, false, &calls), "open beta",
		Options{Screen: "hc-x", Model: "sonnet", MaxTurns: 5, BaseURL: api.URL, Key: "k", Log: io.Discard})
	if err != nil || answer != "Opened beta." {
		t.Fatalf("answer %q, err %v", answer, err)
	}
	if st.Turns != 2 || st.InputTokens != 33 || st.OutputTokens != 9 {
		t.Fatalf("stats %+v", st)
	}
	// snapshot, steps, snapshot after steps (the tree reads around an action are not counted)
	calls = acts(calls)
	if len(calls) != 3 || calls[1].Screen != "hc-x" || calls[1].Source != "mixed" || calls[1].Steps != `open name="beta"` {
		t.Fatalf("calls %+v", calls)
	}
	if bodies[0]["model"] != "claude-sonnet-5-5" {
		t.Fatalf("model %v", bodies[0]["model"])
	}
	for _, tool := range bodies[0]["tools"].([]any) {
		props := tool.(map[string]any)["input_schema"].(map[string]any)["properties"].(map[string]any)
		if _, ok := props["screen"]; ok {
			t.Fatalf("tool %v shows screen", tool)
		}
	}
	second, _ := json.Marshal(bodies[1]["messages"])
	if !strings.Contains(string(second), `Screen now:\n[o1] text \"beta\"`) {
		t.Fatalf("steps result has no text view: %s", second)
	}
}

func TestRunGuardAsks(t *testing.T) {
	for _, allow := range []bool{false, true} {
		var calls []toolIn
		var bodies []map[string]any
		api := fakeModel(t, &bodies)
		asked := 0
		_, _, err := Run(context.Background(), fakeTools(t, true, &calls), "delete it",
			Options{Screen: "hc-x", Model: "haiku", MaxTurns: 5, BaseURL: api.URL, Key: "k", Log: io.Discard,
				Ask: func(string) bool { asked++; return allow }})
		if err != nil || asked != 1 {
			t.Fatalf("allow=%v: asked %d, err %v", allow, asked, err)
		}
		calls = acts(calls)
		acked := calls[len(calls)-1].Ack != "" || (len(calls) > 2 && calls[2].Ack != "")
		if acked != allow {
			t.Fatalf("allow=%v: calls %+v", allow, calls)
		}
	}
}

func TestRunShowsDesktopNotesAndWindows(t *testing.T) {
	var calls []toolIn
	var bodies []map[string]any
	api := fakeModel(t, &bodies)
	_, _, err := Run(context.Background(), fakeTools(t, false, &calls), "move code to workspace 2",
		Options{Screen: "hc-x", Model: "sonnet", MaxTurns: 5, BaseURL: api.URL, Key: "k", Log: io.Discard,
			Notes: "Alt+Shift+N moves the window to workspace N.", Windows: "- code: main.go (workspace 1)\n"})
	if err != nil {
		t.Fatal(err)
	}
	sys, _ := json.Marshal(bodies[0]["system"])
	msgs, _ := json.Marshal(bodies[0]["messages"])
	if !strings.Contains(string(sys), "Alt+Shift+N moves") || !strings.Contains(string(msgs), `Open windows:\n- code: main.go (workspace 1)`) {
		t.Fatalf("system %s\nmessages %s", sys, msgs)
	}
}

// TestRunTakesMoreSpeech: sentences the human says during a task join it,
// before the next model call and after an answer.
func TestRunTakesMoreSpeech(t *testing.T) {
	var calls []toolIn
	var bodies []string
	step := `{"content":[{"type":"tool_use","id":"t1","name":"steps","input":{"steps":"open name=\"beta\""}}],"usage":{}}`
	done := `{"content":[{"type":"text","text":"Done."}],"usage":{}}`
	api := scriptedModel(t, &bodies, step, done, done)
	said := [][]string{nil, {"and then open reports"}, {"thanks"}}
	more := func() []string {
		if len(said) == 0 {
			return nil
		}
		s := said[0]
		said = said[1:]
		return s
	}
	answer, _, err := Run(context.Background(), fakeTools(t, false, &calls), "open beta",
		Options{Screen: "hc-x", Model: "sonnet", MaxTurns: 5, BaseURL: api.URL, Key: "k", Log: io.Discard, More: more})
	if err != nil || answer != "Done." {
		t.Fatalf("answer %q, err %v", answer, err)
	}
	if len(bodies) != 3 {
		t.Fatalf("%d model calls, want 3", len(bodies))
	}
	if !strings.Contains(bodies[1], "and then open reports") || !strings.Contains(bodies[2], "thanks") {
		t.Fatalf("speech missing:\n%s\n%s", bodies[1], bodies[2])
	}
}

func TestPlainStep(t *testing.T) {
	for in, want := range map[string]string{
		`click role=button name="Click to start a search"`: "Clicking Click to start a search",
		`type role=combobox name~"Search" "Qilin Lab"`:     "Typing Qilin Lab",
		`key Return`:                    "",
		`key type google chrome`:        "Typing google chrome",
		`click ref=e174`:                "Clicking",
		`expect role=link name~"Qilin"`: "",
	} {
		if got := plain(in); got != want {
			t.Errorf("plain(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestRelocateStaleRefs(t *testing.T) {
	view := "[e173] heading \"Results\" (1,2)\n  [e174] link \"Qilin Lab\" (3,4)\n[e175] button \"\" (5,6)\n[o9] text \"Companies\" (7,8)"
	got := relocate("click ref=e174 | expect role=textbox\nclick ref=e175\nclick ref=o9", view)
	want := "click role=link name=\"Qilin Lab\" | expect role=textbox\nclick ref=e175\nclick name=\"Companies\""
	if got != want {
		t.Errorf("relocate = %q, want %q", got, want)
	}
	if !stale(`click ref=e174: unsupported_input: no AT-SPI window of pid 3 has the title "x"`) || stale("timeout: no element") {
		t.Error("stale misjudges")
	}
	if plain("window launch Google Chrome") != "Opening Google Chrome" {
		t.Error(plain("window launch Google Chrome"))
	}
}

func TestChangesNamesNewAndGone(t *testing.T) {
	a := "rev: 1\n[e1] link \"Feed\" (1,1)\n[e2] button \"Search\" (2,2)"
	b := "rev: 2\n[e1] button \"Search\" (2,3)\n[e5] link \"Qilin Lab\" (4,4)"
	if got := changes(a, b); got != `1 new (link "Qilin Lab"); 1 gone (link "Feed")` {
		t.Errorf("changes = %q", got)
	}
	if got := changes(a, a); got != "" {
		t.Errorf("no change = %q", got)
	}
}

// acts drops the tree reads that watch an action.
func acts(calls []toolIn) []toolIn {
	var out []toolIn
	for _, c := range calls {
		if c.Source != "atspi" || c.Steps != "" {
			out = append(out, c)
		}
	}
	return out
}

func TestRetryNote(t *testing.T) {
	r := []block{{"is_error": true}, {"is_error": false}, {"is_error": true}}
	if failures(r) != 2 {
		t.Fatal("failures")
	}
	if !strings.Contains(retryNote(1), "try 1 of 2") || !strings.Contains(retryNote(3), "Stop trying") {
		t.Fatal(retryNote(1), retryNote(3))
	}
}

// A window that the tree cannot tell from its app's other windows still
// reads with OCR.
func TestLookFallsBackToOCR(t *testing.T) {
	srv := mcp.NewServer(&mcp.Implementation{Name: "fake"}, nil)
	var sources []string
	mcp.AddTool(srv, &mcp.Tool{Name: "snapshot"}, func(_ context.Context, _ *mcp.CallToolRequest, in toolIn) (*mcp.CallToolResult, any, error) {
		sources = append(sources, in.Source)
		if in.Source != "ocr" {
			return &mcp.CallToolResult{IsError: true, Content: []mcp.Content{&mcp.TextContent{Text: `unsupported_input: no AT-SPI window of pid 1 has the title "Feed" (several windows of this app; use source ocr)`}}}, nil, nil
		}
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: `[o1] text "Feed" (10,10)`}}}, nil, nil
	})
	ct, st := mcp.NewInMemoryTransports()
	if _, err := srv.Connect(context.Background(), st, nil); err != nil {
		t.Fatal(err)
	}
	cs, err := mcp.NewClient(&mcp.Implementation{Name: "c"}, nil).Connect(context.Background(), ct, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer cs.Close()
	seen := ""
	view, err := look(context.Background(), cs, Options{Screen: "desktop", Window: "0x1", seen: &seen})
	if err != nil || !strings.Contains(view, "Feed") || seen != view {
		t.Fatalf("view %q seen %q err %v sources %v", view, seen, err, sources)
	}
	res, bad := call(context.Background(), cs, Options{Screen: "desktop", Window: "0x1", Log: io.Discard, seen: &seen}, "snapshot", nil)
	if bad || !strings.Contains(fmt.Sprint(res), "Feed") {
		t.Fatalf("call snapshot: %v %v", res, bad)
	}
}

func TestReadText(t *testing.T) {
	text := strings.Repeat("é", textPage+5)
	o := Options{Log: io.Discard, Text: func(string) (string, error) { return text, nil }}
	got, isErr := readText(o, map[string]any{})
	if isErr || !strings.HasPrefix(got[0]["text"].(string), fmt.Sprintf("Characters 0-%d of %d. To read on, call read_text with offset %d.", textPage, textPage+5, textPage)) {
		t.Fatalf("first page: %v", got[0]["text"].(string)[:80])
	}
	got, _ = readText(o, map[string]any{"offset": float64(textPage)})
	if want := fmt.Sprintf("Characters %d-%d of %d.\néééés", textPage, textPage+5, textPage+5); got[0]["text"] != want[:len(want)-1]+"é" {
		t.Fatalf("last page: %q", got[0]["text"])
	}
	for keys, want := range map[string]bool{
		"ctrl+a\nctrl+c":         true,
		"key Ctrl+A\nkey ctrl+c": true,
		"ctrl+alt+t\nctrl+c":     false,
		"ctrl+a\nctrl+v":         false,
	} {
		if selectCopy(strings.Split(keys, "\n")) != want {
			t.Errorf("selectCopy(%q) != %v", keys, want)
		}
	}
}
