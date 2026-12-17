package agent

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

// Alert is one check that an alerts channel reports as broken.
type Alert struct {
	Name  string    `json:"name"`
	Since time.Time `json:"since"`
	Fix   string    `json:"fix"`
}

const triagePrompt = `You read the text of a chat channel where a bot posts monitoring alerts. List each check whose latest post says it fails, and that no later post reports as fixed, recovered or resolved. Leave out checks that are fixed.
Answer with only a JSON array, no other text: [{"name": "short name of the check", "since": "time of the first post of the current failure, RFC 3339 with the time zone of now", "fix": "one sentence: the most likely fix"}]. Answer [] when nothing is broken.`

// Triage asks the model which alerts on the page are still broken.
func Triage(ctx context.Context, o Options, page string, now time.Time) ([]Alert, error) {
	model := o.Model
	extra := map[string]any(nil)
	if m, ok := models[o.Model]; ok {
		model, extra = m.id, m.extra
	}
	if len(page) > 30000 { // the newest posts are at the end
		page = page[len(page)-30000:]
	}
	msg := fmt.Sprintf("Now: %s (%s).\nChannel text:\n%s", now.Format(time.RFC3339), now.Format("Monday"), page)
	r, err := post(ctx, o, model, extra, triagePrompt, []block{}, []block{{"role": "user", "content": []block{{"type": "text", "text": msg}}}})
	if err != nil {
		return nil, err
	}
	var text string
	for _, b := range r.Content {
		if b["type"] == "text" {
			text += fmt.Sprint(b["text"])
		}
	}
	text = strings.TrimSpace(text)
	if i, j := strings.Index(text, "["), strings.LastIndex(text, "]"); i >= 0 && j > i {
		text = text[i : j+1]
	}
	var alerts []Alert
	if err := json.Unmarshal([]byte(text), &alerts); err != nil {
		return nil, fmt.Errorf("triage answer is not a JSON list: %s", firstLine(text))
	}
	return alerts, nil
}
