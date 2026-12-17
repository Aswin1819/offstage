package agent

import (
	"context"
	"fmt"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// webTool is the tool definition of web: it reads pages in a hidden
// browser, off the human's screen.
var webTool = block{
	"name":        "web",
	"description": "Read a web page or search the web in a hidden browser, off the human's screen, and get the page's text. Use it to look things up. It has none of the human's logins: for their accounts, mail or anything to change on a site, use their own browser on the screen.",
	"input_schema": block{
		"type": "object",
		"properties": block{
			"url":    block{"type": "string", "description": "page to read"},
			"search": block{"type": "string", "description": "words to search for, instead of url"},
			"offset": block{"type": "integer", "description": "alone: read on from this character of the last page; the text tells where it stopped"},
		},
	},
}

// web opens a page in a hidden Bare session and returns its text.
func web(ctx context.Context, cs Session, o Options, args map[string]any) ([]block, bool) {
	logCall(o.Log, "web", args)
	u, _ := args["url"].(string)
	if q, _ := args["search"].(string); q != "" {
		u = "https://html.duckduckgo.com/html/?q=" + url.QueryEscape(q)
	}
	off, _ := args["offset"].(float64)
	type step struct {
		name string
		args map[string]any
	}
	steps := []step{{"browser_read", map[string]any{"session": "agent-web", "offset": int(off), "max_chars": 12000}}}
	if u != "" {
		steps = append([]step{{"browser_open", map[string]any{"url": u, "session": "agent-web"}}}, steps...)
	} else if off == 0 {
		return []block{{"type": "text", "text": "web needs url, search or offset"}}, true
	}
	for _, step := range steps {
		res, err := cs.CallTool(ctx, &mcp.CallToolParams{Name: step.name, Arguments: step.args})
		if err != nil {
			if strings.Contains(err.Error(), "unknown tool") {
				return []block{{"type": "text", "text": "The hidden browser is still starting. Try again in a few seconds."}}, true
			}
			return []block{{"type": "text", "text": err.Error()}}, true
		}
		if text := resultText(res); res.IsError || step.name == "browser_read" {
			return []block{{"type": "text", "text": text}}, res.IsError
		}
	}
	return nil, true
}

// scheduleTool is the tool definition of schedule: timed jobs as systemd
// user timers.
var scheduleTool = block{
	"name":        "schedule",
	"description": "Run a task for the human later or again and again, as a systemd user timer that lasts across reboots: a shell command, or a task for you that runs with the overlay. Also list and remove the jobs.",
	"input_schema": block{
		"type": "object",
		"properties": block{
			"action":  block{"type": "string", "enum": []string{"add", "list", "remove"}},
			"name":    block{"type": "string", "description": "short job name, letters, digits and -"},
			"when":    block{"type": "string", "description": "systemd OnCalendar time, such as \"*-*-* 09:00\" (every day), \"Mon..Fri 18:30\" or \"2026-12-24 08:00\""},
			"command": block{"type": "string", "description": "shell command to run"},
			"task":    block{"type": "string", "description": "a task for you, instead of command, in the human's words"},
		},
		"required": []string{"action"},
	},
}

var jobName = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,40}$`)

// jobPrefix names the units. Not offstage-*: offstage reaps those units
// when no screen owns them.
const jobPrefix = "desktop-agent-job-"

// schedule adds, lists or removes timed jobs. Adding asks the human first.
func schedule(ctx context.Context, o Options, args map[string]any) ([]block, bool) {
	logCall(o.Log, "schedule", args)
	str := func(k string) string { s, _ := args[k].(string); return strings.TrimSpace(s) }
	out := func(text string, isErr bool) ([]block, bool) { return []block{{"type": "text", "text": text}}, isErr }
	run := func(a ...string) (string, error) {
		b, err := exec.CommandContext(ctx, "systemctl", append([]string{"--user"}, a...)...).CombinedOutput()
		return strings.TrimSpace(string(b)), err
	}
	if str("action") == "list" {
		s, _ := run("list-timers", "--all", "--no-pager", jobPrefix+"*")
		return out(s, false)
	}
	name := strings.ToLower(str("name"))
	if !jobName.MatchString(name) {
		return out("name must be letters, digits and -", true)
	}
	dir, _ := os.UserConfigDir()
	unit := filepath.Join(dir, "systemd", "user", jobPrefix+name)
	if str("action") == "remove" {
		run("disable", "--now", jobPrefix+name+".timer")
		os.Remove(unit + ".timer")
		os.Remove(unit + ".service")
		run("daemon-reload")
		return out("Removed "+name+".", false)
	}
	when, command, task := str("when"), str("command"), str("task")
	if when == "" || (command == "") == (task == "") {
		return out("add needs when, and command or task", true)
	}
	if s, err := exec.CommandContext(ctx, "systemd-analyze", "calendar", when).CombinedOutput(); err != nil {
		return out("bad time: "+strings.TrimSpace(string(s)), true)
	}
	what := command
	exe, _ := os.Executable()
	if task != "" {
		what = shellQuote(exe) + " agent -screen desktop -overlay " + shellQuote(task)
	}
	if o.Ask == nil || !o.Ask(fmt.Sprintf("Schedule %q at %s: %s", name, when, firstLine(command+task))) {
		return out("The human said no.", true)
	}
	var env strings.Builder
	for _, k := range []string{"ANTHROPIC_BASE_URL", "ANTHROPIC_API_KEY"} {
		if v := os.Getenv(k); v != "" && task != "" {
			fmt.Fprintf(&env, "Environment=%s=%s\n", k, v)
		}
	}
	service := fmt.Sprintf("[Unit]\nDescription=desktop agent job %s\n[Service]\nType=oneshot\n%sExecStart=/bin/bash -lc %s\n", name, env.String(), systemdQuote(what))
	timer := fmt.Sprintf("[Unit]\nDescription=desktop agent job %s\n[Timer]\nOnCalendar=%s\nPersistent=true\n[Install]\nWantedBy=timers.target\n", name, when)
	if err := os.MkdirAll(filepath.Dir(unit), 0o755); err != nil {
		return out(err.Error(), true)
	}
	if err := os.WriteFile(unit+".service", []byte(service), 0o600); err != nil {
		return out(err.Error(), true)
	}
	if err := os.WriteFile(unit+".timer", []byte(timer), 0o644); err != nil {
		return out(err.Error(), true)
	}
	run("daemon-reload")
	if s, err := run("enable", "--now", jobPrefix+name+".timer"); err != nil {
		return out(s, true)
	}
	next, _ := run("list-timers", "--no-pager", jobPrefix+name+".timer")
	return out("Scheduled.\n"+next, false)
}

func shellQuote(s string) string { return "'" + strings.ReplaceAll(s, "'", `'\''`) + "'" }

// systemdQuote quotes one ExecStart argument: systemd reads C-style
// escapes inside double quotes and expands % and $.
func systemdQuote(s string) string {
	r := strings.NewReplacer(`\`, `\\`, `"`, `\"`, "%", "%%", "$", "$$", "\n", " ")
	return `"` + r.Replace(s) + `"`
}
