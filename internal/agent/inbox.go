package agent

import (
	"context"
	"fmt"
	"sort"
	"strings"
	"sync"
)

const inboxPrompt = `
When the human asks what needs them, or for their inbox, call inbox once: it gathers the T3 Code threads that wait for them or finished, the open alerts and the watches. Answer in a few short lines: the threads that wait for them first, then every open alert by name, then the watches. Leave out a part only when it is empty.`

var inboxTool = block{
	"name":        "inbox",
	"description": "What needs the human now: T3 Code threads on every machine that wait for input, failed or finished in the last hours, the open alerts, and the running watches.",
	"input_schema": block{
		"type":       "object",
		"properties": block{"hours": block{"type": "number", "description": "finished T3 work since this many hours, default 12"}},
	},
}

// inbox gathers what needs the human. T3 Code runs on each machine at once.
func inbox(ctx context.Context, o Options, args map[string]any) ([]block, bool) {
	logCall(o.Log, "inbox", args)
	hours, _ := args["hours"].(float64)
	var names []string
	for name := range o.T3Hosts {
		names = append(names, name)
	}
	sort.Strings(names)
	parts := make([]string, len(names))
	var wg sync.WaitGroup
	for i, name := range names {
		wg.Add(1)
		go func() {
			defer wg.Done()
			res, _ := t3Call(ctx, Options{Log: o.Log, T3Hosts: o.T3Hosts}, map[string]any{"action": "attention", "machine": name, "hours": hours})
			parts[i] = fmt.Sprintf("T3 Code on %s:\n%s", name, res[0]["text"])
		}()
	}
	wg.Wait()
	if o.Inbox != nil {
		parts = append(parts, o.Inbox())
	}
	return []block{{"type": "text", "text": strings.Join(parts, "\n\n")}}, false
}
