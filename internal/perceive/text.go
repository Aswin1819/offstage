package perceive

import (
	"context"
	"regexp"
	"strings"

	"github.com/godbus/dbus/v5"
	"github.com/hexadecimil/offstage/internal/hypr"
)

// maxTextObjects bounds the objects that WindowText reads.
const maxTextObjects = 30000

// WindowText returns the text of a desktop window from AT-SPI: the page of
// a browser, also the parts scrolled off the screen. It only reads: the
// screen, the pointer, the keyboard and the clipboard stay as they are.
// Pages that load more as they scroll give only what they loaded.
func WindowText(ctx context.Context, w hypr.Client) (string, error) {
	conn, err := dialA11y(ctx)
	if err != nil {
		return "", err
	}
	defer conn.Close()
	d := &dbusTree{conn: conn}
	apps, err := d.apps(ctx, []int{w.PID})
	if err != nil {
		return "", err
	}
	var tops []textNode
	for _, app := range apps {
		for _, k := range d.children(ctx, app.root) {
			tops = append(tops, textNode{ref: k, name: d.name(ctx, k)})
		}
	}
	top, ok := pickTop(tops, w.Title)
	if !ok {
		return "", nil
	}
	root := top
	if doc, ok := d.find(ctx, top, "document web", 12); ok { // the page, without tabs and toolbars
		root = doc
	}
	var parts []textPart
	d.collect(ctx, root, "", "", &parts, new(int))
	return joinText(parts), nil
}

type textNode struct {
	ref  atspiRef
	name string
}

// textPart is the text of one leaf and the object that holds it.
type textPart struct {
	parent, role, text string
}

// pickTop picks the top-level object of the window with this title: the
// same name, ignoring a "(3) " count that pages put in front, else the
// name that the title starts with, else the only named one.
func pickTop(tops []textNode, title string) (atspiRef, bool) {
	var named []textNode
	for _, t := range tops {
		if sameTitle(t.name, title) {
			return t.ref, true
		}
		if t.name != "" {
			named = append(named, t)
		}
	}
	best, n := atspiRef{}, 0
	for _, t := range named {
		if strings.HasPrefix(uncounted(title), uncounted(t.name)) && len(t.name) > n {
			best, n = t.ref, len(t.name)
		}
	}
	if n > 0 {
		return best, true
	}
	if len(named) == 1 {
		return named[0].ref, true
	}
	return atspiRef{}, false
}

var countPrefix = regexp.MustCompile(`^\(\d+\+?\)\s*`)

// uncounted drops a "(3) " count of new items in front of a title.
func uncounted(s string) string { return countPrefix.ReplaceAllString(s, "") }

// sameTitle compares window titles; the count in front may differ, as it
// changes while the page lives.
func sameTitle(a, b string) bool { return a != "" && uncounted(a) == uncounted(b) }

// joinText puts leaves of one parent on one line and starts a new line
// for each new parent. Headings get "# ".
func joinText(parts []textPart) string {
	var b strings.Builder
	last := ""
	for _, p := range parts {
		t := strings.Join(strings.Fields(p.text), " ")
		if t == "" {
			continue
		}
		switch {
		case b.Len() == 0:
		case p.parent == last:
			if !strings.ContainsAny(t[:1], ".,;:!?)]") && !strings.HasSuffix(b.String(), "(") && !strings.HasSuffix(b.String(), "[") {
				b.WriteByte(' ')
			}
		default:
			b.WriteByte('\n')
		}
		if p.parent != last && p.role == "heading" {
			b.WriteString("# ")
		}
		b.WriteString(t)
		last = p.parent
	}
	return b.String()
}

func (d *dbusTree) children(ctx context.Context, r atspiRef) []atspiRef {
	var ks []atspiRef
	_ = d.call(ctx, r.Bus, string(r.Path), "org.a11y.atspi.Accessible.GetChildren", &ks)
	return ks
}

func (d *dbusTree) name(ctx context.Context, r atspiRef) string {
	var v dbus.Variant
	if d.call(ctx, r.Bus, string(r.Path), "org.freedesktop.DBus.Properties.Get", &v, "org.a11y.atspi.Accessible", "Name") != nil {
		return ""
	}
	s, _ := v.Value().(string)
	return s
}

func (d *dbusTree) role(ctx context.Context, r atspiRef) string {
	var s string
	_ = d.call(ctx, r.Bus, string(r.Path), "org.a11y.atspi.Accessible.GetRoleName", &s)
	return s
}

