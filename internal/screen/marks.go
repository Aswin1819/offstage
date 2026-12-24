package screen

import (
	"image"
	"image/color"
	"math"
)

// Mark is a labelled box that ShotImage draws on a capture. Box is in screen
// pixels, whatever the region and scale of the shot.
type Mark struct {
	Box   image.Rectangle
	Label string
}

// markColors alternate, so that the boxes of neighbours stay apart. White
// digits read well on each.
var markColors = []color.RGBA{
	{200, 0, 60, 255}, {0, 90, 200, 255}, {0, 120, 60, 255}, {150, 60, 0, 255}, {120, 0, 170, 255},
}

// glyphs is a 3x5 font of the characters a ref holds. Each row is 3 bits.
var glyphs = map[rune][5]uint8{
	'0': {7, 5, 5, 5, 7}, '1': {2, 6, 2, 2, 7}, '2': {7, 1, 7, 4, 7}, '3': {7, 1, 7, 1, 7}, '4': {5, 5, 7, 1, 1},
	'5': {7, 4, 7, 1, 7}, '6': {7, 4, 7, 5, 7}, '7': {7, 1, 1, 2, 2}, '8': {7, 5, 7, 5, 7}, '9': {7, 5, 7, 1, 7},
	'e': {7, 5, 7, 4, 7}, 'o': {0, 7, 5, 5, 7},
}

const (
	glyphZoom = 2 // image pixels per font pixel: the smallest size vision models read well
	labelPad  = 2
	labelH    = 5*glyphZoom + 2*labelPad
)

func labelWidth(s string) int { return len(s)*4*glyphZoom - glyphZoom + 2*labelPad }

// drawMarks draws marks on img, whose pixel 0,0 is the screen point origin and
// whose pixels are scale screen pixels apart. A label sits above its box when
// there is room, else inside it, and moves right past a label already there.
func drawMarks(img *image.RGBA, marks []Mark, origin image.Point, scale float64) {
	at := func(v, o int) int { return int(math.Round(float64(v-o) * scale)) }
	var labels []image.Rectangle
	for i, m := range marks {
		box := image.Rect(at(m.Box.Min.X, origin.X), at(m.Box.Min.Y, origin.Y), at(m.Box.Max.X, origin.X), at(m.Box.Max.Y, origin.Y))
		if box.Intersect(img.Bounds()).Empty() {
			continue
		}
		c := markColors[i%len(markColors)]
		outline(img, box, c)
		w := labelWidth(m.Label)
		b := img.Bounds()
		p := image.Pt(max(b.Min.X, min(box.Min.X, b.Max.X-w)), box.Min.Y-labelH)
		if p.Y < b.Min.Y {
			p.Y = max(b.Min.Y, box.Min.Y)
		}
		r := image.Rectangle{Min: p, Max: p.Add(image.Pt(w, labelH))}
		for moved := true; moved; {
			moved = false
			for _, l := range labels {
				if next := l.Max.X + 1; r.Overlaps(l) && next+w <= b.Max.X {
					r = r.Add(image.Pt(next-r.Min.X, 0))
					moved = true
				}
			}
		}
		labels = append(labels, r)
		fill(img, r, c)
		for j, ch := range m.Label {
			for y, row := range glyphs[ch] {
				for x := range 3 {
					if row&(4>>x) != 0 {
						q := r.Min.Add(image.Pt(labelPad+(j*4+x)*glyphZoom, labelPad+y*glyphZoom))
						fill(img, image.Rectangle{Min: q, Max: q.Add(image.Pt(glyphZoom, glyphZoom))}, color.RGBA{255, 255, 255, 255})
					}
				}
			}
		}
	}
}

func outline(img *image.RGBA, r image.Rectangle, c color.RGBA) {
	fill(img, image.Rect(r.Min.X, r.Min.Y, r.Max.X, r.Min.Y+1), c)
	fill(img, image.Rect(r.Min.X, r.Max.Y-1, r.Max.X, r.Max.Y), c)
	fill(img, image.Rect(r.Min.X, r.Min.Y, r.Min.X+1, r.Max.Y), c)
	fill(img, image.Rect(r.Max.X-1, r.Min.Y, r.Max.X, r.Max.Y), c)
}

func fill(img *image.RGBA, r image.Rectangle, c color.RGBA) {
	r = r.Intersect(img.Bounds())
	for y := r.Min.Y; y < r.Max.Y; y++ {
		for x := r.Min.X; x < r.Max.X; x++ {
			img.SetRGBA(x, y, c)
		}
	}
}
