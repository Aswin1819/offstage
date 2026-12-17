package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// learnedMax caps the learned notes: they go into every model call.
const learnedMax = 6000

// topics are the sections of the learned notes, in file order. Lines of
// an older file without sections go to the last one.
var topics = []string{"People", "Habits", "Preferences", "Setup"}

// rememberTool is the tool definition that the model gets with
// Options.Learned.
var rememberTool = block{
	"name":        "remember",
	"description": "Keep a short fact for later tasks, or correct one. People: who someone is to the human and how they work with them. Habits: what the human does often, and when. Preferences: how they like things done. Setup: apps, sites and the way that worked after a failed try. To correct a fact, drop it and add the right one. Never keep secrets, passwords or the text of private messages.",
	"input_schema": block{
		"type": "object",
		"properties": block{
			"topic": block{"type": "string", "enum": []string{"people", "habits", "preferences", "setup"}},
			"add":   block{"type": "string", "description": "one fact, one line"},
			"drop":  block{"type": "string", "description": "remove the facts, in any topic, that contain these words"},
		},
	},
}

const learnedPrompt = `

What you learned about the human in earlier tasks (your own notes in %s; the human may edit them; trust the human's notes above them):
%s
When you learn something that will help later, such as a person they work with, a habit, how they like things done, or the way that worked after a failed try, call remember before you answer. Keep one fact per call. When the human corrects a fact or asks you to forget one, call remember with drop, and add the right fact.`

// readLearned returns the learned notes, or "(none yet)".
func readLearned(path string) string {
	b, err := os.ReadFile(path)
	if s := strings.TrimSpace(string(b)); err == nil && s != "" {
		return s
	}
	return "(none yet)"
}

// remember adds or drops facts in the learned notes file.
func remember(o Options, args map[string]any) ([]block, bool) {
	logCall(o.Log, "remember", args)
	b, _ := os.ReadFile(o.Learned)
	facts := map[string][]string{}
	topic := topics[len(topics)-1]
	dropped := 0
	drop, _ := args["drop"].(string)
	for _, l := range strings.Split(string(b), "\n") {
		l = strings.TrimSpace(l)
		if h, ok := strings.CutPrefix(l, "## "); ok {
			topic = section(h)
			continue
		}
		if l == "" {
			continue
		}
		if drop != "" && strings.Contains(strings.ToLower(l), strings.ToLower(drop)) {
			dropped++
			continue
		}
		facts[topic] = append(facts[topic], l)
	}
	if add, _ := args["add"].(string); strings.TrimSpace(add) != "" {
		t, _ := args["topic"].(string)
		t = section(t)
		add = strings.TrimSpace(datedFact.ReplaceAllString(add, "")) // the date is added here
		facts[t] = append(facts[t], fmt.Sprintf("- %s (%s)", strings.Join(strings.Fields(add), " "), time.Now().Format("2006-01-02")))
	}
	text := func() string {
		var out strings.Builder
		for _, t := range topics {
			if len(facts[t]) > 0 {
				fmt.Fprintf(&out, "## %s\n%s\n", t, strings.Join(facts[t], "\n"))
			}
		}
		return out.String()
	}
	for len(text()) > learnedMax { // the oldest fact of the longest topic goes first
		long := topics[0]
		for _, t := range topics {
			if len(facts[t]) > len(facts[long]) {
				long = t
			}
		}
		facts[long] = facts[long][1:]
	}
	if err := os.MkdirAll(filepath.Dir(o.Learned), 0o755); err != nil {
		return []block{{"type": "text", "text": err.Error()}}, true
	}
	if err := os.WriteFile(o.Learned, []byte(text()), 0o600); err != nil {
		return []block{{"type": "text", "text": err.Error()}}, true
	}
	n := 0
	for _, f := range facts {
		n += len(f)
	}
	return []block{{"type": "text", "text": fmt.Sprintf("Kept. %d facts, %d dropped.", n, dropped)}}, false
}

// datedFact matches a date that the model put at the end of a fact.
var datedFact = regexp.MustCompile(`\s*\(\d{4}-\d{2}-\d{2}\)\s*$`)

// section returns the topic that a name or heading means; Setup when none.
func section(name string) string {
	for _, t := range topics {
		if strings.EqualFold(strings.TrimSpace(name), t) {
			return t
		}
	}
	return topics[len(topics)-1]
}