// find returns the first object with this role, breadth first, down to
// depth levels.
func (d *dbusTree) find(ctx context.Context, r atspiRef, role string, depth int) (atspiRef, bool) {
	level := []atspiRef{r}
	for i := 0; i < depth && len(level) > 0; i++ {
		var next []atspiRef
		for _, o := range level {
			if d.role(ctx, o) == role {
				return o, true
			}
			next = append(next, d.children(ctx, o)...)
		}
		level = next
	}
	return atspiRef{}, false
}

// inlineRoles flow inside a line of text; other roles start a block.
var inlineRoles = map[string]bool{"link": true, "static": true, "superscript": true, "subscript": true, "emphasis": true,
	"strong": true, "mark": true, "code": true, "deletion": true, "insertion": true, "image": true, "label": true, "text": true}

// collect adds the text of the leaves under r in reading order, each with
// its block: the nearest ancestor that is not inline. A leaf's text comes
// from its Text interface, else its name.
func (d *dbusTree) collect(ctx context.Context, r atspiRef, block, blockRole string, out *[]textPart, n *int) {
	if *n >= maxTextObjects || ctx.Err() != nil {
		return
	}
	*n++
	kids := d.children(ctx, r)
	if len(kids) == 0 {
		var text string
		if d.call(ctx, r.Bus, string(r.Path), "org.a11y.atspi.Text.GetText", &text, int32(0), int32(-1)) != nil || text == "" {
			text = d.name(ctx, r)
		}
		*out = append(*out, textPart{parent: block, role: blockRole, text: text})
		return
	}
	if role := d.role(ctx, r); !inlineRoles[role] {
		block, blockRole = string(r.Path), role
	}
	for _, k := range kids {
		if k.Bus == r.Bus {
			d.collect(ctx, k, block, blockRole, out, n)
		}
	}
}

// WindowTabs returns the tab titles of a browser window from its tab
// strip, and the 1-based number of the selected tab, or 0.
func WindowTabs(ctx context.Context, w hypr.Client) ([]string, int, error) {
	conn, err := dialA11y(ctx)
	if err != nil {
		return nil, 0, err
	}
	defer conn.Close()
	d := &dbusTree{conn: conn}
	apps, err := d.apps(ctx, []int{w.PID})
	if err != nil {
		return nil, 0, err
	}
	var tops []textNode
	for _, app := range apps {
		for _, k := range d.children(ctx, app.root) {
			tops = append(tops, textNode{ref: k, name: d.name(ctx, k)})
		}
	}
	top, ok := pickTop(tops, w.Title)
	if !ok {
		return nil, 0, nil
	}
	var tabs []string
	sel := 0
	level := []atspiRef{top}
	for i := 0; i < 14 && len(level) > 0 && ctx.Err() == nil; i++ { // the tab strip, breadth first, pages left out
		var next []atspiRef
		for _, o := range level {
			switch d.role(ctx, o) {
			case "page tab":
				tabs = append(tabs, d.name(ctx, o))
				var states []uint32
				if d.call(ctx, o.Bus, string(o.Path), "org.a11y.atspi.Accessible.GetState", &states) == nil && len(states) > 0 && states[0]&(1<<atspiSelected) != 0 {
					sel = len(tabs)
				}
			case "document web", "document frame":
			default:
				next = append(next, d.children(ctx, o)...)
			}
		}
		level = next
	}
	return tabs, sel, nil
}

// atspiSelected is the bit of ATSPI_STATE_SELECTED.
const atspiSelected = 23

// PageText returns the text of the first browser page of process pid whose
// title holds title, also when its tab is in the background. A background
// tab that the browser has not loaded yet has no page.
func PageText(ctx context.Context, pid int, title string) (string, bool, error) {
	conn, err := dialA11y(ctx)
	if err != nil {
		return "", false, err
	}
	defer conn.Close()
	d := &dbusTree{conn: conn}
	apps, err := d.apps(ctx, []int{pid})
	if err != nil {
		return "", false, err
	}
	for _, app := range apps {
		level := d.children(ctx, app.root)
		for i := 0; i < 16 && len(level) > 0 && ctx.Err() == nil; i++ {
			var next []atspiRef
			for _, o := range level {
				if d.role(ctx, o) != "document web" {
					next = append(next, d.children(ctx, o)...)
				} else if strings.Contains(d.name(ctx, o), title) {
					var parts []textPart
					d.collect(ctx, o, "", "", &parts, new(int))
					return joinText(parts), true, nil
				}
			}
			level = next
		}
	}
	return "", false, nil
}
