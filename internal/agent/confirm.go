package agent

const confirmPrompt = `
Before you send anything to another person (a Teams or chat message, a mail, a post), call confirm with who gets it and the exact text, and send only after a yes. For Teams, use the Teams tab in Firefox.`

var confirmTool = block{
	"name":        "confirm",
	"description": "Ask the human a yes-or-no question on a card in the overlay, and wait until they answer.",
	"input_schema": block{
		"type":       "object",
		"properties": block{"question": block{"type": "string", "description": "for a message: who gets it and the exact text, then: send it?"}},
		"required":   []string{"question"},
	},
}

// confirm asks the human on the overlay's card, which waits for a click,
// not the countdown card that runs by itself.
func confirm(o Options, args map[string]any) ([]block, bool) {
	q, _ := args["question"].(string)
	logCall(o.Log, "confirm", args)
	ask := o.Ask
	if o.Overlay != nil {
		ask = o.Overlay.Ask
	}
	if ask != nil && ask(q) {
		return []block{{"type": "text", "text": "The human said yes."}}, false
	}
	return []block{{"type": "text", "text": "The human said no. Do not send it."}}, false
}
