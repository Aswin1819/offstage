package agent

import (
	"context"
	"io"
	"strings"
	"testing"
	"time"
)

func TestSpeak(t *testing.T) {
	sayBin = "sleep"
	defer func() { sayBin = "offstage-say" }()
	o := Options{Log: io.Discard}
	if _, isErr := speak(o, map[string]any{"text": "5"}); isErr {
		t.Fatal("speak failed")
	}
	first := voice.cmd
	speak(o, map[string]any{"text": "5"}) // the new speech stops the first
	if voice.cmd == first {
		t.Error("the second speech did not replace the first")
	}
	StopSpeech()
	if voice.cmd != nil {
		t.Error("StopSpeech kept the speech")
	}
}

func TestConfirm(t *testing.T) {
	sayBin = "true"
	defer func() { sayBin = "offstage-say" }()
	calls := 0
	o := Options{Log: io.Discard, More: func() []string {
		calls++
		if calls == 3 {
			return []string{"yes send it"}
		}
		return nil
	}}
	got, _ := confirm(context.Background(), o, map[string]any{"question": "Send hi to Aswin?"})
	if !strings.Contains(got[0]["text"].(string), "yes send it") {
		t.Fatalf("confirm = %v", got)
	}
	confirmWait = 300 * time.Millisecond
	defer func() { confirmWait = 45 * time.Second }()
	o.More = func() []string { return nil }
	got, _ = confirm(context.Background(), o, map[string]any{"question": "Send?"})
	if !strings.Contains(got[0]["text"].(string), "Do not send") {
		t.Fatalf("timeout = %v", got)
	}
}
