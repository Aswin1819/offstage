package agent

import (
	"encoding/json"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// Usage is the model use of one day.
type Usage struct {
	Tasks  int `json:"tasks"`
	Input  int `json:"input_tokens"`
	Output int `json:"output_tokens"`
}

// DefaultUsagePath is $XDG_STATE_HOME/offstage/agent-usage.json, next to
// the memory file.
func DefaultUsagePath() string {
	return filepath.Join(filepath.Dir(DefaultMemoryPath()), "agent-usage.json")
}

func loadUsage(path string) map[string]Usage {
	days := map[string]Usage{}
	if b, err := os.ReadFile(path); err == nil {
		_ = json.Unmarshal(b, &days) // a broken file starts again
	}
	return days
}

// AddUsage adds one task to the day of now, keeps the last 31 days and
// returns the day's total.
func AddUsage(path string, st Stats, now time.Time) (Usage, error) {
	days := loadUsage(path)
	key := now.Format(time.DateOnly)
	u := days[key]
	u.Tasks++
	u.Input += st.InputTokens
	u.Output += st.OutputTokens
	days[key] = u
	keys := make([]string, 0, len(days))
	for k := range days {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	for _, k := range keys[:max(0, len(keys)-31)] {
		delete(days, k)
	}
	b, _ := json.MarshalIndent(days, "", "  ")
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return u, err
	}
	return u, os.WriteFile(path, b, 0o600)
}
