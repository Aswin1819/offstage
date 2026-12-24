package perceive

import (
	"context"
	"fmt"
	"strings"

	"github.com/hexadecimil/offstage/internal/registry"
	"github.com/hexadecimil/offstage/internal/screen"
	"github.com/hexadecimil/offstage/internal/setup"
)

// Source reads the nodes of one screen.
type Source interface {
	Name() string // "cdp", "atspi", "ocr", "uia", or "cdp+ocr" / "atspi+ocr" (mixed)
	// Nodes returns every node in document order, unfiltered.
	Nodes(ctx context.Context) ([]Node, error)
	// Reveal scrolls the node into view and returns it with fresh coordinates.
	Reveal(ctx context.Context, key string) (Node, error)
	// Press activates the node without the pointer. Only AT-SPI implements it.
	Press(ctx context.Context, key string) error
	Close() error
}

// hitTester is a Source that can tell whether another element covers a
// node. Act calls it before pointer input. Only CDP implements it.
type hitTester interface {
	// HitTest returns CodeRefOccluded when the node's centre hits another element.
	HitTest(ctx context.Context, key string) error
}

// treeReader is a Source that can read its nodes without their positions,
// which costs less. The loops that only wait for a change use it.
type treeReader interface {
	// Tree returns the nodes that Nodes returns, with no centre and no size.
	Tree(ctx context.Context) ([]Node, error)
}

// placer is a Source that can place one node without a read of the tree.
type placer interface {
	// Place returns n with a fresh centre and size, or an error when n has no box now.
	Place(ctx context.Context, n Node) (Node, error)
}

// treeOf returns the cheapest read of src that DiffNodes can compare, and
// whether its nodes lack positions.
func treeOf(src Source) (read func(context.Context) ([]Node, error), bare bool) {
	if t, ok := src.(treeReader); ok {
		return t.Tree, true
	}
	return src.Nodes, false
}

// The probes of Choose, replaced in tests so that no test dials a real bus.
var (
	ocrOK    = setup.HasEnglishOCR
	hasApps  = HasApps
	newCDP   = NewCDP
	newATSPI = NewATSPI
	newOCR   = NewOCR
	ownsPort = screen.OwnsPort
)

// shotOf returns the capture function of the screen that cl is connected to.
func shotOf(cl screen.Surface) func(screen.ShotOptions) (*screen.ShotResult, error) {
	return func(o screen.ShotOptions) (*screen.ShotResult, error) { return screen.Shot(cl, o) }
}

// foreignPortHint answers a DevTools port that another program took over.
const foreignPortHint = "the DevTools port no longer belongs to this screen; relaunch the app with debug=true"

const noSourceHint = "launch the app with debug=true, or run offstage setup for OCR"

// Choose picks the source. want is "auto", "cdp", "atspi", "ocr", "mixed" or "uia".
// mixed is the auto tree (CDP or AT-SPI) plus the OCR words it does not
// name, or OCR alone when the screen has no tree.
// A windows-apps screen always reads through uia.
// auto tries CDP when rec.DebugPort > 0, the process recorded as its
// owner still listens on it and it answers, then AT-SPI when
// HasApps, then OCR when Tesseract has English data. It returns CodeNoSource otherwise.
func Choose(ctx context.Context, rec *registry.Screen, cl screen.Surface, want string) (Source, error) {
	if rec.Kind == screen.KindApps {
		if want != "auto" && want != "uia" {
			return nil, fmt.Errorf("a windows-apps screen reads through uia, not %s", want)
		}
		return newUIA(rec), nil
	}
	switch want {
	case "cdp":
		if rec.DebugPort == 0 {
			return nil, screen.Errf(screen.CodeNoSource, "launch the app with debug=true", "screen %s has no DevTools port", rec.Name)
		}
		if !ownsPort(rec) {
			return nil, screen.Errf(screen.CodeCDP, foreignPortHint, "the process that opened 127.0.0.1:%d for screen %s no longer listens on it", rec.DebugPort, rec.Name)
		}
		return cdpFor(ctx, rec)
	case "atspi":
		return newATSPI(ctx, rec.Name, rec.Width, rec.Height)
	case "ocr":
		if !ocrOK() {
			return nil, screen.Errf(screen.CodeNoSource, "run offstage setup", "Tesseract has no English OCR data")
		}
		return newOCR(shotOf(cl)), nil
	case "mixed", "atspi+ocr", "cdp+ocr":
		// the table stores the name of the source that read it ("atspi+ocr"),
		// so act reads the same tree again
		if !ocrOK() {
			return nil, screen.Errf(screen.CodeNoSource, "run offstage setup", "Tesseract has no English OCR data")
		}
		base, _ := strings.CutSuffix(want, "+ocr")
		if base == "mixed" {
			base = "auto"
		}
		tree, err := Choose(ctx, rec, cl, base)
		if err != nil {
			return nil, err
		}
		if tree.Name() == "ocr" {
			return tree, nil
		}
		return NewMixed(tree, &ocrSource{shot: shotOf(cl)}), nil
	case "auto":
		cdpNote := ""
		if rec.DebugPort > 0 && !ownsPort(rec) {
			// another screen's app or the human's Chrome may hold the port now
			cdpNote = " (CDP: " + foreignPortHint + ")"
		} else if rec.DebugPort > 0 {
			src, err := cdpFor(ctx, rec)
			if err == nil {
				return src, nil
			}
			if ctx.Err() != nil {
				return nil, ctx.Err()
			}
			cdpNote = fmt.Sprintf(" (CDP: %v)", err) // a closed DevTools port falls through to AT-SPI and OCR
		}
		if hasApps(ctx, rec.Name) {
			if src, err := newATSPI(ctx, rec.Name, rec.Width, rec.Height); err == nil {
				return src, nil
			}
		}
		if ocrOK() {
			return newOCR(shotOf(cl)), nil
		}
		return nil, screen.Errf(screen.CodeNoSource, noSourceHint, "screen %s has no DevTools answer, no AT-SPI application and no OCR data%s", rec.Name, cdpNote)
	}
	return nil, fmt.Errorf("unknown source %q (auto, cdp, atspi, ocr, mixed)", want)
}

// cdpFor dials the screen's DevTools port and gives the source the page
// origin that devtools_emulate recorded.
func cdpFor(ctx context.Context, rec *registry.Screen) (Source, error) {
	src, err := newCDP(ctx, rec.DebugPort)
	if c, ok := src.(*cdpSource); ok {
		c.emulated = rec.EmulatedOrigin
	}
	return src, err
}
