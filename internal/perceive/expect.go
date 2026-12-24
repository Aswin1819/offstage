package perceive

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"
)

// ExpectLine is one parsed check: a locator and a predicate.
//
//	[expect] LOC visible|hidden|enabled|disabled|checked|unchecked|focused
//	[expect] LOC count N
//	[expect] LOC text="x" | text~"x" | value="x" | value~"x"
//
// LOC is one or more of ref=e7, role=button, name="Save", name~"part",
// in="Billing" (inside a container of that name) and nth=2 (the second match
// in document order, from 1).
// "=" is an exact match. "~" is a case-insensitive substring match.
type ExpectLine struct {
	Raw             string
	ref, role, name string
	nameSub         bool
	in              string // name of an ancestor, "" for any place
	inSub           bool
	nth             int    // 1-based pick among the matches, 0 for none
	pred            string // a bare predicate, "count", "text" or "value"
	n               int    // count
	arg             string // text or value
	sub             bool   // text or value: substring
}

// expectTok is a word, or a key with its operator and value.
type expectTok struct{ key, op, val string }

func scanExpect(s string) ([]expectTok, error) {
	var toks []expectTok
	r := []rune(s)
	for i := 0; i < len(r); {
		if r[i] == ' ' || r[i] == '\t' {
			i++
			continue
		}
		j := i
		for j < len(r) && !strings.ContainsRune(" \t=~", r[j]) {
			j++
		}
		if j == len(r) || r[j] == ' ' || r[j] == '\t' {
			toks = append(toks, expectTok{key: string(r[i:j])})
			i = j
			continue
		}
		t := expectTok{key: string(r[i:j]), op: string(r[j])}
		j++
		var b strings.Builder
		if j < len(r) && r[j] == '"' {
			for j++; ; j++ {
				if j >= len(r) {
					return nil, fmt.Errorf("unterminated quote after %s%s", t.key, t.op)
				}
				if r[j] == '"' {
					j++
					break
				}
				if r[j] == '\\' && j+1 < len(r) {
					j++
				}
				b.WriteRune(r[j])
			}
		} else {
			for ; j < len(r) && r[j] != ' ' && r[j] != '\t'; j++ {
				b.WriteRune(r[j])
			}
		}
		t.val = b.String()
		toks = append(toks, t)
		i = j
	}
	return toks, nil
}

// ParseExpect parses expect lines, one per line. Blank lines and lines that
// start with # are skipped. A line may start with the word "expect".
func ParseExpect(s string) ([]ExpectLine, error) {
	var out []ExpectLine
	for _, raw := range strings.Split(s, "\n") {
		raw = strings.TrimSpace(raw)
		if raw == "" || strings.HasPrefix(raw, "#") {
			continue
		}
		l, err := parseExpectLine(raw)
		if err != nil {
			return nil, fmt.Errorf("expect %q: %v", raw, err)
		}
		out = append(out, l)
	}
	return out, nil
}

func parseExpectLine(raw string) (ExpectLine, error) {
	toks, err := scanExpect(raw)
	if err != nil {
		return ExpectLine{}, err
	}
	if len(toks) > 0 && toks[0].key == "expect" && toks[0].op == "" {
		toks = toks[1:]
	}
	l := ExpectLine{Raw: raw}
	hasLoc := false
	for i := 0; i < len(toks); i++ {
		t := toks[i]
		if t.op != "" && t.op != "=" && t.op != "~" {
			return l, fmt.Errorf("unknown operator %q", t.op)
		}
		switch {
		case t.op != "" && t.key == "ref" && t.op == "=":
			l.ref, hasLoc = t.val, true
		case t.op != "" && t.key == "role" && t.op == "=":
			l.role, hasLoc = t.val, true
		case t.op != "" && t.key == "name":
			l.name, l.nameSub, hasLoc = t.val, t.op == "~", true
		case t.op != "" && t.key == "in":
			if t.val == "" {
				return l, fmt.Errorf("in needs the name of a container")
			}
			l.in, l.inSub = t.val, t.op == "~"
		case t.key == "nth" && t.op == "=":
			n, err := strconv.Atoi(t.val)
			if err != nil || n < 1 {
				return l, fmt.Errorf("nth needs a number from 1")
			}
			l.nth = n
		case t.op != "" && (t.key == "text" || t.key == "value"):
			if l.pred != "" {
				return l, fmt.Errorf("more than one check")
			}
			l.pred, l.arg, l.sub = t.key, t.val, t.op == "~"
		case t.op != "":
			return l, fmt.Errorf("unknown locator or check %s%s", t.key, t.op)
		case t.key == "count":
			if l.pred != "" || i+1 >= len(toks) || toks[i+1].op != "" {
				return l, fmt.Errorf("count needs a number")
			}
			n, err := strconv.Atoi(toks[i+1].key)
			if err != nil || n < 0 {
				return l, fmt.Errorf("count needs a number")
			}
			l.pred, l.n = "count", n
			i++
		case slices.Contains([]string{"visible", "hidden", "enabled", "disabled", "checked", "unchecked", "focused", "selected", "expanded", "collapsed"}, t.key):
			if l.pred != "" {
				return l, fmt.Errorf("more than one check")
			}
			l.pred = t.key
		default:
			return l, fmt.Errorf("unknown word %q", t.key)
		}
	}
	switch {
	case !hasLoc:
		return l, fmt.Errorf("no locator (ref=, role=, name=)")
	case l.nth > 0 && l.pred == "count":
		return l, fmt.Errorf("nth picks one element, so count does not apply")
	case l.pred == "":
		return l, fmt.Errorf("no check (visible, hidden, enabled, disabled, checked, unchecked, focused, count N, text=, value=)")
	}
	return l, nil
}

