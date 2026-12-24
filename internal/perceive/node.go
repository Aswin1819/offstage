// Package perceive turns accessibility trees into text lines with refs, so
// that an agent acts by ref instead of by screenshot.
package perceive

import (
	"fmt"
	"slices"
	"strconv"
	"strings"
	"unicode"
)

// Mode selects which nodes a snapshot keeps.
type Mode string

const (
	ModeInteractive Mode = "interactive"
	ModeFull        Mode = "full"
)

// Node is one element, whatever the source.
type Node struct {
	Key       string // source identity: "cdp:<target>:<backendId>", "atspi:<bus>:<path>", "ocr:<n>"
	Parent    string // Key of the parent, "" at the root
	Ref       string // set by Table.Assign
	Role      string // ARIA-style role name
	Name      string
	Value     string
	Range     string // "min..max" of a slider or spin button, "" when unknown
	Desc      string
	Group     string // name of the enclosing container, set by Find for AT-SPI nodes
	Depth     int    // kept ancestors, set by Filter: the indent of an AT-SPI line
	Level     int
	States    []string // subset of: focused checked expanded selected disabled required invalid readonly
	X, Y      int      // centre, screen pixels
	W, H      int      // size of the box, screen pixels, 0 when unknown
	Offscreen bool
	// ActionOnly means X and Y are not reliable (an AT-SPI popup menu item
	// has coordinates relative to its popup): act uses the accessibility action.
	ActionOnly bool
}

// Header is the first line of a snapshot.
type Header struct {
	Source    string
	Nodes     int
	Truncated bool
	Extra     string // appended to the line, "" for none
}

var interactive = map[string]bool{
	"button": true, "link": true, "textbox": true, "searchbox": true, "checkbox": true,
	"radio": true, "combobox": true, "listbox": true, "option": true, "menuitem": true,
	"menuitemcheckbox": true, "menuitemradio": true, "tab": true, "treeitem": true,
	"switch": true, "slider": true, "spinbutton": true, "heading": true, "banner": true,
	"navigation": true, "main": true, "complementary": true, "contentinfo": true,
	"dialog": true, "alertdialog": true, "search": true, "form": true, "region": true,
}

// Interactive reports whether role is a control, a landmark or a heading.
func Interactive(role string) bool { return interactive[role] }

// structural are the interactive roles that hold or title other elements.
var structural = map[string]bool{
	"heading": true, "banner": true, "navigation": true, "main": true, "complementary": true, "contentinfo": true,
	"dialog": true, "alertdialog": true, "search": true, "form": true, "region": true, "listbox": true,
}

// Control reports whether n is something to act on: a control, or a text that
// OCR read, but not a landmark or a heading.
func Control(n Node) bool {
	return isOCRKey(n.Key) || (Interactive(n.Role) && !structural[n.Role])
}

// Filter keeps the node rootKey and its descendants when rootKey is not
// empty, then keeps only the interactive nodes in ModeInteractive. ModeInteractive
// also drops an AT-SPI or UIA node that only repeats its parent (see decorative).
func Filter(nodes []Node, m Mode, rootKey string) []Node {
	parent := make(map[string]string, len(nodes))
	byKey := make(map[string]Node, len(nodes))
	for _, n := range nodes {
		parent[n.Key] = n.Parent
		byKey[n.Key] = n
	}
	under := func(key string) bool {
		// ponytail: the depth cap guards against a cycle in bad source data.
		for i := 0; key != "" && i <= len(nodes); i++ {
			if key == rootKey {
				return true
			}
			key = parent[key]
		}
		return false
	}
	var out []Node
	depth := map[string]int{} // by key, for the kept nodes
	for _, n := range nodes {
		if rootKey != "" && !under(n.Key) {
			continue
		}
		// an OCR node stays: in a mixed read it is a label the tree lacks
		if m == ModeInteractive && !isOCRKey(n.Key) && (!Interactive(n.Role) || decorative(n, byKey)) {
			continue
		}
		n.Depth = 0
		for k, i := n.Parent, 0; isATSPI(n) && k != "" && i <= len(nodes); k, i = parent[k], i+1 {
			if d, ok := depth[k]; ok {
				n.Depth = d + 1
				break
			}
		}
		depth[n.Key] = n.Depth
		out = append(out, n)
	}
	return out
}

