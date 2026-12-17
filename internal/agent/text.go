package agent

import (
	"errors"
	"fmt"
	"regexp"
	"strings"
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
