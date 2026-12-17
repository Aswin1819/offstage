package agent

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Memory keeps the conversation of earlier tasks in a file, so that a
// later task can build on them. The model prunes it itself with the forget
// tool. The human can edit or delete the file between tasks.
type Memory struct {
	Path  string `json:"-"`
	Next  int    `json:"next"`
	Tasks []Task `json:"tasks"`
}

// Task is one task, or a note that replaced forgotten tasks.
type Task struct {
	ID       int       `json:"id"`
	At       time.Time `json:"at,omitzero"` // when the task began
	Messages []block   `json:"messages"`
}

// The memory keeps the tasks of the last memoryAge, at most memoryMax of
// them: it goes into every model call. The journal keeps the older ones
// for recall.
const (
	memoryAge = time.Hour
	memoryMax = 6
)

// DefaultMemoryPath is $XDG_STATE_HOME/offstage/agent-context.json.
func DefaultMemoryPath() string {
	dir := os.Getenv("XDG_STATE_HOME")
	if dir == "" {
		home, _ := os.UserHomeDir()
		dir = filepath.Join(home, ".local", "state")
	}
	return filepath.Join(dir, "offstage", "agent-context.json")
}

// LoadMemory reads the memory file. A missing file is an empty memory.
func LoadMemory(path string) (*Memory, error) {
	m := &Memory{Path: path, Next: 1}
	data, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) {
		return m, nil
	}
	if err != nil {
		return nil, err
	}
	if err := json.Unmarshal(data, m); err != nil {
		return nil, fmt.Errorf("%s: %v", path, err)
	}
	for _, t := range m.Tasks {
		for _, msg := range t.Messages {
			// JSON gives []any; the request code wants []block
			if list, ok := msg["content"].([]any); ok {
				content := make([]block, 0, len(list))
				for _, c := range list {
					if b, ok := c.(map[string]any); ok {
						content = append(content, b)
					}
				}
				msg["content"] = content
			}
		}
		m.Next = max(m.Next, t.ID+1)
	}
	return m, nil
}

// Save writes the memory file. Only its owner can read it.
func (m *Memory) Save() error {
	if m == nil {
		return nil
	}
	raw, err := json.Marshal(m)
	if err != nil {
		return err
	}
	var v any
	if err := json.Unmarshal(raw, &v); err != nil {
		return err
	}
	data, err := json.MarshalIndent(noImages(v), "", " ")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(m.Path), 0o700); err != nil {
		return err
	}
	tmp := m.Path + ".tmp"
	if err := os.WriteFile(tmp, data, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, m.Path)
}

// history returns the messages of all kept tasks, oldest first. Tasks
// other than current come compact.
func (m *Memory) history(current int) []block {
	if m == nil {
		return nil
	}
	var out []block
	for _, t := range m.Tasks {
		if t.ID == current {
			out = append(out, t.Messages...)
		} else {
			out = append(out, compact(t.Messages)...)
		}
	}
	return out
}

// summary tells the model what its memory holds.
func (m *Memory) summary(current int) string {
	var ids []string
	size := 0
	for _, t := range m.Tasks {
		if t.ID != current {
			ids = append(ids, fmt.Sprint(t.ID))
		}
		raw, _ := json.Marshal(t.Messages)
		size += len(raw)
	}
	if len(ids) == 0 {
		return "Memory: empty."
	}
	return fmt.Sprintf("Memory: earlier tasks %s, about %d tokens.", strings.Join(ids, ", "), size/4)
}

// begin adds a task to the memory and returns its ID.
func (m *Memory) begin(msgs []block) int {
	id := m.Next
	m.Next++
	now := time.Now()
	m.Tasks = slices.DeleteFunc(m.Tasks, func(t Task) bool { return now.Sub(t.At) > memoryAge })
	m.Tasks = append(m.Tasks[max(0, len(m.Tasks)-memoryMax+1):], Task{ID: id, At: now, Messages: msgs})
	return id
}

// set replaces the messages of task id.
func (m *Memory) set(id int, msgs []block) {
	for i := range m.Tasks {
		if m.Tasks[i].ID == id {
			m.Tasks[i].Messages = msgs
		}
	}
}