// decorative reports whether n adds nothing to its parent: an AT-SPI or UIA
// button with no name, value, description or state that has the same box as
// its parent. A GTK combo box has such a button inside. Only a button: an
// unnamed text field can fill its parent too (the Thunar location bar), and
// it is a real target. A box with no size is not compared: it only says
// "not on screen".
func decorative(n Node, byKey map[string]Node) bool {
	if !(isATSPI(n) || strings.HasPrefix(n.Key, "uia:")) || n.Role != "button" || n.Name != "" || n.Value != "" || n.Desc != "" || len(n.States) > 0 || n.W <= 0 || n.H <= 0 {
		return false
	}
	p, ok := byKey[n.Parent]
	return ok && p.X == n.X && p.Y == n.Y && p.W == n.W && p.H == n.H
}

func isATSPI(n Node) bool { return strings.HasPrefix(n.Key, "atspi:") }

// Render writes the header line, then one line per node.
func Render(h Header, nodes []Node) string {
	var b strings.Builder
	fmt.Fprintf(&b, "source=%s nodes=%d truncated=%t", h.Source, h.Nodes, h.Truncated)
	if h.Extra != "" {
		b.WriteString(" " + h.Extra)
	}
	for _, n := range nodes {
		b.WriteByte('\n')
		if isATSPI(n) { // nested under its parent
			b.WriteString(strings.Repeat("  ", n.Depth))
		}
		b.WriteString(line(n))
	}
	return b.String()
}

func line(n Node) string {
	var b strings.Builder
	fmt.Fprintf(&b, "[%s] %s %s", n.Ref, n.Role, quote(n.Name))
	switch {
	case n.Value == "":
	case isATSPI(n):
		b.WriteString(" = ")
		if _, err := strconv.ParseFloat(n.Value, 64); err == nil {
			b.WriteString(n.Value)
		} else {
			b.WriteString(quote(n.Value))
		}
		if n.Range != "" {
			b.WriteString(" [" + n.Range + "]")
		}
	default:
		b.WriteString(" value=" + quote(n.Value))
	}
	if n.Desc != "" && isATSPI(n) {
		b.WriteString(" (desc: " + quote(n.Desc) + ")")
	}
	if n.ActionOnly {
		b.WriteString(" (action)")
	} else {
		fmt.Fprintf(&b, " (%d,%d)", n.X, n.Y)
	}
	for _, s := range n.States {
		b.WriteString(" " + s)
	}
	if n.Level > 0 {
		fmt.Fprintf(&b, " level=%d", n.Level)
	}
	if n.Group != "" {
		b.WriteString(" in " + quote(n.Group))
	}
	if n.Offscreen {
		b.WriteString(" offscreen")
	}
	return b.String()
}

// quote cuts s to 120 runes and escapes it so that it stays on one line.
// A backslash or a quote gets a backslash. A control character, U+2028 or
// U+2029 becomes one space.
func quote(s string) string {
	if r := []rune(s); len(r) > 120 {
		s = string(r[:120]) + "…"
	}
	var b strings.Builder
	b.WriteByte('"')
	for _, r := range s {
		switch {
		case r == '\\' || r == '"':
			b.WriteByte('\\')
			b.WriteRune(r)
		case unicode.IsControl(r) || r == '\u2028' || r == '\u2029':
			b.WriteByte(' ')
		default:
			b.WriteRune(r)
		}
	}
	b.WriteByte('"')
	return b.String()
}

// Change is one node whose name, value or states differ between snapshots.
type Change struct{ Before, After Node }

