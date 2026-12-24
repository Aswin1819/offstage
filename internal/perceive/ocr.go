package perceive

import (
	"bytes"
	"cmp"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"github.com/hexadecimil/offstage/internal/screen"
)

const ocrHint = "run offstage setup"

// ocrMinConf is the confidence below which a word is dropped as noise.
const ocrMinConf = 60

// sparseMinConf is ocrMinConf for the sparse read of the mixed source. Short
// UI labels (a folder name under an icon) often score below 60.
const sparseMinConf = 30

// ocrSource reads the text of a screen with tesseract. It is the fallback for
// applications with no accessibility tree.
type ocrSource struct {
	shot func(screen.ShotOptions) (*screen.ShotResult, error)
	// sparse reads scattered labels instead of text blocks (mixed source):
	// Tesseract page mode 11, a second pass on the inverted image for light
	// text on a dark or selected background, and one node per label.
	sparse bool
	mu     sync.Mutex
	nodes  map[string]Node // last Nodes result, by Key
}

// NewOCR returns the OCR source that reads the images of shot: a screen
// capture, or a desktop capture that carries its logical origin.
func NewOCR(shot func(screen.ShotOptions) (*screen.ShotResult, error)) Source {
	return &ocrSource{shot: shot}
}

func (s *ocrSource) Name() string { return "ocr" }

func (s *ocrSource) Nodes(ctx context.Context) ([]Node, error) {
	nodes, err := s.read(ctx)
	s.store(nodes) // a failure clears the cache: old keys become stale
	return nodes, err
}

func (s *ocrSource) read(ctx context.Context) ([]Node, error) {
	if !ocrInstalled() {
		return nil, screen.Errf(screen.CodeNoSource, ocrHint, "tesseract is not installed")
	}
	// Full size and PNG only: a downscaled or JPEG image reads worse, and
	// the node coordinates must be screen pixels.
	shot, err := s.shot(screen.ShotOptions{Scale: 1, Format: "png", MaxSide: 1 << 20, MaxBytes: 1 << 30})
	if err != nil {
		return nil, err
	}
	nodes, err := frames.read(ctx, shot.Data, s.sparse)
	if err != nil {
		return nil, err
	}
	scaleNodes(nodes, shot.Scale)
	if shot.Origin != nil { // capture pixels to global logical pixels
		for i := range nodes {
			nodes[i].X = shot.Origin[0] + int(float64(nodes[i].X)*shot.LogicalPerPixel+0.5)
			nodes[i].Y = shot.Origin[1] + int(float64(nodes[i].Y)*shot.LogicalPerPixel+0.5)
			nodes[i].W = int(float64(nodes[i].W)*shot.LogicalPerPixel + 0.5)
			nodes[i].H = int(float64(nodes[i].H)*shot.LogicalPerPixel + 0.5)
		}
	}
	return nodes, nil
}

// The Tesseract calls, replaced in tests.
var (
	ocrInstalled = func() bool { _, err := exec.LookPath("tesseract"); return err == nil }
	runOCR       = tesseract
)

// frameKey names one read of one frame: the same pixels in the same page mode
// always give the same text.
type frameKey struct {
	png    [sha256.Size]byte
	sparse bool
}

type frameRead struct {
	key   frameKey
	nodes []Node // in image pixels
}

// frameCache keeps the text of the last frames that Tesseract read. act and
// expect read the screen several times until it settles, and most of those
// frames are the same: a hash takes about a millisecond, a read several
// hundred. It outlives a source, because each tool call opens a new one.
type frameCache struct {
	mu    sync.Mutex
	reads []frameRead // least recently used first
}

// maxFrames covers the two frames of a blinking caret on a few screens.
const maxFrames = 8

var frames frameCache

