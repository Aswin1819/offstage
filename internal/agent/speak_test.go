package agent

import (
	"io"
	"testing"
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
