// Package agent runs a Claude model on one screen through the offstage
// tools. The model reads the screen as text and asks for a screenshot only
// when the text is not enough.
package agent

import (
	"bytes"
	"context"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"maps"
	"net/http"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Tools is the subset of offstage tools that the model can call.
var Tools = []string{"snapshot", "steps", "click", "screenshot"}

// hidden are the tool arguments that the agent sets itself or never uses.
var hidden = []string{"screen", "window", "ack", "report_path", "before_checkpoint", "after_checkpoint"}

// models maps a short name to a model id and its thinking settings.
var models = map[string]struct {
	id    string
	extra map[string]any
}{
	"haiku":  {"claude-haiku-5-5", map[string]any{"thinking": map[string]any{"type": "disabled"}}},
	"sonnet": {"claude-sonnet-5-5", map[string]any{"thinking": map[string]any{"type": "between_tools"}}},
	"opus": {"claude-opus-5-5", map[string]any{"thinking": map[string]any{"type": "adaptive"},
		"output_config": map[string]any{"effort": "low"}}},
}

const system = `You operate Linux apps on one screen through tools. The task message and each steps result hold a TEXT view of the screen: one element per line, with a ref (e* from the accessibility tree, o* from OCR text), a role, a name and the centre coordinates. Plan from the text.
Prefer steps, and put as much of the task as you can in one steps call: each call is a slow round trip. Steps find elements by locator (name="Save", role=button name~"part"), so a step can target a view that you have not seen yet. A step waits up to 2 s for its element, so chain by name through views that the earlier steps open, for example open name="docs" then open name="2024". Refs (ref=o8) are only for the view you see now. Use open to open a file or folder.
Call screenshot only when the text is not enough: icons without labels, colours, shapes or layout. Then use click at screen pixels: divide the image pixels of a scaled screenshot by its scale.
Never click an element only to learn what it does.
Do what the human means, to the end, without asking: "search for my company page" means find the page and open it, not stop at the results. Pick the most likely reading from the task, the screen, your notes and earlier tasks. Ask only when a wrong guess would be costly.
Pages and apps take time to load. When the view looks unfinished, wait with an expect step for what you need before you act or answer. Never answer that something "was still loading".
Before you answer, make sure the screen shows the result. When a step failed, do not say that it worked: try another way.
Never change anything that the task does not ask for. When an action is refused, do not retry it.
When the task is done, reply with a short plain answer and no tool call. The human reads your text in a small bubble: write one or two short sentences in plain words, with no links, refs, code or locators.`

// Options configure one run.
type Options struct {
	Screen   string            // agent screen name, or "desktop"
	Window   string            // with desktop: the address of the one window to work on
	Model    string            // haiku, sonnet, opus or a model id
	MaxTurns int               // model calls
	BaseURL  string            // Messages API base URL
	Key      string            // sent as x-api-key
	Log      io.Writer         // progress lines
	Ask      func(string) bool // asks the human to allow a blocked action; nil denies
	Overlay  *Overlay          // shows the work on the human's screen; nil shows nothing
	Memory   *Memory           // earlier tasks; nil starts with none and keeps none
	Title    string            // names the window in the task message
	Notes    string            // the human's notes on their desktop, such as shortcuts; added to the system prompt
	Windows  string            // the open windows; shown with the task
	// Hotkey presses key combinations on the desktop so that the human's
	// shortcuts run. It returns the focused window and a summary of the
	// windows after the keys. nil leaves the model without the hotkey tool.
	Hotkey func(keys []string) (focus, summary string, err error)
	// More returns what the human said since the last call: they talk while
	// the agent works. nil means nobody talks.
	More func() []string
}

const morePrompt = `

The human talks while you work: each finished sentence reaches you as soon as they say it. Start on what is already clear. A later sentence ("the human, still talking, said") adds to or corrects the task; follow the latest wish. Do not ask about a sentence that is cut short: the rest is coming.`

// heard adds what the human said meanwhile to the last user message.
func heard(msgs []block, said []string) {
	last := msgs[len(msgs)-1]
	last["content"] = append(last["content"].([]block), block{"type": "text", "text": "The human, still talking, said: " + strings.Join(said, " ")})
}

// hotkeyTool is the tool definition that the model gets with Options.Hotkey.
var hotkeyTool = block{
	"name":        "hotkey",
	"description": "Press keys on the desktop as the human would, so that the desktop's own shortcuts run: switch workspace, open the app launcher, move or close a window. An entry \"type TEXT\" types TEXT where the keyboard focus is, such as an open launcher, which the screen view does not show. Example: [\"alt+d\", \"type google chrome\", \"Return\"]. Use steps for work inside the window. Afterwards you work on the window that has focus.",
	"input_schema": block{
		"type":       "object",
		"properties": block{"keys": block{"type": "array", "items": block{"type": "string"}, "description": "combinations or \"type TEXT\" entries, in order"}},
		"required":   []string{"keys"},
	},
}

// Stats sums a run.
type Stats struct {
	Turns, Screenshots, InputTokens, OutputTokens int
	Elapsed                                       time.Duration
}

// Session is the part of an MCP client session that Run uses.
type Session interface {
	ListTools(context.Context, *mcp.ListToolsParams) (*mcp.ListToolsResult, error)
	CallTool(context.Context, *mcp.CallToolParams) (*mcp.CallToolResult, error)
}

type block = map[string]any

// Run gives the task to the model and runs its tool calls until it answers
// without a tool call. It returns the answer.
func Run(ctx context.Context, cs Session, task string, o Options) (_ string, st Stats, err error) {
	start := time.Now()
	defer func() { st.Elapsed = time.Since(start) }()
	model, extra := o.Model, map[string]any(nil)
	if m, ok := models[o.Model]; ok {
		model, extra = m.id, m.extra
	}
	tools, err := toolDefs(ctx, cs)
	if err != nil {
		return "", st, err
	}
	view, err := look(ctx, cs, o)
	if err != nil {
		return "", st, err
	}
	head, sys := "Task: "+task, system
	if o.Title != "" {
		head = "Window: " + o.Title + "\n" + head
	}
	if o.Windows != "" {
		head = "Open windows:\n" + o.Windows + "\n" + head
	}
	if o.Notes != "" {
		sys += "\n\nThe human's notes on this desktop. Prefer these shortcuts to guesses:\n" + o.Notes
	}
	msgs := []block{{"role": "user", "content": []block{{"type": "text", "text": head + "\n\nScreen now:\n" + view}}}}
	if o.Hotkey != nil {
		tools = append([]block{hotkeyTool}, tools...)
	}
	mem, id := o.Memory, 0
	if mem != nil {
		tools = append([]block{forgetTool}, tools...)
		sys += memoryPrompt
		id = mem.begin(msgs)
		msgs[0]["content"].([]block)[0]["text"] = fmt.Sprintf("[task %d] %s\n%s", id, mem.summary(id), msgs[0]["content"].([]block)[0]["text"])
		defer func() {
			if err != nil {
				msgs = closeTask(msgs, err.Error())
			}
			mem.set(id, msgs)
			if err := mem.Save(); err != nil {
				fmt.Fprintln(o.Log, "memory:", err)
			}
		}()
	}
	if o.More != nil {
		sys += morePrompt
	}
	for st.Turns < o.MaxTurns {
		if o.More != nil {
			if said := o.More(); len(said) > 0 {
				heard(msgs, said)
			}
		}
		st.Turns++
		all := msgs
		if mem != nil {
			mem.set(id, msgs)
			all = mem.history()
		}
		resp, err := post(ctx, o, model, extra, sys, tools, all)
		if err != nil {
			return "", st, err
		}
		st.InputTokens += resp.Usage.InputTokens + resp.Usage.CacheRead + resp.Usage.CacheCreation
		st.OutputTokens += resp.Usage.OutputTokens
		msgs = append(msgs, block{"role": "assistant", "content": resp.Content})
		var answer []string
		var results []block
		for _, b := range resp.Content {
			switch b["type"] {
			case "text":
				answer = append(answer, fmt.Sprint(b["text"]))
				o.Overlay.Say(fmt.Sprint(b["text"]))
			case "tool_use":
				args, _ := b["input"].(map[string]any)
				if b["name"] == "screenshot" {
					st.Screenshots++
				}
				if b["name"] == "forget" && mem != nil {
					var ids []int
					for _, v := range asList(args["tasks"]) {
						if f, ok := v.(float64); ok {
							ids = append(ids, int(f))
						}
					}
					note, _ := args["note"].(string)
					logCall(o.Log, "forget", args)
					results = append(results, block{"type": "tool_result", "tool_use_id": b["id"], "content": mem.forget(ids, note, id)})
					continue
				}
				if b["name"] == "hotkey" && o.Hotkey != nil {
					content, isErr := hotkey(ctx, cs, &o, args)
					results = append(results, block{"type": "tool_result", "tool_use_id": b["id"], "content": content, "is_error": isErr})
					continue
				}
				content, isErr := call(ctx, cs, o, fmt.Sprint(b["name"]), args)
				results = append(results, block{"type": "tool_result", "tool_use_id": b["id"], "content": content, "is_error": isErr})
			}
		}
		if len(results) == 0 {
			if o.More != nil {
				if said := o.More(); len(said) > 0 { // the human went on talking
					msgs = append(msgs, block{"role": "user", "content": []block{}})
					heard(msgs, said)
					continue
				}
			}
			return strings.TrimSpace(strings.Join(answer, "\n")), st, nil // the bubble keeps the answer
		}
		msgs = append(msgs, block{"role": "user", "content": results})
	}
	return "", st, fmt.Errorf("no answer after %d model calls", o.MaxTurns)
}

// look returns the mixed text view of the screen.
func look(ctx context.Context, cs Session, o Options) (string, error) {
	args := map[string]any{"screen": o.Screen, "source": "mixed"}
	if o.Window != "" {
		args["window"] = o.Window
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "snapshot", Arguments: args})
	if err != nil {
		return "", err
	}
	text := resultText(res)
	if res.IsError {
		return "", fmt.Errorf("snapshot: %s", text)
	}
	return text, nil
}