// Diff is the difference between two snapshots.
type Diff struct {
	Added, Removed []Node
	Changed        []Change
	// MoreAdded and MoreRemoved count the nodes Cap dropped.
	MoreAdded, MoreRemoved int
	// Path names how the input went when it was not the pointer: "atspi".
	Path string
}

// DefaultMaxChanges is the cap on added and on removed lines when the caller sets none.
const DefaultMaxChanges = 50

// Cap keeps at most max added and max removed nodes, and counts the rest.
// Zero means DefaultMaxChanges. A negative max keeps every node.
func (d Diff) Cap(max int) Diff {
	if max == 0 {
		max = DefaultMaxChanges
	}
	if max < 0 {
		return d
	}
	if len(d.Added) > max {
		d.MoreAdded += len(d.Added) - max
		d.Added = d.Added[:max]
	}
	if len(d.Removed) > max {
		d.MoreRemoved += len(d.Removed) - max
		d.Removed = d.Removed[:max]
	}
	return d
}

// DiffNodes matches nodes by Key. A move alone is not a change.
func DiffNodes(before, after []Node) Diff {
	old := make(map[string]Node, len(before))
	for _, n := range before {
		old[n.Key] = n
	}
	seen := make(map[string]bool, len(after))
	var d Diff
	for _, n := range after {
		seen[n.Key] = true
		b, ok := old[n.Key]
		switch {
		case !ok:
			d.Added = append(d.Added, n)
		case b.Name != n.Name || b.Value != n.Value || !sameStates(b.States, n.States):
			d.Changed = append(d.Changed, Change{Before: b, After: n})
		}
	}
	for _, n := range before {
		if !seen[n.Key] {
			d.Removed = append(d.Removed, n)
		}
	}
	return d
}

func sameStates(a, b []string) bool {
	a, b = slices.Clone(a), slices.Clone(b)
	slices.Sort(a)
	slices.Sort(b)
	return slices.Equal(a, b)
}

// Empty reports whether nothing was added, removed or changed.
func (d Diff) Empty() bool {
	return len(d.Added) == 0 && len(d.Removed) == 0 && len(d.Changed) == 0
}

// String writes removed, added, then changed nodes, one line each.
func (d Diff) String() string {
	if p := d.Path; p != "" {
		d.Path = ""
		return "path=" + p + "\n" + d.String()
	}
	if d.Empty() {
		return "no change"
	}
	var lines []string
	var refs []string
	for _, n := range d.Removed {
		if n.Ref == "" {
			lines = append(lines, "- "+line(n))
			continue
		}
		refs = append(refs, n.Ref)
	}
	if len(refs) > 0 {
		lines = append(lines, fmt.Sprintf("- removed: %s (%d)", strings.Join(refs, " "), len(refs)+d.MoreRemoved))
	} else if d.MoreRemoved > 0 {
		lines = append(lines, fmt.Sprintf("- +%d more removed", d.MoreRemoved))
	}
	for _, n := range d.Added {
		lines = append(lines, "+ "+line(n))
	}
	if d.MoreAdded > 0 {
		lines = append(lines, fmt.Sprintf("+ +%d more added", d.MoreAdded))
	}
	for _, c := range d.Changed {
		lines = append(lines, "~ "+line(c.After))
	}
	return strings.Join(lines, "\n")
}

// RenderMatches writes "matches=<n>", then one line per node.
func RenderMatches(nodes []Node) string {
	var b strings.Builder
	fmt.Fprintf(&b, "matches=%d", len(nodes))
	for _, n := range nodes {
		b.WriteByte('\n')
		b.WriteString(line(n))
	}
	return b.String()
}

// ParseMode maps "" and "interactive" to ModeInteractive and "full" to ModeFull.
func ParseMode(s string) (Mode, error) {
	switch s {
	case "", "interactive":
		return ModeInteractive, nil
	case "full":
		return ModeFull, nil
	}
	return "", fmt.Errorf("unknown mode %q (interactive, full)", s)
}
