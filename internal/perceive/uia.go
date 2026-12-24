package perceive

import (
	"context"
	"errors"
	"strings"

	"github.com/hexadecimil/offstage/internal/registry"
	"github.com/hexadecimil/offstage/internal/screen"
	"github.com/hexadecimil/offstage/internal/winapps"
)

// uiaSource reads the windows of a windows-apps screen through UI
// Automation. Its coordinates are pixels of each window's capture, and its
// actions use UIA patterns, never the pointer: the windows wait behind the
// human's windows.
type uiaSource struct{ hwnds []uint64 }

// actor is a Source that runs every op itself instead of pointer input.
type actor interface {
	Do(ctx context.Context, key string, op ActOp) error
}

// Test seams.
var (
	uiaTree = winapps.Tree
	uiaDo   = winapps.Do
)

func newUIA(rec *registry.Screen) Source { return &uiaSource{hwnds: rec.Windows} }

func (s *uiaSource) Name() string { return "uia" }

func (s *uiaSource) Nodes(ctx context.Context) ([]Node, error) {
	if len(s.hwnds) == 0 {
		return nil, screen.Errf(screen.CodeNoSource, "launch an app with app_launch", "the screen has no window")
	}
	raw, _, err := uiaTree(ctx, s.hwnds)
	if err != nil {
		return nil, err
	}
	out := make([]Node, 0, len(raw))
	for _, r := range raw {
		n := Node{Key: "uia:" + r.Key, Role: r.Role, Name: r.Name, Value: r.Value, Range: r.Range, Desc: r.Desc,
			States: r.States, X: r.X, Y: r.Y, W: r.W, H: r.H}
		if r.Parent != "" {
			n.Parent = "uia:" + r.Parent
		}
		out = append(out, n)
	}
	return out, nil
}

// Reveal returns the node as it is now: UIA acts without scrolling it into view.
func (s *uiaSource) Reveal(ctx context.Context, key string) (Node, error) {
	nodes, err := s.Nodes(ctx)
	if err != nil {
		return Node{}, err
	}
	for _, n := range nodes {
		if n.Key == key {
			return n, nil
		}
	}
	return Node{}, screen.Errf(screen.CodeStaleRef, "take a new snapshot", "the element is gone")
}

func (s *uiaSource) Press(ctx context.Context, key string) error {
	return s.Do(ctx, key, ActOp{Op: "click"})
}

// Do runs op through the helper. key and hover need the pointer or the
// keyboard focus, which would take the human's foreground.
func (s *uiaSource) Do(ctx context.Context, key string, op ActOp) error {
	if op.Op == "key" || op.Op == "hover" {
		return screen.Errf(screen.CodeUnsupported, "use click, double_click, type or scroll",
			"%s is not available on a windows-apps screen: it needs the human's keyboard focus or pointer", op.Op)
	}
	if op.Op == "fill" {
		return screen.Errf(screen.CodeUnsupported, "use type, which appends to the text",
			"fill is not available on a windows-apps screen")
	}
	if key == "" {
		return screen.Errf(screen.CodeUnsupported, "pass the ref or the locator of the field",
			"%s without an element is not available on a windows-apps screen", op.Op)
	}
	_, err := uiaDo(ctx, strings.TrimPrefix(key, "uia:"), op.Op, op.Text, direction(op))
	var u *winapps.UnsupportedError
	if errors.As(err, &u) {
		return screen.Errf(screen.CodeUnsupported, "try another op, or another element", "%s", u.Msg)
	}
	if err != nil && strings.HasPrefix(err.Error(), "stale key") {
		return screen.Errf(screen.CodeStaleRef, "take a new snapshot", "%v", err)
	}
	return err
}

func (s *uiaSource) Close() error { return nil }
