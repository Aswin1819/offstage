package agent

import (
	"strings"
	"testing"
)

func TestShotCoordinates(t *testing.T) {
	args := map[string]any{"region": map[string]any{"x": float64(600), "y": float64(680), "w": float64(1300), "h": float64(500)}}
	toWindow(args, [2]int{7, 41})
	r := args["region"].(map[string]any)
	if r["x"] != float64(593) || r["y"] != float64(639) {
		t.Fatalf("region = %v", r)
	}
	got := shotNote(`{"origin":[7,41],"region":{"x":593,"y":639,"w":1300,"h":500},"logical_per_pixel":1,"scale":0.5,"width":650}`)
	if !strings.Contains(got, "x = 600 + image_x * 2, y = 680 + image_y * 2") || strings.Contains(got, "origin") {
		t.Fatalf("note = %s", got)
	}
	if got := shotNote(`{"origin":[7,41],"logical_per_pixel":1,"scale":1}`); !strings.Contains(got, "x = 7 + image_x * 1, y = 41 + image_y * 1") {
		t.Fatalf("no region: %s", got)
	}
	if shotNote("plain") != "plain" {
		t.Error("plain text changed")
	}
}
