package perceive

import (
	"context"
	"fmt"
	"net/url"
	"strings"
	"testing"

	"github.com/hexadecimil/offstage/internal/headless"
)

// livePage has the boxes that a bulk read could get wrong: scrolled boxes,
// transforms, fixed and sticky elements, wrapped links, tables, a select, an
// SVG, a shadow root, hidden elements and a same-process iframe.
func livePage() string {
	var b strings.Builder
	b.WriteString(`<!doctype html><title>t</title><body><div style="position:fixed;top:5px;right:5px"><button>Fixed</button></div>
<div style="position:sticky;top:0"><button>Sticky</button></div><p style="width:120px">wrapped <a href="#x">a link that is long enough to wrap over lines</a> end</p>
<button style="transform:rotate(30deg) scale(1.5);margin:40px">Turned</button><button style="zoom:1.5">Zoomed</button>
<select aria-label=Pick><option>One<option>Two</select><select multiple aria-label=Many><option>Three<option>Four</select>
<button style="display:none">None</button><button style="visibility:hidden">Hidden</button><div style="display:contents"><button>Contents</button></div>
<svg width=50 height=50 role=img aria-label=Dot><circle cx=25 cy=25 r=20 /></svg><button style="border:9px solid;padding:7px">Border</button>
<iframe title=Frame srcdoc="<button>Inside</button><p>text</p>" style="border:6px solid"></iframe><div id=h></div>
<div id=s style="height:120px;overflow:auto"><ul>`)
	for i := range 60 {
		fmt.Fprintf(&b, "<li><a href=#%d>Row %d</a> <button>Edit %d</button></li>", i, i, i)
	}
	b.WriteString(`</ul></div><table><tr><th>A<td>1<tr><th>B<td>2</table><div style="height:2000px"></div>
<script>h.attachShadow({mode:'open'}).innerHTML='<button>Shadow</button>';s.scrollTop=333;scrollTo(0,77)</script>`)
	return b.String()
}

func liveSource(t testing.TB) *cdpSource {
	t.Helper()
	b, err := headless.Start(context.Background(), headless.Options{})
	if err != nil {
		t.Skip("no Chrome on this machine: " + err.Error())
	}
	t.Cleanup(func() { b.Close() })
	if err := b.Navigate(context.Background(), "data:text/html,"+url.PathEscape(livePage())); err != nil {
		t.Fatal(err)
	}
	src, err := NewCDP(context.Background(), b.Port())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { src.Close() })
	return src.(*cdpSource)
}

// The bulk read must place every node where DOM.getBoxModel places it.
func TestCDPBulkBoxesMatchBoxModel(t *testing.T) {
	ctx := context.Background()
	s := liveSource(t)
	nodes, err := s.Nodes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	var tgt string
	f := &frame{}
	for _, n := range nodes {
		tgt = target(n.Key)
		_, id, _ := s.node(n.Key)
		f.nodes, f.backend = append(f.nodes, n), append(f.backend, id)
	}
	f.boxes = make([]*[4]float64, len(f.nodes))
	if err := s.bulkBoxes(ctx, s.sessions[tgt].id, f); err != nil {
		t.Fatal(err)
	}
	bulk := 0
	for i, b := range f.boxes {
		if b == nil {
			continue
		}
		bulk++
		want, err := s.centre(ctx, s.sessions[tgt].id, f.backend[i])
		if err != nil {
			t.Errorf("%s %q has a bulk box, but no box model: %v", f.nodes[i].Role, f.nodes[i].Name, err)
			continue
		}
		slack := 1.0
		if glyphRoles[f.nodes[i].Role] {
			slack = 4
		}
		for k := range want {
			if d := want[k] - b[k]; d > slack || d < -slack {
				t.Errorf("%s %q: bulk %v, box model %v", f.nodes[i].Role, f.nodes[i].Name, *b, *want)
				break
			}
		}
	}
	t.Logf("%d of %d nodes placed in bulk", bulk, len(nodes))
	if bulk < len(nodes)/2 {
		t.Errorf("only %d of %d nodes placed in bulk", bulk, len(nodes))
	}
}

// Tree must differ from Nodes in the positions only, or settle would see a
// change that is none.
func TestCDPTreeMatchesNodes(t *testing.T) {
	ctx := context.Background()
	s := liveSource(t)
	full, err := s.Nodes(ctx)
	if err != nil {
		t.Fatal(err)
	}
	tree, err := s.Tree(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if d := DiffNodes(full, tree); len(full) != len(tree) || !d.Empty() {
		t.Fatalf("Nodes gives %d nodes, Tree %d; diff:\n%s", len(full), len(tree), d)
	}
	for i, n := range full {
		if n.Parent != tree[i].Parent {
			t.Errorf("%s %q: parent %q, in Tree %q", n.Role, n.Name, n.Parent, tree[i].Parent)
		}
		if n.W > 0 && Interactive(n.Role) {
			if at, err := s.Place(ctx, tree[i]); err != nil || at.X != n.X || at.Y != n.Y || at.Offscreen != n.Offscreen {
				t.Errorf("%s %q: Nodes puts it at (%d,%d), Place at (%d,%d), %v", n.Role, n.Name, n.X, n.Y, at.X, at.Y, err)
			}
		}
	}
}

func BenchmarkCDPNodes(b *testing.B) {
	s := liveSource(b)
	for b.Loop() {
		if _, err := s.Nodes(context.Background()); err != nil {
			b.Fatal(err)
		}
	}
}
