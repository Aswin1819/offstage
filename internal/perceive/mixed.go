package perceive

import (
	"context"
	"slices"
	"strings"
	"sync"
	"unicode"
)

// mixedSource reads the accessibility tree of a screen and adds the OCR
// words that the tree does not name. A Thunar icon view, a terminal or a
// canvas has no tree nodes for its labels, so the tree alone hides them.
type mixedSource struct {
	tree Source // CDP or AT-SPI
	ocr  *ocrSource
}

// NewMixed returns the tree source plus a sparse OCR source.
func NewMixed(tree Source, ocr *ocrSource) Source {
	ocr.sparse = true
	return &mixedSource{tree: tree, ocr: ocr}
}

func (s *mixedSource) Name() string { return s.tree.Name() + "+ocr" }

// Nodes reads the tree and the OCR at the same time. A failed OCR read
// leaves the tree nodes: the tree is the part an agent can act on.
func (s *mixedSource) Nodes(ctx context.Context) ([]Node, error) {
	var words []Node
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		words, _ = s.ocr.Nodes(ctx)
	}()
	nodes, err := s.tree.Nodes(ctx)
	wg.Wait()
	if err != nil {
		return nil, err
	}
	return append(nodes, uncovered(nodes, words)...), nil
}

// uncovered returns the OCR lines that the tree does not already show. A
// line is covered when each of its words is in the name or value of an
// interactive node whose box overlaps the line. Only interactive nodes
// count: the default snapshot drops the others (an AT-SPI table cell), and
// its label must not vanish with it.
func uncovered(tree, words []Node) []Node {
	var near []Node
	var out []Node
	for _, w := range words {
		near = near[:0]
		for _, n := range tree {
			if Interactive(n.Role) && !n.Offscreen && n.W > 0 && n.H > 0 && overlaps(w, n) {
				near = append(near, n)
			}
		}
		covered := true
		for _, word := range strings.Fields(w.Name) {
			word = fold(word)
			if word != "" && !slices.ContainsFunc(near, func(n Node) bool {
				return strings.Contains(fold(n.Name), word) || strings.Contains(fold(n.Value), word)
			}) {
				covered = false
				break
			}
		}
		if !covered {
			out = append(out, w)
		}
	}
	return out
}

// overlaps reports whether the boxes of a and b intersect.
func overlaps(a, b Node) bool {
	return iabs(a.X-b.X)*2 < a.W+b.W && iabs(a.Y-b.Y)*2 < a.H+b.H
}

// fold keeps the lower-case letters and digits of s.
func fold(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			b.WriteRune(r)
		}
	}
	return b.String()
}

func (s *mixedSource) Reveal(ctx context.Context, key string) (Node, error) {
	if isOCRKey(key) {
		return s.ocr.Reveal(ctx, key)
	}
	return s.tree.Reveal(ctx, key)
}

func (s *mixedSource) Press(ctx context.Context, key string) error {
	if isOCRKey(key) {
		return s.ocr.Press(ctx, key)
	}
	return s.tree.Press(ctx, key)
}

// HitTest passes a tree node to a tree that can hit-test (CDP).
func (s *mixedSource) HitTest(ctx context.Context, key string) error {
	if h, ok := s.tree.(hitTester); ok && !isOCRKey(key) {
		return h.HitTest(ctx, key)
	}
	return nil
}

func (s *mixedSource) Close() error {
	err := s.tree.Close()
	if e := s.ocr.Close(); err == nil {
		err = e
	}
	return err
}

func isOCRKey(key string) bool { return strings.HasPrefix(key, "ocr:") }