// hotkey presses desktop keys, moves the work to the focused window and
// returns the windows and the new text view.
func hotkey(ctx context.Context, cs Session, o *Options, args map[string]any) ([]block, bool) {
	var keys []string
	for _, v := range asList(args["keys"]) {
		keys = append(keys, fmt.Sprint(v))
	}
	logCall(o.Log, "hotkey", args)
	fail := func(err error) ([]block, bool) { return []block{{"type": "text", "text": err.Error()}}, true }
	if err := o.Overlay.Acquire(ctx); err != nil {
		return fail(err)
	}
	var said []string
	for _, k := range keys {
		said = append(said, plain("key "+k))
	}
	o.Overlay.Say(strings.Join(said, " · "))
	focus, summary, err := o.Hotkey(keys)
	o.Overlay.Release()
	if err != nil {
		return fail(err)
	}
	if focus != "" {
		o.Window = focus
	}
	view, err := look(ctx, cs, *o)
	if err != nil {
		view = err.Error()
	}
	return []block{{"type": "text", "text": summary + "\nScreen now:\n" + view}}, false
}

// call runs one tool call of the model. A guard block asks the human; a
// steps call returns the new text view too.
func call(ctx context.Context, cs Session, o Options, name string, args map[string]any) ([]block, bool) {
	if args == nil {
		args = map[string]any{}
	}
	args["screen"] = o.Screen
	if o.Window != "" {
		args["window"] = o.Window
	}
	if (name == "steps" || name == "snapshot") && args["source"] == nil {
		args["source"] = "mixed"
	}
	logCall(o.Log, name, args)
	if name == "steps" || name == "click" {
		if err := o.Overlay.Acquire(ctx); err != nil {
			return []block{{"type": "text", "text": err.Error()}}, true
		}
		defer o.Overlay.Release()
	}
	switch name {
	case "click":
		x, _ := args["x"].(float64)
		y, _ := args["y"].(float64)
		o.Overlay.Click(x, y)
		if o.Overlay != nil {
			time.Sleep(Glide) // let the human see where the agent clicks
		}
	case "steps":
		var said []string
		for _, l := range strings.Split(fmt.Sprint(args["steps"]), "\n") {
			if w := plain(strings.TrimSpace(l)); w != "" {
				said = append(said, w)
			}
		}
		o.Overlay.Say(strings.Join(said, " · "))
	case "screenshot":
		o.Overlay.Say("Looking at the screen")
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	if err == nil && res.IsError && strings.Contains(resultText(res), "ack_required") {
		q := fmt.Sprintf("%s %v\n%s", name, args, resultText(res))
		if o.Ask == nil || !o.Ask(q) {
			fmt.Fprintln(o.Log, "  denied")
			return []block{{"type": "text", "text": "The human denied this action. Do not retry it."}}, true
		}
		args["ack"] = "allowed by the human at the terminal"
		res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	}
	if err != nil {
		return []block{{"type": "text", "text": err.Error()}}, true
	}
	var out []block
	for _, c := range res.Content {
		switch c := c.(type) {
		case *mcp.TextContent:
			out = append(out, block{"type": "text", "text": c.Text})
		case *mcp.ImageContent:
			out = append(out, block{"type": "image", "source": block{"type": "base64", "media_type": c.MIMEType, "data": base64.StdEncoding.EncodeToString(c.Data)}})
		}
	}
	if res.IsError {
		fmt.Fprintln(o.Log, "  "+firstLine(resultText(res)))
	}
	if name == "steps" {
		if view, err := look(ctx, cs, o); err == nil {
			out = append(out, block{"type": "text", "text": "Screen now:\n" + view})
		}
	}
	if len(out) == 0 {
		out = []block{{"type": "text", "text": "(no output)"}}
	}
	return out, res.IsError
}

// toolDefs returns the Messages API definitions of Tools, without the
// hidden arguments.
func toolDefs(ctx context.Context, cs Session) ([]block, error) {
	res, err := cs.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		return nil, err
	}
	var out []block
	for _, want := range Tools {
		for _, t := range res.Tools {
			if t.Name != want {
				continue
			}
			raw, err := json.Marshal(t.InputSchema)
			if err != nil {
				return nil, err
			}
			var schema block
			if err := json.Unmarshal(raw, &schema); err != nil {
				return nil, err
			}
			props, _ := schema["properties"].(map[string]any)
			for _, h := range hidden {
				delete(props, h)
			}
			if req, ok := schema["required"].([]any); ok {
				kept := req[:0]
				for _, r := range req {
					if r != "screen" {
						kept = append(kept, r)
					}
				}
				schema["required"] = kept
			}
			out = append(out, block{"name": t.Name, "description": t.Description, "input_schema": schema})
		}
	}
	if len(out) != len(Tools) {
		return nil, fmt.Errorf("the offstage server lacks some of the tools %v", Tools)
	}
	out[len(out)-1]["cache_control"] = block{"type": "ephemeral"}
	return out, nil
}

