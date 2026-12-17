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
	"sort"
	"strconv"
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
Pages and apps take time to load. After a navigation or a launch, and when the view looks unfinished, call wait_loaded before you act or answer. When a result says "Settled", the screen is ready: do not call wait_loaded. Never answer that something "was still loading".
When a task needs more than one action, first write one short line that starts with "Plan:" and names the actions in order, then make your first tool call in the same reply. The human sees that line.
After each action, check the new screen against what the action should do. When it did not work, try a different way: another locator, a shortcut, the shell or a screenshot. After two different ways fail for the same action, stop and tell the human in one sentence what blocked you and what you need.
Before you answer, make sure the screen shows the result. When a step failed, do not say that it worked. For a result off the screen (a device, a file, a service, a sound, a TV), check it with a command or a status before you say it worked; when you cannot check it, say so.
Never change anything that the task does not ask for. When an action is refused, do not retry it.
When the task is done, reply with a short plain answer and no tool call. The human reads your text in a small bubble: write one or two short sentences in plain words, with no links, refs, code, locators, markdown or lists.`

// Options configure one run.
type Options struct {
	Screen  string // agent screen name, or "desktop"
	Window  string // with desktop: the address of the one window to work on
	Model   string // haiku, sonnet, opus or a model id
	Learned string // file of facts that the model keeps about the human; see rememberTool
	Journal string // folder of the journal of earlier tasks; see recallTool
	// Watch adds, lists or stops background watches; see watchTool. nil
	// leaves the model without the tool.
	Watch func(args map[string]any) (string, error)
	// T3Hosts names the machines with T3 Code, lower case, each with its
	// ssh target; "" is this machine. Empty leaves out the t3 tool.
	T3Hosts map[string]string
	// SystemFiles are notes and an inventory of this machine, and Howtos
	// the folder of how-tos that the model saves; see systemTool.
	SystemFiles []string
	Howtos      string
	// Inbox returns the alerts and watches for the inbox tool; see
	// inboxTool.
	Inbox    func() string
	MaxTurns int               // model calls
	BaseURL  string            // Messages API base URL
	Key      string            // sent as x-api-key
	Log      io.Writer         // progress lines
	Ask      func(string) bool // asks the human to allow a blocked action; nil denies
	// Auto allows sends, deletes and other asks without a card: the human
	// chose full auto. Nothing waits for a yes, and the confirm tool goes.
	Auto    bool
	Overlay *Overlay // shows the work on the human's screen; nil shows nothing
	Memory  *Memory  // earlier tasks; nil starts with none and keeps none
	Title   string   // names the window in the task message
	Notes   string   // the human's notes on their desktop, such as shortcuts; added to the system prompt
	Windows string   // the open windows; shown with the task
	// Hotkey presses key combinations on the desktop so that the human's
	// shortcuts run. It returns the focused window and a summary of the
	// windows after the keys. nil leaves the model without the hotkey tool.
	Hotkey func(keys []string) (focus, summary string, err error)
	// More returns what the human said since the last call: they talk while
	// the agent works. nil means nobody talks.
	More func() []string
	// Manage launches, focuses, moves and closes the human's windows
	// directly, without the launcher. It returns the window to work on, or
	// "", and a summary of the windows. nil leaves out the window tool.
	Manage func(action, target string, workspace int) (focus, summary string, err error)
	// Clipboard returns the clipboard; with text, it writes text first. nil
	// leaves out the clipboard tool.
	Clipboard func(text *string) (string, error)
	// Browser reports whether a window is a web browser. A browser page has a
	// full accessibility tree, so the agent reads it without OCR, which takes
	// seconds a read. nil reads every window with OCR too.
	Browser func(window string) bool
	// Text returns all the text of a window, also the parts out of view,
	// without keys, scrolling or the clipboard. nil leaves out read_text.
	Text func(window string) (string, error)
	// Tabs lists the open tabs of every browser window, and SwitchTab shows
	// tab n of a window and focuses it. A nil Tabs leaves out the tabs tool.
	// Origin returns the screen position of a window's top-left corner.
	// Screenshot regions of a window count from there; the model gives
	// them in screen pixels. nil takes regions as they come.
	Origin func(window string) [2]int
	// OnTask is true when the focused window is the task's window or
	// belongs to the same app, such as its dialog; else it names the
	// focused window. Nil does not pin the task to its window; see
	// holdFocus.
	OnTask    func(window string) (on bool, focused string)
	Tabs      func() (string, error)
	SwitchTab func(window string, n int) (changed bool, err error)
	// Shell gives the model the shell tool: commands on the human's
	// computer, with their own tools.
	Shell bool

	seen *string // the last text view, to find a stale ref again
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
	"description": "Press keys on the desktop as the human would, so that the desktop's own shortcuts run: switch workspace or open a menu. To launch, focus, move or close an app, use the window tool when you have it. An entry \"type TEXT\" types TEXT where the keyboard focus is, such as an open launcher, which the screen view does not show. Example: [\"alt+d\", \"type google chrome\", \"Return\"]. Use steps for work inside the window. Afterwards you work on the window that has focus.",
	"input_schema": block{
		"type":       "object",
		"properties": block{"keys": block{"type": "array", "items": block{"type": "string"}, "description": "combinations or \"type TEXT\" entries, in order"}},
		"required":   []string{"keys"},
	},
}

// windowTool is the tool definition that the model gets with Options.Manage.
var windowTool = block{
	"name":        "window",
	"description": "Control the human's apps and windows directly, without the app launcher. launch starts an app by its name or command (\"Google Chrome\", \"firefox\") and you then work on its window; focus gives a window focus and you work on it; move sends a window to a workspace without following it; close closes a window; workspace switches to a workspace. Name a window by its app class or a word of its title, as in the open windows list.",
	"input_schema": block{
		"type": "object",
		"properties": block{
			"action":    block{"type": "string", "enum": []string{"launch", "focus", "move", "close", "workspace"}},
			"target":    block{"type": "string", "description": "the app to launch, or the window"},
			"workspace": block{"type": "integer", "description": "with move and workspace"},
		},
		"required": []string{"action"},
	},
}

// clipboardTool is the tool definition that the model gets with
// Options.Clipboard.
var clipboardTool = block{
	"name":        "clipboard",
	"description": "Read the human's clipboard, or write text to it. To put long text into a field, write it here and press ctrl+v: that is faster and safer than typing.",
	"input_schema": block{
		"type":       "object",
		"properties": block{"text": block{"type": "string", "description": "text to write; leave out to read"}},
	},
}

// showTool is the tool definition that the model gets with an overlay.
var showTool = block{
	"name":        "show",
	"description": "Show the human a panel on the screen with a title, text and an optional picture: a list, a table, command output, a summary, a screenshot file. It stays until the human closes it or the next show. Use it when the answer is too long for the bubble or the human asks to see something.",
	"input_schema": block{
		"type": "object",
		"properties": block{
			"title": block{"type": "string"},
			"text":  block{"type": "string", "description": "plain text; lines starting with - become a list"},
			"image": block{"type": "string", "description": "path of a PNG or JPEG file, optional"},
		},
		"required": []string{"title"},
	},
}

// waitTool is the tool definition of wait_loaded.
var waitTool = block{
	"name":        "wait_loaded",
	"description": "Wait until the window stops changing, such as a page that loads, and return the screen. Use it after a navigation or a launch, before you read or click.",
	"input_schema": block{
		"type":       "object",
		"properties": block{"seconds": block{"type": "number", "description": "most time to wait, default 10"}},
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
	if o.Overlay != nil && hasCaptcha(view) { // a human check before the first action: wait for the human too
		var b strings.Builder
		for _, c := range captchaHandoff(ctx, cs, o, "snapshot", []block{{"type": "text", "text": view}}) {
			b.WriteString(fmt.Sprint(c["text"]) + "\n")
		}
		view = b.String()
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
	if o.Manage != nil {
		tools = append([]block{windowTool}, tools...)
	}
	if o.Clipboard != nil {
		tools = append([]block{clipboardTool}, tools...)
	}
	tools = append([]block{waitTool}, tools...)
	if o.Text != nil {
		tools = append([]block{readTextTool}, tools...)
		sys += textPrompt
	}
	if o.Tabs != nil {
		tools = append([]block{tabsTool}, tools...)
		sys += tabsPrompt
	}
	if o.Auto {
		o.Ask = o.autoYes
	} else if o.Overlay != nil || o.Ask != nil {
		tools = append([]block{confirmTool}, tools...)
		sys += confirmPrompt
	}
	if o.Overlay != nil {
		sys += guidePrompt
		tools = append([]block{annotateTool, showTool}, tools...)
		o.Overlay.Ink(nil) // the last task's marks
	}
	if o.Shell {
		tools = append([]block{shellTool, webTool, scheduleTool}, tools...)
		sys += shellPrompt + catalog()
	}
	if o.seen == nil {
		o.seen = new(string)
	}
	*o.seen = view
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
			mem.set(id, compact(msgs))
			if err := mem.Save(); err != nil {
				fmt.Fprintln(o.Log, "memory:", err)
			}
		}()
	}
	if o.More != nil {
		sys += morePrompt
	}
	if o.Learned != "" {
		tools = append([]block{rememberTool}, tools...)
		sys += fmt.Sprintf(learnedPrompt, o.Learned, readLearned(o.Learned))
	}
	if o.Watch != nil {
		tools = append([]block{watchTool}, tools...)
		sys += watchPrompt
	}
	if len(o.SystemFiles) > 0 || o.Howtos != "" {
		tools = append([]block{systemTool}, tools...)
		sys += fmt.Sprintf(systemPrompt, o.systemIndex())
	}
	if len(o.T3Hosts) > 0 || o.Inbox != nil {
		tools = append([]block{inboxTool}, tools...)
		sys += inboxPrompt
	}
	if len(o.T3Hosts) > 0 {
		tools = append([]block{t3Tool}, tools...)
		sys += fmt.Sprintf(t3Prompt, t3Names(o.T3Hosts))
	}
	if o.Journal != "" {
		tools = append([]block{recallTool}, tools...)
		sys += fmt.Sprintf(recallPrompt, time.Now().Format("Monday 2006-01-02"))
	}
	readOnlyTask := ReadOnly(task)
	if readOnlyTask {
		tools = readOnly(tools)
		sys += readOnlyPrompt
		fmt.Fprintln(o.Log, "  read-only task")
	}
	fails := 0 // turns in a row with a failed tool call
	for st.Turns < o.MaxTurns {
		if o.More != nil {
			if said := o.More(); len(said) > 0 {
				heard(msgs, said)
			}
		}
		st.Turns++
		if o.Overlay != nil {
			o.Overlay.Avoid(append(textBoxes(*o.seen), busyBoxes(ctx)...))
		}
		all := msgs
		if mem != nil {
			mem.set(id, msgs)
			all = mem.history(id)
		}
		resp, err := post(ctx, o, model, extra, sys, tools, all)
		if err != nil {
			return "", st, err
		}
		st.InputTokens += resp.Usage.InputTokens + resp.Usage.CacheRead + resp.Usage.CacheCreation
		st.OutputTokens += resp.Usage.OutputTokens
		fmt.Fprintf(o.Log, "  tokens: new=%d cache_read=%d cache_write=%d out=%d\n", resp.Usage.InputTokens, resp.Usage.CacheRead, resp.Usage.CacheCreation, resp.Usage.OutputTokens)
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
				if args == nil {
					args = map[string]any{}
				}
				delete(args, "ack") // only the human's yes, below in call, sets it
				if why := readOnlyRefusal(b["name"], args); readOnlyTask && why != "" {
					results = append(results, block{"type": "tool_result", "tool_use_id": b["id"], "is_error": true, "content": []block{{"type": "text", "text": why}}})
					continue
				}
				if !offered(tools, b["name"]) {
					fmt.Fprintf(o.Log, "  refused tool %v: not offered\n", b["name"])
					results = append(results, block{"type": "tool_result", "tool_use_id": b["id"], "is_error": true,
						"content": []block{{"type": "text", "text": fmt.Sprintf("There is no tool %v in this task.", b["name"])}}})
					continue
				}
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
					content = captchaHandoff(ctx, cs, o, "hotkey", content)
					results = append(results, block{"type": "tool_result", "tool_use_id": b["id"], "content": content, "is_error": isErr})
					continue
				}
				var content []block
				var isErr bool
				switch b["name"] {
				case "window":
					if o.Manage == nil {
						content, isErr = call(ctx, cs, o, "window", args)
						break
					}
					content, isErr = manage(ctx, cs, &o, args)
				case "clipboard":
					content, isErr = clipboard(o, args)
				case "shell":
					content, isErr = shell(ctx, o, args)
				case "show":
					logCall(o.Log, "show", args)
					title, _ := args["title"].(string)
					text, _ := args["text"].(string)
					image, _ := args["image"].(string)
					o.Overlay.Show(title, text, image)
					content = []block{{"type": "text", "text": "Shown to the human."}}
				case "web":
					content, isErr = web(ctx, cs, o, args)
				case "tabs":
					content, isErr = tabs(ctx, cs, &o, args)
				case "confirm":
					content, isErr = confirm(o, args)
				case "read_text":
					content, isErr = readText(o, args)
				case "schedule":
					content, isErr = schedule(ctx, o, args)
				case "remember":
					content, isErr = remember(o, args)
				case "recall":
					content, isErr = recall(o, args)
				case "system":
					content, isErr = systemCall(o, args)
				case "inbox":
					content, isErr = inbox(ctx, o, args)
				case "t3":
					content, isErr = t3Call(ctx, o, args)
				case "watch_for":
					content, isErr = watchFor(o, args)
				case "annotate":
					content, isErr = annotate(ctx, o, args)
				case "wait_loaded":
					logCall(o.Log, "wait_loaded", args)
					sec, _ := args["seconds"].(float64)
					if sec <= 0 {
						sec = 10
					}
					view, done := waitLoaded(ctx, cs, o, time.Duration(sec*float64(time.Second)))
					note := "The window stopped changing."
					if !done {
						note = "The window still changes."
					}
					content = []block{{"type": "text", "text": note + "\nScreen now:\n" + view}}
				default:
					content, isErr = call(ctx, cs, o, fmt.Sprint(b["name"]), args)
				}
				content = captchaHandoff(ctx, cs, o, fmt.Sprint(b["name"]), content)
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
		if failed := failures(results); failed > 0 {
			fails++
			results = append(results, block{"type": "text", "text": retryNote(fails)})
		} else {
			fails = 0
		}
		msgs = append(msgs, block{"role": "user", "content": results})
	}
	return "", st, fmt.Errorf("no answer after %d model calls", o.MaxTurns)
}

// look returns the text view of the screen: the tree alone for a browser
// page with a real tree, else the tree with OCR text.
func look(ctx context.Context, cs Session, o Options) (string, error) {
	if o.Browser != nil && o.Browser(o.Window) {
		if v, err := lookAt(ctx, cs, o, "atspi"); err == nil && nodes(v) >= 30 {
			if o.seen != nil {
				*o.seen = v
			}
			return v, nil
		}
	}
	return lookAt(ctx, cs, o, "mixed")
}

var nodesRe = regexp.MustCompile(`\bnodes=(\d+)`)

// nodes returns the element count of a view.
func nodes(view string) int {
	m := nodesRe.FindStringSubmatch(view)
	if m == nil {
		return 0
	}
	n, _ := strconv.Atoi(m[1])
	return n
}

// lookAt returns the text view of the screen from source.
func lookAt(ctx context.Context, cs Session, o Options, source string) (string, error) {
	args := map[string]any{"screen": o.Screen, "source": source}
	if o.Window != "" {
		args["window"] = o.Window
	}
	res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: "snapshot", Arguments: args})
	if err != nil {
		return "", err
	}
	text := o.Overlay.Unseen(resultText(res))
	if res.IsError && source != "ocr" && treeless(text) {
		if text, err = lookAt(ctx, cs, o, "ocr"); err == nil && o.seen != nil && source == "mixed" {
			*o.seen = text
		}
		return text, err
	}
	if res.IsError {
		return "", fmt.Errorf("snapshot: %s", text)
	}
	if o.seen != nil && source == "mixed" {
		*o.seen = text
	}
	return text, nil
}

// waitLoaded reads the screen until two views in a row match, or max
// passes. It returns the mixed view and whether it settled. It compares the
// accessibility tree, which reads in about 0.1 s; OCR takes seconds and
// varies, so only a window without a tree is compared with OCR.
func waitLoaded(ctx context.Context, cs Session, o Options, max time.Duration) (string, bool) {
	source := "atspi"
	last, err := lookAt(ctx, cs, o, source)
	if err != nil || strings.Contains(last, " nodes=0 ") {
		source = "mixed"
		last, err = lookAt(ctx, cs, o, source)
	}
	settled := false
	for end := time.Now().Add(max); !settled && time.Now().Before(end) && ctx.Err() == nil; {
		time.Sleep(400 * time.Millisecond)
		now, err2 := lookAt(ctx, cs, o, source)
		settled = err == nil && err2 == nil && body(now) == body(last)
		last, err = now, err2
	}
	view, err := look(ctx, cs, o)
	if err != nil {
		return err.Error(), false
	}
	return view, settled
}

// body drops the first line of a view, "rev: N", which counts the reads.
func body(view string) string {
	if strings.HasPrefix(view, "rev:") {
		_, view, _ = strings.Cut(view, "\n")
	}
	return view
}

var viewLine = regexp.MustCompile(`(?m)^\s*\[([eo]\d+)\] (\S+) "([^"]*)"`)
var refArg = regexp.MustCompile(`\bref=([eo]\d+)\b`)

