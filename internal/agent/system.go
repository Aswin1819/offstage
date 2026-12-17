package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

const systemPrompt = `
You know the human's machine through the system tool: their own notes on it, an inventory of its apps, scripts, services, devices and keybinds, and how-tos that you saved before. Before you work out how to do something on this machine (a device, an app, a script, a service, a setting), search it, and use what it says over a guess. When it has nothing and you do not know how, look it up with the web tool (search, then read the best page) before you try things, and fit what you read to this machine: check the inventory for what is installed. After you find a way to do a new kind of task that worked, and you checked that it worked, save a short how-to: the steps or commands, and how to check the result. Topics:
%s`

var systemTool = block{
	"name":        "system",
	"description": "Search what you know about this machine (the human's notes, the inventory, saved how-tos), or save a how-to.",
	"input_schema": block{
		"type": "object",
		"properties": block{
			"action": block{"type": "string", "enum": []string{"search", "save_howto"}, "description": "default search"},
			"words":  block{"type": "string", "description": "search: words that must all show in a section, such as: bluetooth headphones"},
			"name":   block{"type": "string", "description": "save_howto: short name, such as: connect headphones"},
			"text":   block{"type": "string", "description": "save_howto: the steps or commands, and how to check the result; at most 2000 characters"},
		},
	},
}

// systemMax caps a search answer, in bytes.
const systemMax = 6000

// knowPart is one part of a knowledge file, under one heading.
type knowPart struct{ file, title, body string }

var heading = regexp.MustCompile(`(?m)^#{1,3} `)

// sections splits the knowledge files and the how-tos at their headings.
func (o Options) sections() []knowPart {
	files := append([]string{}, o.SystemFiles...)
	howtos, _ := filepath.Glob(filepath.Join(o.Howtos, "*.md"))
	sort.Strings(howtos)
	files = append(files, howtos...)
	var out []knowPart
	for _, f := range files {
		b, err := os.ReadFile(f)
		if err != nil {
			continue
		}
		text := string(b)
		starts := append(heading.FindAllStringIndex(text, -1), []int{len(text), len(text)})
		if starts[0][0] > 0 {
			starts = append([][]int{{0, 0}}, starts...)
		}
		for i := 0; i+1 < len(starts); i++ {
			part := strings.TrimSpace(text[starts[i][0]:starts[i+1][0]])
			if part == "" {
				continue
			}
			title, _, _ := strings.Cut(part, "\n")
			out = append(out, knowPart{f, strings.TrimLeft(title, "# "), part})
		}
	}
	return out
}

// systemIndex lists the topics for the prompt: the headings of each file,
// cut to keep the prompt short.
func (o Options) systemIndex() string {
	var b strings.Builder
	last := ""
	for _, s := range o.sections() {
		if s.file != last {
			fmt.Fprintf(&b, "\n%s:", strings.TrimSuffix(filepath.Base(s.file), ".md"))
			last = s.file
		} else {
			b.WriteString(";")
		}
		b.WriteString(" " + short(s.title, 60))
		if b.Len() > 2500 {
			b.WriteString(" …")
			break
		}
	}
	return b.String()
}

func systemCall(o Options, args map[string]any) ([]block, bool) {
	logCall(o.Log, "system", args)
	text := func(s string, isErr bool) ([]block, bool) { return []block{{"type": "text", "text": s}}, isErr }
	if args["action"] == "save_howto" {
		name, _ := args["name"].(string)
		body, _ := args["text"].(string)
		slug := strings.Trim(regexp.MustCompile(`[^a-z0-9]+`).ReplaceAllString(strings.ToLower(name), "-"), "-")
		if slug == "" || strings.TrimSpace(body) == "" {
			return text("give the how-to a name and its text", true)
		}
		if len(body) > 2000 {
			return text("keep the how-to under 2000 characters", true)
		}
		path := filepath.Join(o.Howtos, slug+".md")
		if err := os.MkdirAll(o.Howtos, 0o700); err != nil {
			return text(err.Error(), true)
		}
		if err := os.WriteFile(path, []byte("# "+name+"\n\n"+strings.TrimSpace(body)+"\n"), 0o600); err != nil {
			return text(err.Error(), true)
		}
		return text("Saved the how-to "+path+".", false)
	}
	q, _ := args["words"].(string)
	words := strings.Fields(strings.ToLower(q))
	if len(words) == 0 {
		return text("give words to search for", true)
	}
	var b strings.Builder
	for _, s := range o.sections() {
		low := strings.ToLower(s.body)
		all := true
		for _, w := range words {
			all = all && strings.Contains(low, w)
		}
		if !all {
			continue
		}
		part := s.body
		if len(part) > 1500 { // a long section: only its lines that hold a word
			var lines []string
			for _, l := range strings.Split(part, "\n") {
				for _, w := range words {
					if strings.Contains(strings.ToLower(l), w) {
						lines = append(lines, l)
						break
					}
				}
			}
			part = s.title + "\n" + short(strings.Join(lines, "\n"), 1500)
		}
		entry := fmt.Sprintf("[%s] %s\n\n", filepath.Base(s.file), part)
		if b.Len()+len(entry) > systemMax {
			b.WriteString("[more sections match: use more words]\n")
			break
		}
		b.WriteString(entry)
	}
	if b.Len() == 0 {
		return text("Nothing about that in the notes, the inventory or the how-tos. If you do not know how, look it up with the web tool, then check this machine with the shell. Save a how-to when it works.", false)
	}
	return text(b.String(), false)
}
