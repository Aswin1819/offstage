package agent

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// scriptedModel answers with outs in turn and keeps the request bodies.
func scriptedModel(t *testing.T, bodies *[]string, outs ...string) *httptest.Server {
	t.Helper()
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		*bodies = append(*bodies, string(raw))
		if len(*bodies) > len(outs) {
			http.Error(w, "no more answers", http.StatusInternalServerError)
			return
		}
		_, _ = w.Write([]byte(outs[len(*bodies)-1]))
	}))
	t.Cleanup(s.Close)
	return s
}

func TestMemoryCarriesAndForgets(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ctx.json")
	var calls []toolIn
	var first []map[string]any
	mem, err := LoadMemory(path)
	if err != nil {
		t.Fatal(err)
	}
	o := Options{Screen: "hc-x", Model: "opus", MaxTurns: 5, BaseURL: fakeModel(t, &first).URL, Key: "k", Log: io.Discard, Memory: mem}
	if _, _, err := Run(context.Background(), fakeTools(t, false, &calls), "open beta", o); err != nil {
		t.Fatal(err)
	}

	// a new process reads the file back
	if o.Memory, err = LoadMemory(path); err != nil {
		t.Fatal(err)
	}
	var bodies []string
	o.BaseURL = scriptedModel(t, &bodies,
		`{"content":[{"type":"tool_use","id":"f1","name":"forget","input":{"tasks":[1],"note":"beta is open"}}],"usage":{}}`,
		`{"content":[{"type":"text","text":"Done."}],"usage":{}}`).URL
	answer, _, err := Run(context.Background(), fakeTools(t, false, &calls), "now close it", o)
	if err != nil || answer != "Done." {
		t.Fatalf("answer %q, err %v", answer, err)
	}
	if !strings.Contains(bodies[0], "Opened beta.") || !strings.Contains(bodies[0], `[task 2] Memory: earlier tasks 1`) ||
		!strings.Contains(bodies[0], `"name":"forget"`) {
		t.Fatalf("first call lacks the earlier task or the forget tool: %s", bodies[0])
	}
	if strings.Contains(bodies[1], "Opened beta.") || !strings.Contains(bodies[1], "Note on forgotten tasks 1: beta is open") {
		t.Fatalf("second call still holds task 1 or lacks the note: %s", bodies[1])
	}
	saved, err := LoadMemory(path)
	if err != nil {
		t.Fatal(err)
	}
	var ids []int
	for _, task := range saved.Tasks {
		ids = append(ids, task.ID)
	}
	if len(ids) != 2 || ids[0] != 3 || ids[1] != 2 {
		t.Fatalf("saved tasks %v, want the note 3 then task 2", ids)
	}
}

func TestMemoryClosesFailedTask(t *testing.T) {
	path := filepath.Join(t.TempDir(), "ctx.json")
	mem, _ := LoadMemory(path)
	var calls []toolIn
	var bodies []string
	api := scriptedModel(t, &bodies,
		`{"content":[{"type":"tool_use","id":"s1","name":"steps","input":{"steps":"click name=\"x\""}}],"usage":{}}`)
	_, _, err := Run(context.Background(), fakeTools(t, false, &calls), "click x",
		Options{Screen: "hc-x", Model: "opus", MaxTurns: 5, BaseURL: api.URL, Key: "k", Log: io.Discard, Memory: mem})
	if err == nil {
		t.Fatal("want the API error")
	}
	saved, _ := LoadMemory(path)
	msgs := saved.Tasks[0].Messages
	raw, _ := json.Marshal(msgs[len(msgs)-1])
	if msgs[len(msgs)-1]["role"] != "assistant" || !strings.Contains(string(raw), "The task ended") {
		t.Fatalf("task does not end with an assistant note: %s", raw)
	}
}

func TestMemoryKeepsNoImages(t *testing.T) {
	path := filepath.Join(t.TempDir(), "context.json")
	m, err := LoadMemory(path)
	if err != nil {
		t.Fatal(err)
	}
	id := m.begin([]block{{"role": "user", "content": []block{{"type": "text", "text": "task"}}}})
	m.set(id, []block{{"role": "user", "content": []block{{"type": "tool_result", "content": []block{{"type": "image", "source": block{"data": "SECRETPIXELS"}}}}}}})
	if err := m.Save(); err != nil {
		t.Fatal(err)
	}
	raw, _ := os.ReadFile(path)
	if strings.Contains(string(raw), "SECRETPIXELS") || !strings.Contains(string(raw), "not kept") {
		t.Fatalf("image reached the disk:\n%s", raw)
	}
}

func TestCompactDropsOldScreens(t *testing.T) {
	msgs := []block{
		{"role": "user", "content": []block{{"type": "text", "text": "[task 1] Memory: empty.\nOpen windows:\n" + strings.Repeat("ws 1 firefox: some page\n", 40) + "Task: open mail\n\nScreen now:\n" + strings.Repeat("[e1] link x (1,1)\n", 500)}}},
		{"role": "assistant", "content": []block{{"type": "tool_use", "id": "t1", "name": "steps", "input": map[string]any{"steps": "click name=Inbox"}}}},
		{"role": "user", "content": []block{{"type": "tool_result", "tool_use_id": "t1", "content": []block{{"type": "text", "text": "ok: 1 step\nScreen now:\n" + strings.Repeat("[e2] row y (2,2)\n", 500)}}}}},
		{"role": "assistant", "content": []block{{"type": "text", "text": "Mail is open."}}},
	}
	got, _ := json.Marshal(compact(msgs))
	s := string(got)
	if len(s) > 1200 || !strings.Contains(s, "Task: open mail") || !strings.Contains(s, "click name=Inbox") || !strings.Contains(s, "ok: 1 step") || !strings.Contains(s, "Mail is open.") || !strings.Contains(s, `"tool_use_id":"t1"`) {
		t.Fatalf("%d bytes: %s", len(s), s)
	}
}

func TestMemoryPrune(t *testing.T) {
	m := &Memory{Next: 1}
	msg := []block{{"role": "user", "content": []block{{"type": "text", "text": "task"}}}}
	m.Tasks = []Task{{ID: 100, Messages: msg}, {ID: 101, At: time.Now().Add(-2 * time.Hour), Messages: msg}} // no time: from before the cap
	m.Next = 102
	for range 8 {
		m.begin(msg)
	}
	var ids []int
	for _, task := range m.Tasks {
		ids = append(ids, task.ID)
	}
	if want := []int{104, 105, 106, 107, 108, 109}; !slices.Equal(ids, want) {
		t.Fatalf("kept %v, want %v", ids, want)
	}
}