func (c *frameCache) read(ctx context.Context, data []byte, sparse bool) ([]Node, error) {
	key := frameKey{sha256.Sum256(data), sparse}
	c.mu.Lock()
	if i := slices.IndexFunc(c.reads, func(r frameRead) bool { return r.key == key }); i >= 0 {
		hit := c.reads[i]
		c.reads = append(slices.Delete(c.reads, i, i+1), hit)
		c.mu.Unlock()
		return slices.Clone(hit.nodes), nil // the caller scales them in place
	}
	c.mu.Unlock()
	var nodes []Node
	var err error
	if sparse {
		nodes, err = sparseRead(ctx, data)
	} else {
		var out []byte
		if out, err = runOCR(ctx, data); err == nil {
			nodes = parseTSV(out)
		}
	}
	if err != nil {
		return nil, err // never cached: the next read can succeed
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if len(c.reads) >= maxFrames {
		c.reads = slices.Delete(c.reads, 0, 1)
	}
	c.reads = append(c.reads, frameRead{key, slices.Clone(nodes)})
	return nodes, nil
}

// tesseract reads png and returns the TSV. args go before "tsv".
func tesseract(ctx context.Context, png []byte, args ...string) ([]byte, error) {
	cmd := exec.CommandContext(ctx, "tesseract", append(append([]string{"-", "-", "-l", "eng"}, args...), "tsv")...)
	cmd.Stdin = bytes.NewReader(png)
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if crashedAfterOutput(err, out) {
		err = nil
	}
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		// ponytail: every tesseract failure is reported as no_source; the
		// usual one is the missing eng data, and stderr says which.
		return nil, screen.Errf(screen.CodeNoSource, ocrHint, "tesseract: %v: %s", err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// sparseRead reads data and its inverted image at the same time, in page
// mode 11. The inverted read adds the labels that the first one missed.
func sparseRead(ctx context.Context, data []byte) ([]Node, error) {
	inv, err := invertPNG(data)
	if err != nil {
		return nil, err
	}
	var invOut []byte
	var invErr error
	done := make(chan struct{})
	go func() {
		defer close(done)
		invOut, invErr = runOCR(ctx, inv, "--psm", "11")
	}()
	out, err := runOCR(ctx, data, "--psm", "11")
	<-done
	if err != nil {
		return nil, err
	}
	nodes := parseWords(out, sparseMinConf, true)
	if invErr == nil {
		nodes = mergeWords(nodes, parseWords(invOut, sparseMinConf, true))
	}
	// reading order: rows of 10 px, then left to right
	slices.SortStableFunc(nodes, func(a, b Node) int {
		if c := cmp.Compare(a.Y/10, b.Y/10); c != 0 {
			return c
		}
		return cmp.Compare(a.X, b.X)
	})
	for i := range nodes {
		nodes[i].Key = fmt.Sprintf("ocr:%d", i)
	}
	return nodes, nil
}

// invertPNG returns the PNG with its colours inverted.
func invertPNG(data []byte) ([]byte, error) {
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("decode the capture: %w", err)
	}
	b := img.Bounds()
	out := image.NewNRGBA(b)
	if src, ok := opaquePix(img); ok {
		for i := 0; i+3 < len(src); i += 4 {
			out.Pix[i], out.Pix[i+1], out.Pix[i+2], out.Pix[i+3] = 255-src[i], 255-src[i+1], 255-src[i+2], 255
		}
		return encodeRaw(out)
	}
	for y := b.Min.Y; y < b.Max.Y; y++ {
		for x := b.Min.X; x < b.Max.X; x++ {
			c := color.NRGBAModel.Convert(img.At(x, y)).(color.NRGBA)
			out.SetNRGBA(x, y, color.NRGBA{255 - c.R, 255 - c.G, 255 - c.B, c.A})
		}
	}
	return encodeRaw(out)
}

// opaquePix returns the pixels of a decoded capture when each is 4 bytes,
// tightly packed and opaque, so that they need no colour conversion.
func opaquePix(img image.Image) ([]byte, bool) {
	switch m := img.(type) {
	case *image.RGBA:
		return m.Pix, m.Stride == 4*m.Rect.Dx() && m.Opaque()
	case *image.NRGBA:
		return m.Pix, m.Stride == 4*m.Rect.Dx() && m.Opaque()
	}
	return nil, false
}

func encodeRaw(img image.Image) ([]byte, error) {
	var buf bytes.Buffer
	if err := (&png.Encoder{CompressionLevel: png.NoCompression}).Encode(&buf, img); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

// mergeWords adds to base the nodes of extra whose box overlaps no base box.
func mergeWords(base, extra []Node) []Node {
	out := base
	for _, e := range extra {
		hit := false
		for _, n := range base {
			if iabs(e.X-n.X)*2 < e.W+n.W && iabs(e.Y-n.Y)*2 < e.H+n.H {
				hit = true
				break
			}
		}
		if !hit {
			out = append(out, e)
		}
	}
	return out
}

func iabs(v int) int {
	if v < 0 {
		return -v
	}
	return v
}

// crashedAfterOutput reports a tesseract killed by a signal after it wrote
// its TSV. openSUSE's tesseract-ocr 5.5.3-2.1 frees uninitialized pointers
// in TessBaseAPI::End, after the output is written.
// ponytail: trusts that the crash comes after the last row; a crash that
// cut the output short loses the rows after it.
func crashedAfterOutput(err error, out []byte) bool {
	var ee *exec.ExitError
	if !errors.As(err, &ee) || !bytes.HasPrefix(out, []byte("level\tpage_num")) {
		return false
	}
	ws, ok := ee.Sys().(syscall.WaitStatus)
	return ok && ws.Signaled()
}

// store replaces the cache that Reveal reads.
func (s *ocrSource) store(nodes []Node) {
	m := make(map[string]Node, len(nodes))
	for _, n := range nodes {
		m[n.Key] = n
	}
	s.mu.Lock()
	s.nodes = m
	s.mu.Unlock()
}

// scaleNodes turns image pixels into screen pixels when the capture was
// downscaled by scale.
func scaleNodes(nodes []Node, scale float64) {
	if scale <= 0 || scale == 1 {
		return
	}
	for i := range nodes {
		nodes[i].X = int(float64(nodes[i].X)/scale + 0.5)
		nodes[i].Y = int(float64(nodes[i].Y)/scale + 0.5)
		nodes[i].W = int(float64(nodes[i].W)/scale + 0.5)
		nodes[i].H = int(float64(nodes[i].H)/scale + 0.5)
	}
}

// Reveal returns the node unchanged: OCR only sees what is on screen.
func (s *ocrSource) Reveal(_ context.Context, key string) (Node, error) {
	s.mu.Lock()
	n, ok := s.nodes[key]
	s.mu.Unlock()
	if !ok {
		return Node{}, screen.Errf(screen.CodeStaleRef, "take a new snapshot", "no OCR node %q", key)
	}
	return n, nil
}

func (s *ocrSource) Press(context.Context, string) error {
	return screen.Errf(screen.CodeUnsupported, "click the node with the pointer", "OCR has no press without the pointer")
}

func (s *ocrSource) Close() error { return nil }

// parseTSV turns tesseract TSV into one node per line, in reading order.
// Words of one (block_num, par_num, line_num) with a confidence of at least
// ocrMinConf are joined with spaces; the node sits at the centre of the
// union of their boxes.
func parseTSV(tsv []byte) []Node { return parseWords(tsv, ocrMinConf, false) }

// parseWords is parseTSV with a confidence floor. With split, a line also
// breaks where the gap to the next word is wider than 1.5 times the word
// height: two icon labels on one row become two nodes.
func parseWords(tsv []byte, minConf float64, split bool) []Node {
	type line struct {
		words                  []string
		left, top, right, bott int
	}
	var order []string
	lines := map[string]*line{}
	part := map[string]int{} // line id -> current split part
	for _, row := range strings.Split(string(tsv), "\n") {
		f := strings.Split(strings.TrimRight(row, "\r"), "\t")
		if len(f) < 12 || f[0] != "5" {
			continue // header, non-word level, or short row
		}
		text := strings.TrimSpace(f[11])
		conf, err := strconv.ParseFloat(f[10], 64)
		if text == "" || err != nil || conf < minConf {
			continue
		}
		// a split read sees icons as "@", "&" or a lone "7": drop a word
		// with no letter or digit, and a one-character word below ocrMinConf
		if f := fold(text); split && (f == "" || len([]rune(f)) == 1 && conf < ocrMinConf) {
			continue
		}
		var box [4]int
		bad := false
		for i := range box {
			if box[i], err = strconv.Atoi(f[6+i]); err != nil {
				bad = true
			}
		}
		if bad {
			continue
		}
		l, t, r, b := box[0], box[1], box[0]+box[2], box[1]+box[3]
		base := f[1] + "/" + f[2] + "/" + f[3] + "/" + f[4] // page/block/par/line
		id := base + "#" + strconv.Itoa(part[base])
		if ln := lines[id]; split && ln != nil && float64(l-ln.right) > 1.5*float64(max(b-t, ln.bott-ln.top)) {
			part[base]++
			id = base + "#" + strconv.Itoa(part[base])
		}
		ln := lines[id]
		if ln == nil {
			ln = &line{left: l, top: t, right: r, bott: b}
			lines[id] = ln
			order = append(order, id)
		}
		ln.words = append(ln.words, text)
		ln.left, ln.top = min(ln.left, l), min(ln.top, t)
		ln.right, ln.bott = max(ln.right, r), max(ln.bott, b)
	}
	nodes := make([]Node, 0, len(order))
	for i, id := range order {
		ln := lines[id]
		nodes = append(nodes, Node{
			Key:  fmt.Sprintf("ocr:%d", i),
			Role: "text",
			Name: strings.Join(ln.words, " "),
			X:    (ln.left + ln.right) / 2,
			Y:    (ln.top + ln.bott) / 2,
			W:    ln.right - ln.left,
			H:    ln.bott - ln.top,
		})
	}
	return nodes
}