// relocate replaces each ref=e12 in steps by the role and name that the
// ref had in view, so that a step finds its element again after the page
// changed. A ref without a name in view stays.
func relocate(steps, view string) string {
	found := map[string][2]string{}
	for _, m := range viewLine.FindAllStringSubmatch(view, -1) {
		if m[3] != "" && !strings.Contains(m[3], `"`) {
			found[m[1]] = [2]string{m[2], m[3]}
		}
	}
	return refArg.ReplaceAllStringFunc(steps, func(r string) string {
		f, ok := found[strings.TrimPrefix(r, "ref=")]
		if !ok {
			return r
		}
		if strings.HasPrefix(r, "ref=o") { // OCR text has no real role
			return fmt.Sprintf("name=%q", f[1])
		}
		return fmt.Sprintf("role=%s name=%q", f[0], f[1])
	})
}

var placed = regexp.MustCompile(`(?m)^\s*\[[eo]\d+\] \S+ "((?:[^"\\]|\\.)+)".*? \((-?\d+),(-?\d+)\)`)

// textBoxes guesses the boxes of the named elements of a view: the view
// gives only their centres, so the width comes from the name's length.
func textBoxes(view string) [][4]int {
	var boxes [][4]int
	for _, m := range placed.FindAllStringSubmatch(view, -1) {
		x, _ := strconv.Atoi(m[2])
		y, _ := strconv.Atoi(m[3])
		w := min(8*len([]rune(m[1]))+16, 600)
		boxes = append(boxes, [4]int{x - w/2, y - 12, w, 24})
	}
	return boxes
}

