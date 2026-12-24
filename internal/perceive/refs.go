package perceive

import (
	"encoding/json"
	"fmt"
	"strings"
	"sync"

	"github.com/hexadecimil/offstage/internal/screen"
)

// Table gives each node Key a stable ref and keeps the last snapshot.
type Table struct {
	mu   sync.Mutex
	e, o int               // last e<n> and o<n> handed out
	refs map[string]string // Key to ref
	last map[string]Node   // ref to node, from the last Assign
	src  string            // source name of the last Snapshot or Find, "" before
	// rev counts SnapshotRev calls. outlines holds the last maxOutlines of
	// them, oldest first, each with the scope it was read with, so that since
	// never diffs two different views.
	rev      int
	outlines []outline
}

// outline is what one snapshot showed.
type outline struct {
	rev   int
	scope string
	nodes []Node
}

// maxOutlines is how many revisions since can go back to.
const maxOutlines = 8

// SetSource records the name of the source that the last read came from.
func (t *Table) SetSource(name string) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.src = name
}

// SourceName returns the source of the last Snapshot or Find, or "auto"
// when there was none. Act and Find choose this source so that the refs
// they resolve come from the same source.
func (t *Table) SourceName() string {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.src == "" {
		return "auto"
	}
	return t.src
}

// fillRefs sets Ref on each node whose Key has one, without handing out
// new refs and without touching the last snapshot.
func (t *Table) fillRefs(nodes []Node) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for i := range nodes {
		nodes[i].Ref = t.refs[nodes[i].Key]
	}
}

// tableJSON is the stored form of a Table, for the CLI between two calls.
type tableJSON struct {
	Source string            `json:"source,omitempty"`
	E      int               `json:"e"`
	O      int               `json:"o"`
	Refs   map[string]string `json:"refs"`
	Last   map[string]Node   `json:"last"`
}

// MarshalJSON stores the refs, both counters, the last snapshot and the source.
func (t *Table) MarshalJSON() ([]byte, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	return json.Marshal(tableJSON{Source: t.src, E: t.e, O: t.o, Refs: t.refs, Last: t.last})
}

// UnmarshalJSON restores what MarshalJSON stored.
func (t *Table) UnmarshalJSON(data []byte) error {
	var j tableJSON
	if err := json.Unmarshal(data, &j); err != nil {
		return err
	}
	t.mu.Lock()
	defer t.mu.Unlock()
	t.src, t.e, t.o, t.refs, t.last = j.Source, j.E, j.O, j.Refs, j.Last
	if t.refs == nil {
		t.refs = map[string]string{}
	}
	if t.last == nil {
		t.last = map[string]Node{}
	}
	return nil
}

// NewTable returns an empty table.
func NewTable() *Table {
	return &Table{refs: map[string]string{}, last: map[string]Node{}}
}

// Assign sets Ref on each node in place. A known Key keeps its ref. A new
// Key gets the next e<n>, or o<n> when the Key starts with "ocr:". Assign
// replaces the table's last snapshot with nodes.
func (t *Table) Assign(nodes []Node) {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.last = make(map[string]Node, len(nodes))
	for i := range nodes {
		ref, ok := t.refs[nodes[i].Key]
		if !ok {
			if strings.HasPrefix(nodes[i].Key, "ocr:") {
				t.o++
				ref = fmt.Sprintf("o%d", t.o)
			} else {
				t.e++
				ref = fmt.Sprintf("e%d", t.e)
			}
			t.refs[nodes[i].Key] = ref
		}
		nodes[i].Ref = ref
		t.last[ref] = nodes[i]
	}
}

// Lookup returns the node that ref named in the last snapshot.
func (t *Table) Lookup(ref string) (Node, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	n, ok := t.last[ref]
	return n, ok
}

// Nodes returns the nodes of the last snapshot.
func (t *Table) Nodes() []Node {
	t.mu.Lock()
	defer t.mu.Unlock()
	out := make([]Node, 0, len(t.last))
	for _, n := range t.last {
		out = append(out, n)
	}
	return out
}

// ReResolve looks in fresh for exactly one node with old.Role and old.Name.
// No match, more than one match, or an unnamed old node gives a stale_ref
// error, so that act never guesses between look-alike controls.
func ReResolve(old Node, fresh []Node) (Node, error) {
	if old.Name == "" {
		return Node{}, screen.Errf(screen.CodeStaleRef, "take a new snapshot",
			"%s has no name to re-resolve by", old.Role)
	}
	var found []Node
	for _, n := range fresh {
		if n.Role == old.Role && n.Name == old.Name {
			found = append(found, n)
		}
	}
	if len(found) == 1 {
		return found[0], nil
	}
	return Node{}, screen.Errf(screen.CodeStaleRef, "take a new snapshot",
		"%s %q matches %d nodes, want 1", old.Role, old.Name, len(found))
}

// NodesAt returns the named nodes that the point can belong to: the smallest
// box that contains it, and the nearest centre within radius pixels. The two
// can differ, and a caller that must not miss a label checks both. Offscreen
// nodes and action-only nodes, whose coordinates are not reliable, never
// match.
func (t *Table) NodesAt(x, y, radius int) []Node {
	t.mu.Lock()
	defer t.mu.Unlock()
	var inside, near Node
	foundIn, foundNear := false, false
	bestArea, bestD := 0, radius*radius+1
	for _, n := range t.last {
		if n.Name == "" || n.Offscreen || n.ActionOnly {
			continue
		}
		if n.W > 0 && n.H > 0 && max(x-n.X, n.X-x)*2 <= n.W && max(y-n.Y, n.Y-y)*2 <= n.H {
			if a := n.W * n.H; !foundIn || a < bestArea {
				inside, foundIn, bestArea = n, true, a
			}
		}
		if d := (n.X-x)*(n.X-x) + (n.Y-y)*(n.Y-y); d < bestD {
			near, foundNear, bestD = n, true, d
		}
	}
	var out []Node
	if foundIn {
		out = append(out, inside)
	}
	if foundNear && !(foundIn && near.Name == inside.Name && near.X == inside.X && near.Y == inside.Y) {
		out = append(out, near)
	}
	return out
}

// NodeAt returns the node that the point most likely belongs to: the
// smallest box that contains it, else the nearest centre within radius.
func (t *Table) NodeAt(x, y, radius int) (Node, bool) {
	if ns := t.NodesAt(x, y, radius); len(ns) > 0 {
		return ns[0], true
	}
	return Node{}, false
}

func outlineScope(o SnapOpts) string {
	return fmt.Sprintf("%s|%s|%d", o.Mode, o.RootRef, o.MaxNodes)
}

// keepOutline stores nodes as the outline of a new revision and returns it.
func (t *Table) keepOutline(nodes []Node, o SnapOpts) int {
	t.mu.Lock()
	defer t.mu.Unlock()
	t.rev++
	if len(t.outlines) == maxOutlines {
		t.outlines = append(t.outlines[:0], t.outlines[1:]...)
	}
	t.outlines = append(t.outlines, outline{rev: t.rev, scope: outlineScope(o), nodes: append([]Node(nil), nodes...)})
	return t.rev
}

// outlineSince returns the outline of rev when it is still kept and o reads
// the same view.
func (t *Table) outlineSince(rev int, o SnapOpts) ([]Node, bool) {
	t.mu.Lock()
	defer t.mu.Unlock()
	for _, k := range t.outlines {
		if k.rev == rev && k.scope == outlineScope(o) {
			return k.nodes, true
		}
	}
	return nil, false
}
