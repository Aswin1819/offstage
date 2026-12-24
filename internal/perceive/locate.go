package perceive

import (
	"cmp"
	"context"
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// ParseLoc parses a locator alone: role=button name="Save" name~"part".
func ParseLoc(s string) (ExpectLine, error) {
	return parseExpectLine(s + " visible")
}

// maxNear caps the names that Locate offers when nothing matches.
const maxNear = 8

// Locate reads src and returns the nodes that l names, with refs assigned
// and the table updated as a snapshot would. It looks at interactive nodes
// first, then at every node. When nothing matches, near lists the names of
// the nodes that have the role of l, or of all nodes when none has it, most
// similar first, to correct a typo. Several matches carry their Group, so that
// the caller can tell them apart.
func Locate(ctx context.Context, src Source, t *Table, l ExpectLine) (got []Node, near []string, err error) {
	all, err := src.Nodes(ctx)
	if err != nil {
		return nil, nil, err
	}
	var set []Node
	for _, m := range []Mode{mode(src, ModeInteractive), ModeFull} {
		set = Filter(all, m, "")
		t.Assign(set)
		t.SetSource(src.Name())
		if got, err = l.matches(set, all, t); err != nil {
			return nil, nil, err
		}
		if len(got) == 0 {
			continue
		}
		picked := l.pick(got)
		if len(picked) != 1 {
			nameGroups(got, all)
		}
		if len(picked) == 0 {
			return nil, candidates(got), nil
		}
		return picked, nil, nil
	}
	same := slices.DeleteFunc(slices.Clone(set), func(n Node) bool { return l.role != "" && n.Role != l.role })
	if !slices.ContainsFunc(same, func(n Node) bool { return n.Name != "" }) {
		same = set
	}
	return nil, nearest(same, l.name, 1), nil
}

// candidates describes matches so that the next locator can pick one of them.
func candidates(nodes []Node) []string {
	out := make([]string, 0, maxNear)
	for i, n := range nodes[:min(len(nodes), maxNear)] {
		s := fmt.Sprintf("nth=%d %s %q", i+1, n.Role, n.Name)
		if n.Group != "" {
			s += fmt.Sprintf(" in=%q", n.Group)
		}
		out = append(out, s)
	}
	return out
}

// Candidates is candidates for an ambiguous Locate result.
func Candidates(nodes []Node) []string { return candidates(nodes) }

// nameGroups sets Group to the name of the nearest named ancestor. The root
// is left out: it names the whole window or page, which tells nothing apart.
func nameGroups(nodes, all []Node) {
	byKey := make(map[string]Node, len(all))
	for _, n := range all {
		byKey[n.Key] = n
	}
	for i := range nodes {
		for k, j := nodes[i].Parent, 0; k != "" && j <= len(all); j++ { // the cap guards against a cycle
			p := byKey[k]
			if p.Name != "" && p.Name != nodes[i].Name && p.Parent != "" {
				nodes[i].Group = p.Name
				break
			}
			k = p.Parent
		}
	}
}

// nearest lists at most maxNear distinct named nodes, most similar to want
// first and in document order between equals. worst drops a node whose
// distance (0 same, 1 nothing in common) is above it.
func nearest(nodes []Node, want string, worst float64) []string {
	type scored struct {
		s string
		d float64
	}
	seen := map[string]bool{}
	var list []scored
	for _, n := range nodes {
		s := fmt.Sprintf("%s %q", n.Role, n.Name)
		if n.Name == "" || seen[s] {
			continue
		}
		seen[s] = true
		if d := distance(n.Name, want); d <= worst {
			list = append(list, scored{s, d})
		}
	}
	slices.SortStableFunc(list, func(a, b scored) int { return cmp.Compare(a.d, b.d) })
	var out []string
	for _, x := range list[:min(len(list), maxNear)] {
		out = append(out, x.s)
	}
	return out
}

// maxCompare bounds the runes that distance looks at: a name can be a paragraph.
const maxCompare = 64

// distance is 0 for names that differ only in case, small when one holds the
// other, else the edit distance over the longer length.
func distance(have, want string) float64 {
	a, b := []rune(strings.ToLower(strings.TrimSpace(have))), []rune(strings.ToLower(strings.TrimSpace(want)))
	a, b = a[:min(len(a), maxCompare)], b[:min(len(b), maxCompare)]
	switch {
	case len(a) == 0 || len(b) == 0:
		return 1
	case slices.Equal(a, b):
		return 0
	}
	long, short := max(len(a), len(b)), min(len(a), len(b))
	if short >= 3 && (strings.Contains(string(a), string(b)) || strings.Contains(string(b), string(a))) {
		return 0.3 * (1 - float64(short)/float64(long))
	}
	row := make([]int, len(b)+1)
	for j := range row {
		row[j] = j
	}
	for i := range a {
		diag := row[0]
		row[0] = i + 1
		for j := range b {
			cost := diag
			if a[i] != b[j] {
				cost++
			}
			diag = row[j+1]
			row[j+1] = min(cost, row[j]+1, row[j+1]+1)
		}
	}
	return float64(row[len(b)]) / float64(long)
}

// regexSyntax is what NearMisses strips from a pattern to get plain words.
var regexSyntax = regexp.MustCompile(`\\[A-Za-z]|\(\?[a-zA-Z]+\)|[\\^$.|?*+()\[\]{}]+`)

// NearMisses lists the elements of the last read whose name resembles expr, a
// regular expression that found nothing. It reads no screen.
func NearMisses(t *Table, expr string) []string {
	want := strings.Join(strings.Fields(regexSyntax.ReplaceAllString(expr, " ")), " ")
	if want == "" {
		return nil
	}
	nodes := t.Nodes() // in no order: sort for a stable reply
	slices.SortFunc(nodes, func(a, b Node) int {
		return cmp.Or(cmp.Compare(a.Y, b.Y), cmp.Compare(a.X, b.X), strings.Compare(a.Ref, b.Ref))
	})
	return nearest(nodes, want, 0.5)
}