// stale reports whether a failed steps call failed because the window
// changed under it, such as a page that still loads.
func stale(text string) bool {
	return strings.Contains(text, "no AT-SPI window") || strings.Contains(text, "unknown ref") || strings.Contains(text, "stale_ref")
}

// watch reads the tree every 300 ms after an action until it stays the same
// or 3 s pass, and returns what changed and when, counted from the start of
// the action. So the model sees time pass, as a human who watches the
// screen does, without a video.
func watch(ctx context.Context, cs Session, o Options, before string, start time.Time) string {
	var log []string
	last, prev := before, ""
	for end := time.Now().Add(3 * time.Second); time.Now().Before(end) && ctx.Err() == nil; {
		now, err := lookAt(ctx, cs, o, "atspi")
		if err != nil {
			break
		}
		if c := changes(last, now); c != "" {
			log = append(log, fmt.Sprintf("+%.1f s: %s", time.Since(start).Seconds(), c))
		} else if body(now) == body(prev) {
			return "While acting: " + orNothing(log) + fmt.Sprintf("\nSettled at +%.1f s.", time.Since(start).Seconds())
		}
		last, prev = now, now
		time.Sleep(300 * time.Millisecond)
	}
	return "While acting: " + orNothing(log) + fmt.Sprintf("\nStill changing at +%.1f s.", time.Since(start).Seconds())
}

