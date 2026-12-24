package mcpserver

import (
	"context"
	"fmt"
	"image"
	"strconv"
	"strings"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"github.com/hexadecimil/offstage/internal/perceive"
	"github.com/hexadecimil/offstage/internal/registry"
	"github.com/hexadecimil/offstage/internal/screen"
)

// refPad is the margin around the element of a ref screenshot, in screen
// pixels: enough to show a focus ring, a border or an error line below it.
const refPad = 16

// lastShot is the capture behind the last screenshot of one screen, for
// if_changed. view names the options it was taken with.
type lastShot struct {
	view string
	img  *image.RGBA
}

// screenShot is screenshot on an agent screen.
func (s *Server) screenShot(in shotIn, o screen.ShotOptions) (*mcp.CallToolResult, error) {
	rec, cl, err := s.resolve(in.Screen, true)
	if err != nil {
		return nil, err
	}
	if in.Window != "" && rec.Kind != screen.KindApps {
		return nil, noWindow(in.Screen, in.Window)
	}
	if in.Ref != "" && (in.Region != nil || in.Window != "") {
		return nil, fmt.Errorf("ref already names the region and the window: pass it alone")
	}
	if in.SettleMs > 0 {
		time.Sleep(time.Duration(min(in.SettleMs, 10000)) * time.Millisecond)
	}
	extra := map[string]any{}
	if in.Ref != "" || in.Annotate {
		ctx, cancel := context.WithTimeout(context.Background(), perceiveTimeout)
		defer cancel()
		t := s.table(rec)
		src, err := perceive.Choose(ctx, rec, cl, t.SourceName())
		if err != nil {
			return nil, err
		}
		defer src.Close()
		if in.Ref != "" {
			n, err := perceive.Fresh(ctx, src, t, in.Ref)
			if err != nil {
				return nil, err
			}
			if o.Region, err = refRegion(in.Ref, n); err != nil {
				return nil, err
			}
			cl = onWindow(cl, n.Key)
		}
		if in.Annotate {
			_, nodes, err := perceive.Snapshot(ctx, src, t, perceive.SnapOpts{})
			if err != nil {
				return nil, err
			}
			o.Marks = marks(nodes, shownWindow(cl, in.Window))
			extra["annotated"] = len(o.Marks)
		}
	}
	var img *image.RGBA
	if in.Window != "" {
		img, err = s.appsShot(rec, in.Window)
	} else {
		img, err = cl.Capture(o.Cursor)
	}
	if err != nil {
		return nil, err
	}
	view := viewOf(in, o)
	if in.IfChanged {
		same, changed := s.compareShot(tableKey(rec), view, img, o.Region)
		if same {
			return textResult(map[string]any{"screen": rec.Name, "unchanged": true,
				"note": "nothing changed since your last screenshot of this view (a blinking caret does not count): no image sent"}), nil
		}
		if changed != nil {
			extra["changed_region"] = changed
		}
	}
	res, err := screen.ShotImage(img, o)
	if err != nil {
		return nil, err
	}
	out, err := shotResult(res, rec.Name, in.Path, extra)
	if err == nil { // the next if_changed compares with an image that the agent got
		s.keepShot(tableKey(rec), view, img)
	}
	return out, err
}

// refRegion is the box of n plus refPad, which ShotImage clips to the screen.
func refRegion(ref string, n perceive.Node) (*screen.Rect, error) {
	switch {
	case n.Offscreen:
		return nil, screen.Errf(screen.CodeRefOffscreen, "scroll it into view with act, then retry", "%s %q is off screen", n.Role, n.Name)
	case n.ActionOnly || n.W <= 0 || n.H <= 0:
		return nil, screen.Errf(screen.CodeUnsupported, "take the screenshot with region", "the box of %s is not known", ref)
	}
	x, y := max(0, n.X-n.W/2-refPad), max(0, n.Y-n.H/2-refPad)
	return &screen.Rect{X: x, Y: y, W: n.X + (n.W+1)/2 + refPad - x, H: n.Y + (n.H+1)/2 + refPad - y}, nil
}

// marks returns the boxes of the controls among nodes. win keeps the nodes of
// one window of a windows-apps screen; 0 keeps all.
func marks(nodes []perceive.Node, win uint64) []screen.Mark {
	var out []screen.Mark
	for _, n := range nodes {
		if !perceive.Control(n) || n.Offscreen || n.ActionOnly || n.W <= 0 || n.H <= 0 || (win != 0 && keyWindow(n.Key) != win) {
			continue
		}
		at := image.Pt(n.X-n.W/2, n.Y-n.H/2)
		out = append(out, screen.Mark{Box: image.Rectangle{Min: at, Max: at.Add(image.Pt(n.W, n.H))}, Label: n.Ref})
	}
	return out
}

// shownWindow is the HWND that a capture of a windows-apps screen shows, 0 on
// another screen.
func shownWindow(cl screen.Surface, window string) uint64 {
	a, ok := cl.(appsSurface)
	if !ok {
		return 0
	}
	id, _ := strconv.ParseUint(window, 10, 32)
	h, err := a.window(uint32(id))
	if err != nil {
		return 0
	}
	return h
}

// keyWindow is the HWND in a uia node key ("uia:<hwnd hex>:<runtime id>"), 0
// for another key.
func keyWindow(key string) uint64 {
	rest, ok := strings.CutPrefix(key, "uia:")
	if !ok {
		return 0
	}
	hex, _, _ := strings.Cut(rest, ":")
	h, _ := strconv.ParseUint(hex, 16, 64)
	return h
}

// viewOf names what a screenshot shows and how. Only two shots of the same
// view compare.
func viewOf(in shotIn, o screen.ShotOptions) string {
	region := ""
	if o.Region != nil {
		region = fmt.Sprint(*o.Region)
	}
	return fmt.Sprintf("%g|%s|%s|%t|%t|%s", in.Scale, region, in.Format, o.Cursor, in.Annotate, in.Window)
}

// compareShot compares img with the last screenshot of the same view. A nil
// changed with same false means that there is none.
func (s *Server) compareShot(key, view string, img *image.RGBA, region *screen.Rect) (same bool, changed *screen.Rect) {
	last, ok := s.shots[key]
	if !ok || last.view != view {
		return false, nil
	}
	a, b := last.img, img
	var off image.Point
	if region != nil {
		a, b = screen.Crop(a, *region), screen.Crop(b, *region)
		off = image.Pt(max(0, region.X), max(0, region.Y))
	}
	if a == nil || b == nil {
		return false, nil
	}
	d := perceive.Compare(a, b)
	if d.Ratio == 0 {
		return true, nil
	}
	return false, &screen.Rect{X: d.BBox.Min.X + off.X, Y: d.BBox.Min.Y + off.Y, W: d.BBox.Dx(), H: d.BBox.Dy()}
}

// keepShot records the capture behind a screenshot that went out.
func (s *Server) keepShot(key, view string, img *image.RGBA) {
	if s.shots == nil {
		s.shots = map[string]lastShot{}
	}
	s.shots[key] = lastShot{view: view, img: img}
}

// dropShot forgets the last screenshot of a screen.
func (s *Server) dropShot(rec *registry.Screen) { delete(s.shots, tableKey(rec)) }
