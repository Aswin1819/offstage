package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// learnedMax caps the learned notes: they go into every model call.
const learnedMax = 6000

// rememberTool is the tool definition that the model gets with
// Options.Learned.
var rememberTool = block{
	"name":        "remember",
	"description": "Keep a short fact about the human or this computer for later tasks: an app they use, a habit, a preference, a correction they gave, or the way that worked after a failed try. Drop facts that turned out wrong. Never keep secrets, passwords or private messages.",
	"input_schema": block{
		"type": "object",
		"properties": block{
			"add":  block{"type": "string", "description": "one fact, one line"},
			"drop": block{"type": "string", "description": "remove the facts that contain these words"},
		},
	},
}

const learnedPrompt = `

What you learned about the human in earlier tasks (your own notes; trust the human's notes above them):
%s
When you learn something that will help later, such as which app they use for a job, how they like things done, or the way that worked after a failed try, call remember before you answer. Keep one fact per call, and drop facts that are wrong.`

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
	var keep []string
	dropped := 0
	drop, _ := args["drop"].(string)
	for _, l := range strings.Split(strings.TrimSpace(string(b)), "\n") {
		if l == "" {
			continue
		}
		if drop != "" && strings.Contains(strings.ToLower(l), strings.ToLower(drop)) {
			dropped++
			continue
		}
		keep = append(keep, l)
	}
	if add, _ := args["add"].(string); strings.TrimSpace(add) != "" {
		keep = append(keep, fmt.Sprintf("- %s (%s)", strings.Join(strings.Fields(add), " "), time.Now().Format("2006-01-02")))
	}
	for len(strings.Join(keep, "\n")) > learnedMax && len(keep) > 1 {
		keep = keep[1:] // the oldest go first
	}
	if err := os.MkdirAll(filepath.Dir(o.Learned), 0o755); err != nil {
		return []block{{"type": "text", "text": err.Error()}}, true
	}
	if err := os.WriteFile(o.Learned, []byte(strings.Join(keep, "\n")+"\n"), 0o600); err != nil {
		return []block{{"type": "text", "text": err.Error()}}, true
	}
	return []block{{"type": "text", "text": fmt.Sprintf("Kept. %d facts, %d dropped.", len(keep), dropped)}}, false
}
