package cli

import (
	"context"
	"strings"
	"testing"
	"time"
)

func TestWatchCount(t *testing.T) {
	words := []string{"build", "done"}
	if n := count("$ echo BUILD DONE\nBUILD DONE", words); n != 2 {
		t.Fatalf("count = %d, want 2", n)
	}
	if n := count("build only", words); n != 0 {
		t.Fatalf("count = %d, want 0", n)
	}
}

func TestWatchCalls(t *testing.T) {
	w := newWatcher(make(chan string, 1), nil, nil)
	if _, err := w.call(map[string]any{"words": " "}); err == nil {
		t.Fatal("no words: want an error")
	}
	got, err := w.call(map[string]any{"words": "Zz9 nothing", "window": "no-such-window", "minutes": 1.0})
	if err != nil || !strings.Contains(got, "watch 1") {
		t.Fatalf("add = %q, %v", got, err)
	}
	if l := w.list(); !strings.Contains(l, "watch 1: zz9 nothing") {
		t.Fatalf("list = %q", l)
	}
	if s, _ := w.call(map[string]any{"action": "stop"}); s != "Stopped 1 watches." {
		t.Fatalf("stop = %q", s)
	}
	if l := w.list(); l != "No watches run." {
		t.Fatalf("list after stop = %q", l)
	}
}

// TestWatchOCRGap checks that the checks between OCR reads use the last
// OCR text, so that the words do not seem to go and come back.
func TestWatchOCRGap(t *testing.T) {
	if _, ok := watchWindow("watchtest"); !ok {
		t.Skip("needs a kitty window of class watchtest")
	}
	reads := 0
	got := make(chan string, 1)
	w := newWatcher(make(chan string, 1), func(s string) { got <- s }, func(context.Context, string) string { reads++; return "Loading" })
	w.every = 50 * time.Millisecond
	w.call(map[string]any{"words": "Loading", "gone": true, "window": "watchtest", "minutes": 1.0})
	select {
	case s := <-got:
		t.Fatalf("said %q while the OCR text still shows the words", s)
	case <-time.After(400 * time.Millisecond):
	}
	w.stop(0)
}