func orNothing(log []string) string {
	if len(log) == 0 {
		return "nothing changed."
	}
	return "\n" + strings.Join(log, "\n")
}

// changes says which named elements came and went between two views.
func changes(a, b string) string {
	names := func(v string) map[string]bool {
		m := map[string]bool{}
		for _, x := range viewLine.FindAllStringSubmatch(v, -1) {
			if x[3] != "" {
				m[x[2]+" \""+x[3]+"\""] = true
			}
		}
		return m
	}
	was, is := names(a), names(b)
	diff := func(x, y map[string]bool) []string {
		var out []string
		for k := range x {
			if !y[k] {
				out = append(out, k)
			}
		}
		sort.Strings(out)
		return out
	}
	added, gone := diff(is, was), diff(was, is)
	sample := func(l []string) string {
		if len(l) > 4 {
			return strings.Join(l[:4], ", ") + ", …"
		}
		return strings.Join(l, ", ")
	}
	var parts []string
	if len(added) > 0 {
		parts = append(parts, fmt.Sprintf("%d new (%s)", len(added), sample(added)))
	}
	if len(gone) > 0 {
		parts = append(parts, fmt.Sprintf("%d gone (%s)", len(gone), sample(gone)))
	}
	return strings.Join(parts, "; ")
}

// manage runs the window tool and moves the work to the window it returns.
func manage(ctx context.Context, cs Session, o *Options, args map[string]any) ([]block, bool) {
	logCall(o.Log, "window", args)
	action, _ := args["action"].(string)
	target, _ := args["target"].(string)
	ws, _ := args["workspace"].(float64)
	if err := o.Overlay.Acquire(ctx); err != nil {
		return []block{{"type": "text", "text": err.Error()}}, true
	}
	o.Overlay.Say(plain("window " + action + " " + target))
	focus, summary, err := o.Manage(action, target, int(ws))
	o.Overlay.Release()
	if err != nil {
		return []block{{"type": "text", "text": err.Error()}}, true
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

// clipboard runs the clipboard tool.
func clipboard(o Options, args map[string]any) ([]block, bool) {
	var text *string
	if t, ok := args["text"].(string); ok {
		text = &t
		logCall(o.Log, "clipboard", map[string]any{"write": len(t)})
	} else {
		logCall(o.Log, "clipboard", map[string]any{"read": true})
	}
	got, err := o.Clipboard(text)
	if err != nil {
		return []block{{"type": "text", "text": err.Error()}}, true
	}
	if text != nil {
		return []block{{"type": "text", "text": "Written. Press ctrl+v to paste it."}}, false
	}
	return []block{{"type": "text", "text": "Clipboard:\n" + got}}, false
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
	if selectCopy(keys) {
		return fail(errSelectCopy)
	}
	if err := holdFocus(ctx, *o); err != nil {
		return fail(err)
	}
	if err := o.Overlay.Acquire(ctx); err != nil {
		return fail(err)
	}
	var said []string
	for _, k := range keys {
		if w := plain("key " + k); w != "" {
			said = append(said, w)
		}
	}
	if len(said) > 0 {
		o.Overlay.Say(strings.Join(said, " · "))
	}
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
		// the view came from the tree alone: steps need no OCR either
		if o.seen != nil && strings.Contains(*o.seen, "source=atspi nodes=") && !strings.Contains(fmt.Sprint(args["steps"]), "ref=o") {
			args["source"] = "atspi"
		}
	}
	if name == "screenshot" && o.Origin != nil && o.Window != "" {
		toWindow(args, o.Origin(o.Window))
	}
	logCall(o.Log, name, args)
	var before string
	start := time.Now()
	if name == "steps" || name == "click" {
		if err := holdFocus(ctx, o); err != nil {
			return []block{{"type": "text", "text": err.Error()}}, true
		}
		if err := o.Overlay.Acquire(ctx); err != nil {
			return []block{{"type": "text", "text": err.Error()}}, true
		}
		defer o.Overlay.Release()
		if v, err := lookAt(ctx, cs, o, "atspi"); err == nil && nodes(v) > 0 {
			before, start = v, time.Now() // the tree to compare with while the action runs
		}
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
		if selectCopy(strings.Split(fmt.Sprint(args["steps"]), "\n")) {
			return []block{{"type": "text", "text": errSelectCopy.Error()}}, true
		}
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
		if !o.askReally(q) { // the guard asks for deletes and sends: a real yes, no countdown
			fmt.Fprintln(o.Log, "  denied")
			return []block{{"type": "text", "text": "The human denied this action. Do not retry it."}}, true
		}
		args["ack"] = "allowed by the human at the terminal"
		if name == "steps" {
			args["steps"] = fromFailed(fmt.Sprint(args["steps"]), resultText(res))
		}
		res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	}
	if err == nil && res.IsError && args["source"] != nil && args["source"] != "ocr" && treeless(resultText(res)) {
		args["source"] = "ocr"
		res, err = cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
	}
	if err != nil {
		return []block{{"type": "text", "text": err.Error()}}, true
	}
	var out []block
	for _, c := range res.Content {
		switch c := c.(type) {
		case *mcp.TextContent:
			out = append(out, block{"type": "text", "text": shotNote(o.Overlay.Unseen(c.Text))})
		case *mcp.ImageContent:
			out = append(out, block{"type": "image", "source": block{"type": "base64", "media_type": c.MIMEType, "data": base64.StdEncoding.EncodeToString(c.Data)}})
		}
	}
	if res.IsError {
		fmt.Fprintln(o.Log, "  "+firstLine(resultText(res)))
	}
	if name == "steps" && res.IsError && stale(resultText(res)) && o.seen != nil {
		// the page changed under the step: wait for it, find the
		// elements again by role and name, and try once more
		seen := *o.seen
		waitLoaded(ctx, cs, o, 3*time.Second)
		args["steps"] = relocate(fromFailed(fmt.Sprint(args["steps"]), resultText(res)), seen)
		fmt.Fprintf(o.Log, "  retry: %s\n", args["steps"])
		if res2, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args}); err == nil {
			res, out = res2, nil
			for _, c := range res.Content {
				if c, ok := c.(*mcp.TextContent); ok {
					out = append(out, block{"type": "text", "text": c.Text})
				}
			}
			if res.IsError {
				fmt.Fprintln(o.Log, "  "+firstLine(resultText(res)))
			}
		}
	}
	if name == "snapshot" && !res.IsError && o.seen != nil {
		*o.seen = o.Overlay.Unseen(resultText(res))
	}
	if before != "" {
		w := watch(ctx, cs, o, before, start)
		fmt.Fprintln(o.Log, "  "+strings.ReplaceAll(w, "\n", " | "))
		out = append(out, block{"type": "text", "text": w})
	}
	if name == "steps" || (name == "click" && before != "") {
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
	case "window":
		action, target, _ := strings.Cut(rest, " ")
		switch action {
		case "launch":
			return "Opening " + target
		case "focus":
			return "Switching to " + target
		case "move":
			return "Moving " + target
		case "close":
			return "Closing " + target
		}
		return "Switching workspace"
	case "key":
		if t, ok := strings.CutPrefix(rest, "type "); ok { // a hotkey entry
			return "Typing " + t
		}
		return "" // a key press is a helper: the human sees what it does
	}
	return ""
}