// forget drops the tasks ids, except current. A non-empty note takes the
// place of the first dropped task. It returns what it did.
func (m *Memory) forget(ids []int, note string, current int) string {
	var kept []Task
	var dropped []string
	at := -1
	for _, t := range m.Tasks {
		if t.ID != current && slices.Contains(ids, t.ID) {
			dropped = append(dropped, fmt.Sprint(t.ID))
			if at < 0 {
				at = len(kept)
			}
			continue
		}
		kept = append(kept, t)
	}
	if len(dropped) == 0 {
		return "Nothing forgotten: no such earlier task."
	}
	if note = strings.TrimSpace(note); note != "" {
		n := Task{ID: m.Next, At: time.Now(), Messages: []block{
			{"role": "user", "content": []block{{"type": "text", "text": fmt.Sprintf("[task %d] Note on forgotten tasks %s: %s", m.Next, strings.Join(dropped, ", "), note)}}},
			{"role": "assistant", "content": []block{{"type": "text", "text": "Noted."}}},
		}}
		m.Next++
		kept = slices.Insert(kept, at, n)
	}
	m.Tasks = kept
	return fmt.Sprintf("Forgot tasks %s. %s", strings.Join(dropped, ", "), m.summary(current))
}

// closeTask makes the messages of an unfinished task end with an assistant
// text, so that the next task can follow them.
func closeTask(msgs []block, why string) []block {
	last := msgs[len(msgs)-1]
	if last["role"] == "assistant" {
		var results []block
		for _, b := range last["content"].([]block) {
			if b["type"] == "tool_use" {
				results = append(results, block{"type": "tool_result", "tool_use_id": b["id"], "content": "not run: " + why, "is_error": true})
			}
		}
		if len(results) == 0 {
			return msgs
		}
		msgs = append(msgs, block{"role": "user", "content": results})
	}
	return append(msgs, block{"role": "assistant", "content": []block{{"type": "text", "text": "(The task ended: " + why + ")"}}})
}

// forgetTool is the tool definition that the model gets with a memory.
var forgetTool = block{
	"name": "forget",
	"description": "Drop earlier tasks from your memory when they no longer help with what the human asks now, for example old screen views or a finished topic. " +
		"A note takes their place: keep in it the facts that you still need. Forget all earlier tasks when the human asks for a fresh start.",
	"input_schema": block{
		"type": "object",
		"properties": block{
			"tasks": block{"type": "array", "items": block{"type": "integer"}, "description": "IDs of earlier tasks"},
			"note":  block{"type": "string", "description": "short facts to keep, or empty"},
		},
		"required": []string{"tasks"},
	},
}

const memoryPrompt = `
You keep a memory of earlier tasks with the human; each starts with [task N]. Use it to understand follow-ups such as "reply to him too". The memory costs tokens on every call, so call forget for earlier tasks that do not help with the current one. It keeps only the tasks of the last hour; call recall for older ones.`

// noImages replaces each image block by a short text, so that no screenshot
// reaches the disk: the file keeps only text.
func noImages(v any) any {
	switch v := v.(type) {
	case map[string]any:
		if v["type"] == "image" {
			return map[string]any{"type": "text", "text": "[screenshot, not kept]"}
		}
		for k, x := range v {
			v[k] = noImages(x)
		}
	case []any:
		for i, x := range v {
			v[i] = noImages(x)
		}
	}
	return v
}

// compact shrinks a finished task for the memory: it keeps what the human
// asked, the tool calls and the answers, and drops the screen views and
// long tool results. Later tasks need the gist, not old screens, and the
// memory goes into every model call.
func compact(msgs []block) []block {
	raw, _ := json.Marshal(msgs)
	var out []block
	if json.Unmarshal(raw, &out) != nil {
		return msgs
	}
	noScreen := func(s string) string {
		if head, _, cut := strings.Cut(s, "Screen now:\n"); cut {
			s = strings.TrimRight(head, "\n") + "\n[screen view dropped]"
		}
		if before, rest, cut := strings.Cut(s, "Open windows:\n"); cut { // the window list of then
			for rest != "" && !strings.HasPrefix(rest, "Window:") && !strings.HasPrefix(rest, "Task:") {
				_, rest, _ = strings.Cut(rest, "\n")
			}
			s = before + rest
		}
		return s
	}
	short := func(s string) string {
		s = noScreen(s)
		if len(s) > 400 {
			s = s[:400] + " [rest dropped]"
		}
		return s
	}
	for _, m := range out {
		parts, _ := m["content"].([]any)
		for _, p := range parts {
			b, _ := p.(map[string]any)
			switch {
			case b["type"] == "text" && m["role"] == "user":
				b["text"] = noScreen(fmt.Sprint(b["text"]))
			case b["type"] == "tool_result":
				text := ""
				switch c := b["content"].(type) {
				case string:
					text = c
				case []any:
					for _, x := range c {
						if xb, _ := x.(map[string]any); xb["type"] == "text" {
							text += fmt.Sprint(xb["text"]) + "\n"
						}
					}
				}
				b["content"] = short(strings.TrimSpace(text))
			}
		}
		content := make([]block, 0, len(parts)) // the request code wants []block
		for _, p := range parts {
			if b, ok := p.(map[string]any); ok {
				content = append(content, b)
			}
		}
		m["content"] = content
	}
	return out
}
