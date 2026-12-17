package agent

import (
	"io"
	"strings"
	"testing"
)

func TestConfirm(t *testing.T) {
	for _, yes := range []bool{true, false} {
		o := Options{Log: io.Discard, Ask: func(string) bool { return yes }}
		got, _ := confirm(o, map[string]any{"question": "Send hi to Amit?"})
		if s := got[0]["text"].(string); strings.Contains(s, "yes") != yes {
			t.Fatalf("yes=%v: %q", yes, s)
		}
	}
	if got, _ := confirm(Options{Log: io.Discard}, map[string]any{"question": "q"}); !strings.Contains(got[0]["text"].(string), "no") {
		t.Fatal("no way to ask must mean no")
	}
}
