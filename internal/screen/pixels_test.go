package screen

import (
	"bytes"
	"image"
	"image/png"
	"math/rand/v2"
	"testing"
)

func noise(w, h int, seed uint64) *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, w, h))
	r := rand.New(rand.NewPCG(seed, 1))
	for i := range img.Pix {
		img.Pix[i] = uint8(r.Uint32())
		if i%4 == 3 {
			img.Pix[i] = 255
		}
	}
	return img
}

// refDiff is the plain form of DiffPixels: the fast form must give the same answer.
func refDiff(a, b *image.RGBA, skip ...image.Rectangle) (n int, box image.Rectangle) {
	for y := a.Rect.Min.Y; y < a.Rect.Max.Y; y++ {
		for x := a.Rect.Min.X; x < a.Rect.Max.X; x++ {
			p, o := image.Pt(x, y), a.PixOffset(x, y)
			for k := range 3 {
				if d := int(a.Pix[o+k]) - int(b.Pix[o+k]); (d > 12 || d < -12) && !inAny(skip, p) {
					n++
					box = box.Union(image.Rectangle{Min: p, Max: p.Add(image.Pt(1, 1))})
					break
				}
			}
		}
	}
	return n, box
}

func TestDiffPixelsMatchesReference(t *testing.T) {
	a := noise(90, 60, 1)
	b := image.NewRGBA(a.Rect)
	copy(b.Pix, a.Pix)
	r := rand.New(rand.NewPCG(7, 7))
	for range 200 {
		x, y := r.IntN(90), 20+r.IntN(15)
		b.Pix[b.PixOffset(x, y)+r.IntN(4)] += uint8(r.IntN(60))
	}
	for _, skip := range [][]image.Rectangle{nil, {image.Rect(10, 22, 40, 30)}} {
		n, box, ok := DiffPixels(a, b, skip...)
		wn, wbox := refDiff(a, b, skip...)
		if !ok || n != wn || box != wbox || n == 0 {
			t.Errorf("skip %v: %d %v, want %d %v", skip, n, box, wn, wbox)
		}
	}
	a.Rect, b.Rect = a.Rect.Add(image.Pt(100, 50)), b.Rect.Add(image.Pt(100, 50))
	if _, box, _ := DiffPixels(a, b); !box.In(a.Rect) {
		t.Errorf("box %v is outside the moved image %v", box, a.Rect)
	}
}

func TestShotMarks(t *testing.T) {
	img := image.NewRGBA(image.Rect(0, 0, 200, 100))
	clean := bytes.Clone(img.Pix)
	marks := []Mark{{image.Rect(50, 40, 90, 60), "e12"}, {image.Rect(52, 40, 80, 60), "o3"}, {image.Rect(0, 0, 10, 10), "e1"}, {image.Rect(500, 500, 510, 510), "e9"}}
	shot := func(o ShotOptions) *image.NRGBA {
		t.Helper()
		o.Marks = marks
		res, err := ShotImage(img, o)
		if err != nil {
			t.Fatal(err)
		}
		m, err := png.Decode(bytes.NewReader(res.Data))
		if err != nil {
			t.Fatal(err)
		}
		out := image.NewNRGBA(m.Bounds())
		for y := range m.Bounds().Dy() {
			for x := range m.Bounds().Dx() {
				out.Set(x, y, m.At(x, y))
			}
		}
		return out
	}
	c := markColors[0]
	is := func(m *image.NRGBA, x, y int) bool {
		p := m.NRGBAAt(x, y)
		return p.R == c.R && p.G == c.G && p.B == c.B
	}
	if m := shot(ShotOptions{}); !is(m, 50, 59) || !is(m, 50, 40-labelH) {
		t.Error("no box or label at full size")
	}
	if m := shot(ShotOptions{Scale: 0.5}); !is(m, 25, 29) || !is(m, 25, 20-labelH) {
		t.Error("box or label misplaced at half size")
	}
	if m := shot(ShotOptions{Region: &Rect{X: 40, Y: 20, W: 80, H: 60}}); !is(m, 10, 39) || !is(m, 10, 20-labelH) {
		t.Error("box or label misplaced in a region")
	}
	if !bytes.Equal(img.Pix, clean) {
		t.Error("the marks went into the caller's capture")
	}
}

// Every ref is made of these, so none of them may lack a glyph.
func TestGlyphsCoverRefs(t *testing.T) {
	for _, r := range "eo0123456789" {
		if _, ok := glyphs[r]; !ok {
			t.Errorf("no glyph for %q", r)
		}
	}
}

func BenchmarkDiffPixels(b *testing.B) {
	x := noise(1280, 800, 1)
	y := image.NewRGBA(x.Rect)
	copy(y.Pix, x.Pix)
	for i := range 4 * 400 { // one short run of text changed
		y.Pix[400*y.Stride+i] ^= 0x7f
	}
	for b.Loop() {
		DiffPixels(x, y)
	}
}