type response struct {
	Content []block `json:"content"`
	Usage   struct {
		InputTokens   int `json:"input_tokens"`
		OutputTokens  int `json:"output_tokens"`
		CacheRead     int `json:"cache_read_input_tokens"`
		CacheCreation int `json:"cache_creation_input_tokens"`
	} `json:"usage"`
}

// post sends one Messages API request. The newest user message carries the
// cache breakpoint, so each call reads the earlier turns from the cache.
func post(ctx context.Context, o Options, model string, extra map[string]any, sys string, tools, msgs []block) (*response, error) {
	for i, m := range msgs {
		if m["role"] != "user" {
			continue
		}
		content := m["content"].([]block)
		last := content[len(content)-1]
		if i == len(msgs)-1 {
			last["cache_control"] = block{"type": "ephemeral"}
		} else {
			delete(last, "cache_control")
		}
	}
	body := block{
		"model": model, "max_tokens": 4096, "tools": tools, "messages": msgs,
		"system": []block{{"type": "text", "text": sys, "cache_control": block{"type": "ephemeral"}}},
	}
	for k, v := range extra {
		body[k] = v
	}
	raw, err := json.Marshal(body)
	if err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimRight(o.BaseURL, "/")+"/v1/messages", bytes.NewReader(raw))
	if err != nil {
		return nil, err
	}
	req.Header.Set("content-type", "application/json")
	req.Header.Set("anthropic-version", "2023-06-01")
	req.Header.Set("x-api-key", o.Key)
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(res.Body)
	if err != nil {
		return nil, err
	}
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("messages API: %s: %s", res.Status, firstLine(string(data)))
	}
	var r response
	if err := json.Unmarshal(data, &r); err != nil {
		return nil, fmt.Errorf("messages API: %v", err)
	}
	return &r, nil
}

