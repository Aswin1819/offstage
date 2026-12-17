package agent

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

func TestHoldFocus(t *testing.T) {
	pinWait, pinPoll = 300*time.Millisecond, 10*time.Millisecond
	back := time.Now().Add(50 * time.Millisecond)
	o := Options{Log: io.Discard, Window: "0xa", OnTask: func(string) (bool, string) { return time.Now().After(back), "kitty: zsh" }}
	if err := holdFocus(context.Background(), o); err != nil {
		t.Fatalf("waited for the human to come back: %v", err)
	}
	o.OnTask = func(string) (bool, string) { return false, "kitty: zsh" }
	if err := holdFocus(context.Background(), o); err == nil || !strings.Contains(err.Error(), "kitty: zsh") {
		t.Fatalf("err = %v", err)
	}
}

func TestReadOnly(t *testing.T) {
	if !ReadOnly("Explain this error") || !ReadOnly("what does this button do?") || ReadOnly("open the terminal") || ReadOnly("whatsapp mom") {
		t.Fatal("ReadOnly is wrong")
	}
	got := readOnly([]block{{"name": "snapshot"}, {"name": "shell"}, {"name": "steps"}, {"name": "t3"}})
	if len(got) != 2 || got[1]["name"] != "t3" {
		t.Fatalf("tools %v", got)
	}
	if readOnlyRefusal("t3", map[string]any{"action": "send"}) == "" || readOnlyRefusal("t3", map[string]any{"action": "read"}) != "" {
		t.Fatal("t3 refusal is wrong")
	}
}
