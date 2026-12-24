package mcpserver

import (
	"fmt"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

func TestBareReportFailureIsToolError(t *testing.T) {
	for _, value := range []string{"FAILED not_found: no element matches text=Ready", `{"ok":false,"failure":{"kind":"not_found"}}`} {
		r := plain(value)
		normalizeBareResult("step", r)
		if !r.IsError {
			t.Fatal("native failure reported as success", value)
		}
	}
	for _, tc := range []struct{ name, text string }{{"snapshot", "FAILED is page text"}, {"network", "GET /submit 500"}, {"step", "ok (2 ms)"}, {"step", `{"ok":true}`}} {
		r := plain(tc.text)
		normalizeBareResult(tc.name, r)
		if r.IsError {
			t.Fatal("non-failure misclassified", tc)
		}
	}
}

func TestBareReceiptTextStaysVisible(t *testing.T) {
	receipt := "ok (12 ms)\nact diff:\n- button \"Save\"\n+ text \"Saved\"\nscript errors: none"
	r := plain(receipt)
	normalizeBareResult("act", r)
	if got := textResultText(r); got != receipt {
		t.Fatalf("text content changed: %q", got)
	}
	sc, ok := r.StructuredContent.(map[string]any)
	if !ok {
		t.Fatal("no structured content")
	}
	if sc["text"] != receipt || sc["ok"] != true || sc["result_source"] != "bare_report" {
		t.Fatalf("structured content lost the receipt or the timeline keys: %v", sc)
	}
}

// Bare's act already sends a status object as structured content. Clients
// that read only the structured content must still get the diff text.
func TestBareActDiffReachesStructuredContent(t *testing.T) {
	receipt := "clicked button \"Save\"\nact diff:\n- button \"Save\"\n+ text \"Saved\""
	r := plain(receipt)
	r.StructuredContent = map[string]any{"action_status": "completed", "verification": "passed"}
	normalizeBareResult("act", r)
	sc := r.StructuredContent.(map[string]any)
	if sc["text"] != receipt || sc["action_status"] != "completed" || sc["verification"] != "passed" {
		t.Fatalf("structured content lost the diff or the status: %v", sc)
	}
	r = plain(receipt)
	r.StructuredContent = map[string]any{"text": "kept"}
	normalizeBareResult("act", r)
	if r.StructuredContent.(map[string]any)["text"] != "kept" {
		t.Fatal("an existing text field was replaced")
	}
}

func TestBareActDropsJSONCopyBlock(t *testing.T) {
	receipt := "clicked button \"Save\""
	r := plain(receipt)
	r.Content = append(r.Content, &mcp.TextContent{Text: `{"action_status":"completed","verification":"passed"}`})
	r.StructuredContent = map[string]any{"action_status": "completed", "verification": "passed"}
	normalizeBareResult("act", r)
	if len(r.Content) != 1 || textResultText(r) != receipt {
		t.Fatalf("content: %v", r.Content)
	}
	sc := r.StructuredContent.(map[string]any)
	if sc["action_status"] != "completed" || sc["text"] != receipt {
		t.Fatalf("structured content: %v", sc)
	}
}

func TestBriefReply(t *testing.T) {
	reply := func(text string, sc map[string]any) *mcp.CallToolResult {
		r := plain(text)
		r.StructuredContent = sc
		normalizeBareResult("act", r)
		return r
	}
	full := reply("ok (3 ms)\n*[e5] status \"Saved\"\ndoc: d1 rev 2", map[string]any{
		"action_status": "completed", "page_status": "ready", "verification": "not_requested",
		"page_changes": map[string]any{"changed_refs": []any{"e5"}}})
	got := briefReply("act", full, true)
	if got.StructuredContent != nil || textResultText(got) != "ok (3 ms)\n*[e5] status \"Saved\"\ndoc: d1 rev 2" {
		t.Errorf("reply: %q, %v", textResultText(got), got.StructuredContent)
	}
	if full.StructuredContent == nil {
		t.Error("briefReply changed the result that the timeline keeps")
	}
	// A status that the text does not tell must stay.
	got = briefReply("act", reply("ok (3 ms)", map[string]any{"action_status": "unknown", "page_status": "loading", "verification": "passed"}), true)
	if want := "ok (3 ms)\naction: unknown, page: loading, verification: passed"; textResultText(got) != want {
		t.Errorf("reply = %q, want %q", textResultText(got), want)
	}
	failed := briefReply("act", reply("FAILED not_found: no element", map[string]any{"action_status": "unknown"}), true)
	if !failed.IsError {
		t.Error("a failure lost its error flag")
	}
	// Page text is not a report: other tools stay as they are.
	r := plain("*[e1] x")
	r.StructuredContent = map[string]any{"a": 1}
	if briefReply("snapshot", r, true) != r {
		t.Error("a snapshot was changed")
	}
}

func TestFoldDiff(t *testing.T) {
	lines := []string{"ok (3 ms)", "[e6] list"}
	for i := range 300 {
		lines = append(lines, fmt.Sprintf(` *[e%d] button "Edit %d"`, i+10, i))
	}
	lines = append(lines, "(301 of 308 lines changed)", "removed: e7, e8, e9, e10, e11, e12 … 281 more removed: the next diff lists them", "doc: d1 rev 2")
	got := strings.Split(foldDiff(strings.Join(lines, "\n")), "\n")
	want := append(append([]string{}, lines[:41]...), "… 261 more lines: browser_find, or browser_snapshot for the whole outline",
		"(301 of 308 lines changed)", "removed: 287 refs", "doc: d1 rev 2")
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("got:\n%s", strings.Join(got, "\n"))
	}
	short := "ok (3 ms)\n*[e3] button \"A\"\nremoved: e7, e8\ndoc: d1 rev 2"
	if foldDiff(short) != short {
		t.Errorf("a short diff changed: %q", foldDiff(short))
	}
}