func resultText(res *mcp.CallToolResult) string {
	var parts []string
	for _, c := range res.Content {
		if t, ok := c.(*mcp.TextContent); ok {
			parts = append(parts, t.Text)
		}
	}
	return strings.Join(parts, "\n")
}

func logCall(w io.Writer, name string, args map[string]any) {
	var parts []string
	for _, k := range slices.Sorted(maps.Keys(args)) {
		if k != "screen" {
			parts = append(parts, fmt.Sprintf("%s=%v", k, args[k]))
		}
	}
	fmt.Fprintf(w, "> %s %s\n", name, strings.ReplaceAll(strings.Join(parts, " "), "\n", " | "))
}

func asList(v any) []any {
	l, _ := v.([]any)
	return l
}

func firstLine(s string) string {
	s, _, _ = strings.Cut(s, "\n")
	return s
}

var quoted = regexp.MustCompile(`"([^"]*)"`)

// plain says a step or a hotkey entry in words for the bubble, without
// locators: click role=button name="Save" is "Clicking Save". It returns ""
// for steps that only check the screen.
func plain(step string) string {
	verb, rest, _ := strings.Cut(step, " ")
	q := quoted.FindAllStringSubmatch(rest, -1)
	name := ""
	if len(q) > 0 {
		name = " " + q[0][1]
	}
	switch verb {
	case "click", "double_click":
		return "Clicking" + name
	case "open":
		return "Opening" + name
	case "hover":
		return "Pointing at" + name
	case "scroll":
		return "Scrolling"
	case "type":
		if len(q) > 0 {
			return "Typing " + q[len(q)-1][1]
		}
		return "Typing"
	case "key":
		if t, ok := strings.CutPrefix(rest, "type "); ok { // a hotkey entry
			return "Typing " + t
		}
		return "Pressing " + rest
	}
	return ""
}
