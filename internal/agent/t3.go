package agent

import (
	"context"
	_ "embed"
	"encoding/base64"
	"fmt"
	"os/exec"
	"sort"
	"strings"
	"time"
)

//go:embed t3helper.py
var t3Helper string

const t3Prompt = `
The human works in T3 Code, an app where coding agents run in threads inside projects. Use the t3 tool for it, never the screen: it lists projects and threads, reads a thread, starts a thread, sends a message, and finds threads that need the human (waiting for input, failed or finished). Machines: %s. Ask which machine only when the human names none and the project is on more than one. A thread that waits for input takes a send as its answer.`

var t3Tool = block{
	"name":        "t3",
	"description": "Drive T3 Code on one of the human's machines. Returns text.",
	"input_schema": block{
		"type": "object",
		"properties": block{
			"action":  block{"type": "string", "enum": []string{"projects", "threads", "read", "start", "send", "attention"}},
			"machine": block{"type": "string", "description": "machine name; default this machine"},
			"project": block{"type": "string", "description": "threads, start: project title, id or folder"},
			"thread":  block{"type": "string", "description": "read, send: thread id"},
			"message": block{"type": "string", "description": "start, send: the message for the thread's agent"},
			"title":   block{"type": "string", "description": "start: thread title; default the message's first line"},
			"count":   block{"type": "number", "description": "threads: how many, default 15; read: how many latest messages, default 6"},
			"hours":   block{"type": "number", "description": "attention: finished work since this many hours, default 12"},
		},
		"required": []string{"action"},
	},
}

// t3Call runs the helper for args on the machine, locally or over ssh.
func t3Call(ctx context.Context, o Options, args map[string]any) ([]block, bool) {
	logCall(o.Log, "t3", args)
	str := func(k string) string { s, _ := args[k].(string); return strings.TrimSpace(s) }
	enc := func(k string) string { // "_" stands for empty: ssh drops an empty argument
		if str(k) == "" {
			return "_"
		}
		return base64.StdEncoding.EncodeToString([]byte(str(k)))
	}
	num := func(k string, def float64) string {
		if n, _ := args[k].(float64); n > 0 {
			def = n
		}
		return fmt.Sprint(int(def))
	}
	fail := func(f string, a ...any) ([]block, bool) {
		return []block{{"type": "text", "text": fmt.Sprintf(f, a...)}}, true
	}
	machine := str("machine")
	if machine == "" {
		machine = t3Local(o.T3Hosts)
	}
	target, ok := o.T3Hosts[strings.ToLower(machine)]
	if !ok {
		return fail("no machine %q; the machines are %s", machine, t3Names(o.T3Hosts))
	}
	var argv []string
	switch act := str("action"); act {
	case "projects":
		argv = []string{act}
	case "threads":
		argv = []string{act, enc("project"), num("count", 15)}
	case "read":
		argv = []string{act, enc("thread"), num("count", 6)}
	case "start":
		argv = []string{act, enc("project"), enc("message"), enc("title")}
	case "send":
		argv = []string{act, enc("thread"), enc("message")}
	case "attention":
		argv = []string{act, num("hours", 12)}
	default:
		return fail("unknown action %q", act)
	}
	if (argv[0] == "start" || argv[0] == "send") && str("message") == "" {
		return fail("give the message")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	cmd := exec.CommandContext(ctx, "python3", append([]string{"-"}, argv...)...)
	if target != "" { // base64 arguments need no shell quotes
		cmd = exec.CommandContext(ctx, "ssh", append([]string{"-o", "BatchMode=yes", target, "python3", "-"}, argv...)...)
	}
	cmd.Stdin = strings.NewReader(t3Helper)
	out, err := cmd.CombinedOutput()
	text := strings.TrimSpace(string(out))
	if len(text) > 8000 {
		text = text[:8000] + "\n[cut]"
	}
	if err != nil {
		return fail("t3 on %s failed: %v\n%s", machine, err, text)
	}
	return []block{{"type": "text", "text": text}}, false
}

// t3Local is the machine that needs no ssh.
func t3Local(hosts map[string]string) string {
	for name, target := range hosts {
		if target == "" {
			return name
		}
	}
	return ""
}

func t3Names(hosts map[string]string) string {
	var names []string
	for name, target := range hosts {
		if target == "" {
			name += " (this machine)"
		}
		names = append(names, name)
	}
	sort.Strings(names)
	return strings.Join(names, ", ")
}
