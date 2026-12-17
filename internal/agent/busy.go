package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os/exec"
	"time"
)

// busyCell is the side of a screen cell that busyBoxes marks, in logical
// pixels.
const busyCell = 32

// busyScale is the size of the capture against the logical size.
const busyScale = 0.5

// busyBoxes captures the focused monitor and returns the cells that hold
// detail, such as text, icons or pictures, as x, y, width, height in
// global logical pixels. The overlay keeps its bubble and panel off them.
// It needs Hyprland and grim; without them it returns nothing.
func busyBoxes(ctx context.Context) [][4]int {
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, "hyprctl", "monitors", "-j").Output()
	if err != nil {
		return nil
	}
	var mons []struct {
		Name    string
		X, Y    int
		Scale   float64
		Focused bool
	}
	if json.Unmarshal(out, &mons) != nil {
		return nil
	}
	for _, m := range mons {
		if !m.Focused || m.Scale <= 0 {
			continue
		}
		// half the logical size: a 4K screen takes 1.5 MB, not 24 MB
		img, err := exec.CommandContext(ctx, "grim", "-o", m.Name, "-s", fmt.Sprint(busyScale), "-t", "ppm", "-").Output()
		if err != nil {
			return nil
		}
		w, h, pix, err := readPPM(img)
		if err != nil {
			return nil
		}
		cell := int(busyCell * busyScale)
		var boxes [][4]int
		for _, c := range busyCells(w, h, pix, cell) {
			boxes = append(boxes, [4]int{m.X + c[0]*busyCell, m.Y + c[1]*busyCell, busyCell, busyCell})
		}
		return boxes
	}
	return nil
}

// busyCells returns the column and row of each cell of an RGB image where
// enough neighbouring pixels differ in brightness: the edges of text,
// icons and pictures. Flat colour and soft gradients are empty.
func busyCells(w, h int, pix []byte, cell int) [][2]int {
	if cell < 1 {
		return nil
	}
	cols, rows := (w+cell-1)/cell, (h+cell-1)/cell
	edges := make([]int, cols*rows)
	lum := func(i int) int { return (299*int(pix[i]) + 587*int(pix[i+1]) + 114*int(pix[i+2])) / 1000 }
	for y := 0; y < h; y++ {
		for x := 1; x < w; x++ {
			i := (y*w + x) * 3
			if d := lum(i) - lum(i-3); d > 40 || d < -40 {
				edges[(y/cell)*cols+x/cell]++
			}
		}
	}
	var out [][2]int
	for i, n := range edges {
		if n*100 > cell*cell { // more than 1 % of the cell
			out = append(out, [2]int{i % cols, i / cols})
		}
	}
	return out
}

// readPPM reads a binary PPM (P6, 8 bits) image.
func readPPM(b []byte) (w, h int, pix []byte, err error) {
	br := bytes.NewReader(b)
	r := bufio.NewReader(br)
	var magic string
	var max int
	if _, err = fmt.Fscan(r, &magic, &w, &h, &max); err != nil || magic != "P6" {
		return 0, 0, nil, fmt.Errorf("ppm: bad header %q: %v", magic, err)
	}
	if _, err = r.ReadByte(); err != nil { // the one whitespace after the header
		return 0, 0, nil, err
	}
	if max != 255 {
		return 0, 0, nil, fmt.Errorf("ppm: max %d", max)
	}
	at := len(b) - br.Len() - r.Buffered() // where the pixels start
	if len(b)-at < w*h*3 {
		return 0, 0, nil, io.ErrUnexpectedEOF
	}
	return w, h, b[at : at+w*h*3], nil // no copy of the pixels
}