func eqOrSub(have, want string, sub bool) bool {
	if sub {
		return strings.Contains(strings.ToLower(have), strings.ToLower(want))
	}
	return have == want
}

// inside reports whether an ancestor of n has the name that in= asks for.
func (l ExpectLine) inside(n Node, byKey map[string]Node) bool {
	for k, i := n.Parent, 0; k != "" && i <= len(byKey); i++ { // the cap guards against a cycle
		p := byKey[k]
		if p.Name != "" && eqOrSub(p.Name, l.in, l.inSub) {
			return true
		}
		k = p.Parent
	}
	return false
}

// pick applies nth to the matches m, which are in document order.
func (l ExpectLine) pick(m []Node) []Node {
	switch {
	case l.nth == 0:
		return m
	case l.nth > len(m):
		return nil
	}
	return m[l.nth-1 : l.nth]
}

// matches returns the nodes the locator names, before nth. all is the
// unfiltered read, which holds the containers that in= looks for.
func (l ExpectLine) matches(nodes, all []Node, t *Table) ([]Node, error) {
	var byKey map[string]Node
	if l.in != "" {
		byKey = make(map[string]Node, len(all))
		for _, n := range all {
			byKey[n.Key] = n
		}
	}
	var out []Node
	if l.ref != "" {
		old, ok := t.Lookup(l.ref)
		if !ok {
			return nil, fmt.Errorf("unknown ref %s", l.ref)
		}
		for _, n := range nodes {
			if n.Key == old.Key {
				n.Ref = l.ref
				out = append(out, n)
			}
		}
	} else {
		out = slices.Clone(nodes)
		t.fillRefs(out)
	}
	return slices.DeleteFunc(out, func(n Node) bool {
		return (l.role != "" && n.Role != l.role) || (l.name != "" && !eqOrSub(n.Name, l.name, l.nameSub)) ||
			(l.in != "" && !l.inside(n, byKey))
	}), nil
}

// check returns "" when the line holds, else what was found.
func (l ExpectLine) check(nodes []Node, t *Table) string {
	m, err := l.matches(nodes, nodes, t)
	if err != nil {
		return err.Error()
	}
	if l.nth > 0 {
		// Count as Locate does: over the interactive matches when there are
		// any, so that nth names the same element in a click and in an expect.
		if im, err := l.matches(Filter(nodes, ModeInteractive, ""), nodes, t); err == nil && len(im) > 0 {
			m = im
		}
		total := len(m)
		if m = l.pick(m); len(m) == 0 && l.pred != "hidden" {
			return fmt.Sprintf("nth=%d, but %d elements match", l.nth, total)
		}
	}
	if l.pred == "count" {
		if len(m) == l.n {
			return ""
		}
		return fmt.Sprintf("count %d", len(m))
	}
	if l.pred == "hidden" {
		if i := slices.IndexFunc(m, func(n Node) bool { return !n.Offscreen }); i >= 0 {
			return "visible: " + found(m[i:i+1], len(m))
		}
		return ""
	}
	if len(m) == 0 {
		return "no element matches"
	}
	ok := func(n Node) bool {
		switch l.pred {
		case "visible":
			return !n.Offscreen
		case "enabled":
			return !slices.Contains(n.States, "disabled")
		case "disabled", "checked", "focused", "selected", "expanded":
			return slices.Contains(n.States, l.pred)
		case "unchecked":
			return !slices.Contains(n.States, "checked")
		case "collapsed":
			return !slices.Contains(n.States, "expanded")
		case "text":
			return eqOrSub(n.Name, l.arg, l.sub) || eqOrSub(n.Value, l.arg, l.sub)
		}
		return eqOrSub(n.Value, l.arg, l.sub) // value
	}
	if slices.ContainsFunc(m, ok) {
		return ""
	}
	return found(m[:1], len(m))
}

func found(m []Node, total int) string {
	s := line(m[0])
	if total > 1 {
		s += fmt.Sprintf(" (+%d more)", total-1)
	}
	return s
}

// CheckExpect reads src once, after the action, and checks every line. It
// returns the report text and whether every line held. It never polls: Act
// has already waited for the tree to settle.
func CheckExpect(ctx context.Context, src Source, t *Table, lines []ExpectLine) (string, bool) {
	nodes, err := src.Nodes(ctx)
	if err != nil {
		return fmt.Sprintf("expect: FAILED %s: cannot read the screen: %v", lines[0].Raw, err), false
	}
	nodes = Filter(nodes, ModeFull, "")
	var fails []string
	for _, l := range lines {
		if f := l.check(nodes, t); f != "" {
			fails = append(fails, fmt.Sprintf("expect: FAILED %s: %s", l.Raw, f))
		}
	}
	if len(fails) == 0 {
		return "expect: ok", true
	}
	return strings.Join(fails, "\n"), false
}
