package agent

import (
	"context"
	"regexp"
	"strings"
	"time"
)

// captchaName matches the name of a human check widget as the text view
// quotes it. Only a whole quoted name counts: a chat or a doc that only
// talks about CAPTCHAs must not pause the agent.
var captchaName = regexp.MustCompile(`(?i)"(i'?m not a robot|i am not a robot|recaptcha|verify you are human[^"]*|verify you're human[^"]*|[^"]*(hcaptcha|cloudflare) security challenge[^"]*|recaptcha challenge[^"]*|press (and|&) hold[^"]*)"`)

// noScreen names the tools whose result is not the screen.
var noScreen = map[string]bool{"web": true, "shell": true, "schedule": true, "remember": true, "recall": true, "watch_for": true, "t3": true, "inbox": true, "system": true,
	"confirm": true, "show": true, "clipboard": true, "forget": true}

// captchaWait is the longest time the agent waits for the human to clear a check.
var captchaWait, captchaPoll = 3 * time.Minute, 3 * time.Second

// hasCaptcha reports whether a screen view shows a human check. A tab
// switch reports the tab list before "Screen now:", so only the view counts.
func hasCaptcha(view string) bool {
	if i := strings.Index(view, "Screen now:"); i >= 0 {
		view = view[i:]
	}
	return captchaName.MatchString(view)
}

// captchaHandoff runs when a tool result shows a human check. The agent
// never solves or clicks it: it tells the human, waits until the check is
// gone, and returns a note for the model.
func captchaHandoff(ctx context.Context, cs Session, o Options, tool string, content []block) []block {
	if o.Overlay == nil || noScreen[tool] {
		return content
	}
	var text strings.Builder
	for _, c := range content {
		if s, ok := c["text"].(string); ok {
			text.WriteString(s)
		}
	}
	if (tool == "tabs" && !strings.Contains(text.String(), "Screen now:")) || !hasCaptcha(text.String()) {
		return content
	}
	const ask = "A human check is on the screen. Please clear it, and I go on."
	o.Overlay.Say(ask)
	logCall(o.Log, "captcha", map[string]any{"wait": captchaWait.String()})
	end := time.Now().Add(captchaWait)
	for time.Now().Before(end) {
		select {
		case <-ctx.Done():
			return content
		case <-time.After(captchaPoll):
		}
		view, err := look(ctx, cs, o)
		if err == nil && !hasCaptcha(view) {
			o.Overlay.Say("Thanks, going on.")
			return []block{{"type": "text", "text": "A human check (CAPTCHA) was on the screen. The human cleared it. Never click or solve such a check yourself.\nScreen now:\n" + view}}
		}
	}
	return append(content, block{"type": "text", "text": "A human check (CAPTCHA) is on the screen, and the human did not clear it in time. Do not click or solve it. Stop, and tell the human what is left to do."})
}
