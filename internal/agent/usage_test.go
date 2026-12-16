package agent

import (
	"path/filepath"
	"testing"
	"time"
)

func TestUsageAddsUpEachDay(t *testing.T) {
	path := filepath.Join(t.TempDir(), "usage.json")
	day := time.Date(2026, 12, 16, 9, 0, 0, 0, time.Local)
	AddUsage(path, Stats{InputTokens: 1000, OutputTokens: 50}, day)
	u, err := AddUsage(path, Stats{InputTokens: 500, OutputTokens: 10}, day.Add(time.Hour))
	if err != nil || u != (Usage{Tasks: 2, Input: 1500, Output: 60}) {
		t.Fatalf("same day: %+v %v", u, err)
	}
	if u, _ := AddUsage(path, Stats{InputTokens: 7}, day.AddDate(0, 0, 1)); u != (Usage{Tasks: 1, Input: 7}) {
		t.Fatalf("next day: %+v", u)
	}
	if u, _ := AddUsage(path, Stats{}, day.AddDate(0, 0, 40)); u.Tasks != 1 {
		t.Fatalf("day 40: %+v", u)
	}
	if n := len(loadUsage(path)); n > 31 {
		t.Fatalf("kept %d days", n)
	}
}
