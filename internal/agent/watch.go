package agent

import "fmt"

const watchPrompt = `
When the human says "watch for" something, or asks to hear when something happens (a reply in Teams, a build that ends, a question in a T3 thread, a page that loads), call watch_for with words that will show on the screen when it happens, then end the task. It watches in the background with little memory, tells the human when the words newly show (words already on the screen do not count), and runs "then" as a new task. To stop watches, call watch_for with action stop.`

var watchTool = block{
	"name":        "watch_for",
	"description": "Watch a window, a browser tab or the notifications in the background until words show (or go away), then tell the human and run an optional next task. Returns at once. Also list or stop the watches.",
	"input_schema": block{
		"type": "object",
		"properties": block{
			"action":  block{"type": "string", "enum": []string{"add", "list", "stop"}, "description": "default add"},
			"what":    block{"type": "string", "description": "what you watch for, in the human's words, for the message"},
			"words":   block{"type": "string", "description": "words that must all show, such as: Daliya Joseph; or: Finished release; or: Arjun's question. Case does not matter"},
			"gone":    block{"type": "boolean", "description": "true: wait until the words are gone, such as Loading"},
			"window":  block{"type": "string", "description": "window address or app class; default the window of this task"},
			"tab":     block{"type": "string", "description": "words of a browser tab title: watch that tab's page also while it is in the background"},
			"minutes": block{"type": "number", "description": "give up after this, default 30, at most 240"},
			"then":    block{"type": "string", "description": "a task to run when it happens, in the human's words; empty only tells the human"},
			"id":      block{"type": "number", "description": "with stop: the watch to stop; none stops all"},
		},
	},
}

// watchFor passes the call to Options.Watch.
func watchFor(o Options, args map[string]any) ([]block, bool) {
	logCall(o.Log, "watch_for", args)
	if w, _ := args["window"].(string); w == "" && o.Window != "" {
		args["window"] = o.Window
	}
	text, err := o.Watch(args)
	if err != nil {
		return []block{{"type": "text", "text": fmt.Sprint(err)}}, true
	}
	if args["action"] == "list" && o.Overlay != nil { // the panel shows them; "stop watch 2" ends one
		o.Overlay.Show("Watches", text+"\nSay \"stop watch N\" to end one.", "")
	}
	return []block{{"type": "text", "text": text}}, false
}