// failures counts the tool results that failed.
func failures(results []block) int {
	n := 0
	for _, r := range results {
		if r["is_error"] == true {
			n++
		}
	}
	return n
}

// retryNote tells the model what to do after fails turns in a row failed:
// try another way twice, then stop and ask.
func retryNote(fails int) string {
	if fails >= 3 {
		return "That failed again. Stop trying: tell the human in one sentence what blocked you and what you need."
	}
	return fmt.Sprintf("That failed (try %d of 2). Read the screen, then try a different way, not the same call again.", fails)
}

// treeless reports whether a tool failed because the accessibility tree
// cannot tell the window apart, such as one of several Chrome windows:
// OCR still reads it.
func treeless(text string) bool { return strings.Contains(text, "use source ocr") }

// offered is true when name is one of the tools of this task.
func offered(tools []block, name any) bool {
	for _, t := range tools {
		if t["name"] == name {
			return true
		}
	}
	return false
}

var failedLine = regexp.MustCompile(`FAILED line (\d+)`)

// fromFailed keeps the steps from the failed line on, so that a retry does
// not repeat the lines that ran. The lines before it become comments, which
// keeps the line numbers.
func fromFailed(steps, report string) string {
	m := failedLine.FindStringSubmatch(report)
	if m == nil {
		return steps
	}
	n, _ := strconv.Atoi(m[1])
	lines := strings.Split(steps, "\n")
	for i := 0; i < n-1 && i < len(lines); i++ {
		lines[i] = "#"
	}
	return strings.Join(lines, "\n")
}
