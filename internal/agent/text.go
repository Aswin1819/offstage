package agent

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"
)

const textPrompt = `
To read a page, a document or a long text, call read_text: it reads the whole window, also the parts out of view, and the human sees nothing. Never select all and copy, and never scroll only to read.`

var readTextTool = block{
	"name":        "read_text",
	"description": "Read all the text of the window, also the parts out of view, without keys, scrolling or the clipboard. The human sees nothing. Use it to read or summarize a page, a mail or a document.",
	"input_schema": block{
		"type": "object",
		"properties": block{
			"offset": block{"type": "integer", "description": "read on from this character; the text tells where it stopped"},
		},
	},
}

// textPage is the most text that one read_text result holds.
const textPage = 12000

// readText returns one page of the window's text.
func readText(o Options, args map[string]any) ([]block, bool) {
	logCall(o.Log, "read_text", args)
	text, err := o.Text(o.Window)
	if err != nil {
		return []block{{"type": "text", "text": err.Error()}}, true
	}
	if strings.TrimSpace(text) == "" {
		return []block{{"type": "text", "text": "The window has no readable text. Use the text view or a screenshot."}}, true
	}
	r := []rune(text)
	off, _ := args["offset"].(float64)
	a := min(max(int(off), 0), len(r))
	b := min(a+textPage, len(r))
	head := fmt.Sprintf("Characters %d-%d of %d.", a, b, len(r))
	if b < len(r) {
		head += fmt.Sprintf(" To read on, call read_text with offset %d.", b)
	}
	return []block{{"type": "text", "text": head + "\n" + string(r[a:b])}}, false
}

var (
	selectAll = regexp.MustCompile(`(?i)\b(ctrl|control)\s*\+\s*a\b`)
	copyKey   = regexp.MustCompile(`(?i)\b(ctrl|control)\s*\+\s*c\b`)
)

var errSelectCopy = errors.New("Do not select all and copy: the human sees it. To read the text, call read_text. To copy it, call read_text, then the clipboard tool.")

// selectCopy reports whether keys or steps select all and copy, the visible
// way to read a window.
func selectCopy(keys []string) bool {
	all := strings.Join(keys, "\n")
	return selectAll.MatchString(all) && copyKey.MatchString(all)
}

const guidePrompt = `
When the human asks where something is or how to do something ("show me", "where is", "how do I"), point at it with annotate (an arrow, a circle or a box with a short label) and do not click: they want to learn it.
When the human asks what is on the screen or in a window, read it (read_text, the text view, or a screenshot only when the window has no text), then answer in two or three short sentences: what it is, and what matters in it.
Use Firefox for websites. Open Chrome only when the human asks for it or a site does not work in Firefox, and close Chrome when that task is done.
Never click, type into or solve a CAPTCHA or any other human check. When one shows, the human clears it while you wait.`

const tabsPrompt = `
Before you open a website or a web app (Teams, Gmail, LinkedIn…), call tabs with action list: when it is open in any browser window, on any workspace, call tabs with action switch: it brings that window and tab to the front. Never click a tab, and never use window focus for it. Open a new tab only when no tab has the site.`

var tabsTool = block{
	"name":        "tabs",
	"description": "List the open tabs of every browser window on every workspace, or show one tab and focus its window.",
	"input_schema": block{
		"type": "object",
		"properties": block{
			"action": block{"type": "string", "enum": []string{"list", "switch"}},
			"window": block{"type": "string", "description": "switch: the window address from the list"},
			"tab":    block{"type": "integer", "description": "switch: the tab number from the list"},
		},
		"required": []string{"action"},
	},
}

// tabs lists browser tabs, or shows one and moves the work to its window.
func tabs(ctx context.Context, cs Session, o *Options, args map[string]any) ([]block, bool) {
	logCall(o.Log, "tabs", args)
	fail := func(err error) ([]block, bool) { return []block{{"type": "text", "text": err.Error()}}, true }
	if args["action"] != "switch" {
		list, err := o.Tabs()
		if err != nil {
			return fail(err)
		}
		return []block{{"type": "text", "text": list}}, false
	}
	win, _ := args["window"].(string)
	n, _ := args["tab"].(float64)
	if err := o.Overlay.Acquire(ctx); err != nil {
		return fail(err)
	}
	changed, err := o.SwitchTab(win, int(n))
	o.Overlay.Release()
	if err != nil {
		return fail(err)
	}
	o.Window = win
	if !changed {
		return []block{{"type": "text", "text": fmt.Sprintf("The shown tab did not change: tab %d was shown already, or the tab list is old. Check the window title before you go on.", int(n))}}, false
	}
	view, _ := waitLoaded(ctx, cs, *o, 3*time.Second) // the new page, not the last one
	return []block{{"type": "text", "text": "Switched.\nScreen now:\n" + view}}, false
}
