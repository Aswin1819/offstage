package agent

import "strings"

const readOnlyPrompt = `
This task only asks to look and explain. Change nothing: you have only the tools that read, point and show.`

// readOnlyTools may run in a task that only asks to explain. The t3 and
// watch_for tools stay for their reading actions; see readOnlyRefusal.
var readOnlyTools = map[string]bool{"snapshot": true, "screenshot": true, "read_text": true, "annotate": true, "show": true,
	"recall": true, "wait_loaded": true, "web": true, "tabs": true, "t3": true, "watch_for": true, "inbox": true, "system": true}

// ReadOnly is true for a task that asks only to explain what is on the
// screen, such as "explain this error" or "what does this button do".
func ReadOnly(task string) bool {
	t := strings.ToLower(strings.TrimSpace(task))
	for _, p := range []string{"explain", "describe", "summarize", "summarise", "what does", "what is this", "what's this", "whats this", "why "} {
		if strings.HasPrefix(t, p) {
			return true
		}
	}
	return false
}

// readOnlyRefusal returns why a read-only task may not make this call, or "".
func readOnlyRefusal(name any, args map[string]any) string {
	act, _ := args["action"].(string)
	switch {
	case name == "t3" && (act == "start" || act == "send"):
		return "This task only explains: do not start or send in T3 Code."
	case name == "system" && act == "save_howto":
		return "This task only explains: do not save how-tos."
	case name == "watch_for" && act != "list":
		return "This task only explains: only list watches."
	}
	return ""
}

// readOnly keeps the tools that a read-only task may use.
func readOnly(tools []block) []block {
	var out []block
	for _, t := range tools {
		if readOnlyTools[t["name"].(string)] {
			out = append(out, t)
		}
	}
	return out
}
