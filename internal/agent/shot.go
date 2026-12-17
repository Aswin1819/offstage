package agent

import (
	"encoding/json"
	"fmt"
	"strings"
)

// toWindow turns the region of a window screenshot from screen pixels,
// which the model uses, into pixels from the window's top-left corner,
// which the screenshot tool takes.
func toWindow(args map[string]any, origin [2]int) {
	r, ok := args["region"].(map[string]any)
	if !ok {
		return
	}
	for i, k := range []string{"x", "y"} {
		if v, ok := r[k].(float64); ok {
			r[k] = max(v-float64(origin[i]), 0)
		}
	}
}

// shotNote replaces the coordinate note of a screenshot result with the
// click formula worked out: the window origin and the region are added,
// so the model only scales image pixels.
func shotNote(text string) string {
	if !strings.Contains(text, `"origin"`) {
		return text
	}
	var g map[string]any
	if json.Unmarshal([]byte(text), &g) != nil {
		return text
	}
	o, _ := g["origin"].([]any)
	if len(o) != 2 {
		return text
	}
	lpp, _ := g["logical_per_pixel"].(float64)
	scale, _ := g["scale"].(float64)
	if lpp <= 0 {
		lpp = 1
	}
	if scale <= 0 {
		scale = 1
	}
	x, _ := o[0].(float64)
	y, _ := o[1].(float64)
	if r, ok := g["region"].(map[string]any); ok {
		rx, _ := r["x"].(float64)
		ry, _ := r["y"].(float64)
		x, y = x+rx*lpp, y+ry*lpp
	}
	k := lpp / scale
	g["note"] = fmt.Sprintf("To click a point of this image, use screen pixels: x = %d + image_x * %g, y = %d + image_y * %g. A region is in screen pixels too.", int(x+0.5), k, int(y+0.5), k)
	delete(g, "origin")
	delete(g, "region")
	delete(g, "logical_per_pixel")
	b, _ := json.Marshal(g)
	return string(b)
}
