package perceive

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/hexadecimil/offstage/internal/screen"
)

func fillOn(t *testing.T, n Node, text string) (string, error) {
	t.Helper()
	fastTiming(t)
	src := &fakeSource{name: "cdp", reads: [][]Node{{n}}}
	tb := NewTable()
	tb.Assign([]Node{n})
	in := &fakeInput{}
	_, err := act(context.Background(), in, src, tb, ActOp{Ref: "e1", Op: "fill", Text: text})
	return strings.Join(in.calls, "|"), err
}

func TestFillReplacesTheText(t *testing.T) {
	field := Node{Key: "k1", Role: "textbox", Name: "Name", Value: "old", X: 5, Y: 6, States: []string{"focused"}}
	if got, err := fillOn(t, field, "new"); err != nil || got != "move 5,6|click 5,6 x1|keys ctrl+a|type new" {
		t.Errorf("fill: %q %v", got, err)
	}
	if got, err := fillOn(t, field, ""); err != nil || got != "move 5,6|click 5,6 x1|keys ctrl+a|keys BackSpace" {
		t.Errorf("fill with no text: %q %v", got, err)
	}
}

// Select all plus typing must never reach something else than the field.
func TestFillRefuses(t *testing.T) {
	for name, n := range map[string]Node{
		"button":   {Key: "k1", Role: "button", Name: "Go", States: []string{"focused"}},
		"ocr text": {Key: "ocr:0", Role: "text", Name: "Go"},
		"readonly": {Key: "k1", Role: "textbox", Name: "Id", States: []string{"focused", "readonly"}},
		"disabled": {Key: "k1", Role: "textbox", Name: "Id", States: []string{"disabled"}},
	} {
		fastTiming(t)
		src := &fakeSource{name: "cdp", reads: [][]Node{{n}}}
		tb := NewTable()
		nodes := []Node{n}
		tb.Assign(nodes)
		in := &fakeInput{}
		_, err := act(context.Background(), in, src, tb, ActOp{Ref: nodes[0].Ref, Op: "fill", Text: "x"})
		var se *screen.Error
		if !errors.As(err, &se) || se.Code != screen.CodeUnsupported || len(in.calls) != 0 {
			t.Errorf("%s: err %v, input %v", name, err, in.calls)
		}
	}
	// A field that never takes the focus gets clicks only.
	got, err := fillOn(t, Node{Key: "k1", Role: "textbox", Name: "Name", X: 5, Y: 6}, "new")
	if err == nil || strings.Contains(got, "keys") || strings.Contains(got, "type") {
		t.Errorf("unfocused field: %q %v", got, err)
	}
}
