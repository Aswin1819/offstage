package perceive

import (
	"context"
	"slices"
	"strings"
	"testing"
)

// twoForms is a page with the same field and button in two named forms.
func twoForms() []Node {
	return []Node{
		{Key: "root", Role: "RootWebArea", Name: "Checkout"},
		{Key: "ship", Parent: "root", Role: "form", Name: "Shipping"},
		{Key: "s1", Parent: "ship", Role: "textbox", Name: "Street"},
		{Key: "s2", Parent: "ship", Role: "button", Name: "Save"},
		{Key: "bill", Parent: "root", Role: "form", Name: "Billing"},
		{Key: "row", Parent: "bill", Role: "generic"},
		{Key: "b1", Parent: "row", Role: "textbox", Name: "Street"},
		{Key: "b2", Parent: "row", Role: "button", Name: "Save"},
	}
}

func locate(t *testing.T, nodes []Node, loc string) ([]Node, []string) {
	t.Helper()
	l, err := ParseLoc(loc)
	if err != nil {
		t.Fatal(err)
	}
	got, near, err := Locate(context.Background(), &fakeSource{name: "cdp", reads: [][]Node{nodes}}, NewTable(), l)
	if err != nil {
		t.Fatal(err)
	}
	return got, near
}

func TestLocateInAndNth(t *testing.T) {
	for loc, want := range map[string]string{
		`role=button name="Save" in="Billing"`:       "b2",
		`role=button name="Save" in~"ship"`:          "s2",
		`role=button name="Save" nth=1`:              "s2",
		`role=button name="Save" nth=2`:              "b2",
		`role=textbox in="Checkout" nth=2`:           "b1",
		`role=textbox name="Street" in="Billing"`:    "b1",
		`nth=1 in="Billing" role=button name~"save"`: "b2",
	} {
		if got, _ := locate(t, twoForms(), loc); len(got) != 1 || got[0].Key != want {
			t.Errorf("%s: %+v, want %s", loc, got, want)
		}
	}
	if got, _ := locate(t, twoForms(), `name="Save" in="Nowhere"`); len(got) != 0 {
		t.Errorf("in= a missing container matched %+v", got)
	}
}

// An ambiguous or too large pick tells the caller how to name each match.
func TestLocateAmbiguousNamesTheGroups(t *testing.T) {
	got, _ := locate(t, twoForms(), `role=button name="Save"`)
	want := []string{`nth=1 button "Save" in="Shipping"`, `nth=2 button "Save" in="Billing"`}
	if c := Candidates(got); !slices.Equal(c, want) {
		t.Errorf("candidates %q, want %q", c, want)
	}
	got, near := locate(t, twoForms(), `role=button name="Save" nth=3`)
	if len(got) != 0 || !slices.Equal(near, want) {
		t.Errorf("nth=3: got %+v near %q", got, near)
	}
}

func TestLocateParentCycle(t *testing.T) {
	nodes := []Node{{Key: "a", Parent: "b", Role: "button", Name: "A"}, {Key: "b", Parent: "a", Role: "button", Name: "A"}}
	if got, _ := locate(t, nodes, `name="A" in="Z"`); len(got) != 0 {
		t.Errorf("got %+v", got)
	}
	locate(t, nodes, `name="A"`) // nameGroups ends too
}

func TestParseNthAndInErrors(t *testing.T) {
	for _, s := range []string{`name="A" nth=0`, `name="A" nth=x`, `name="A" nth~2`, `name="A" in=""`, `nth=2`, `in="A"`} {
		if _, err := ParseLoc(s); err == nil {
			t.Errorf("%s: no error", s)
		}
	}
	if _, err := ParseExpect(`role=button nth=2 count 3`); err == nil {
		t.Error("nth with count: no error")
	}
}

// expect reads every node, a click reads the interactive ones first. nth must
// name the same element in both.
func TestExpectNthCountsAsLocate(t *testing.T) {
	nodes := []Node{
		{Key: "t1", Role: "StaticText", Name: "Save"},
		{Key: "k1", Role: "button", Name: "Save"},
		{Key: "t2", Role: "StaticText", Name: "Save"},
		{Key: "k2", Role: "button", Name: "Save", States: []string{"disabled"}},
	}
	for line, ok := range map[string]bool{
		`name="Save" nth=1 enabled`:  true,
		`name="Save" nth=2 disabled`: true,
		`name="Save" nth=2 enabled`:  false,
		`name="Save" nth=3 visible`:  false,
		`name="Save" nth=3 hidden`:   true,
	} {
		lines, err := ParseExpect(line)
		if err != nil {
			t.Fatal(err)
		}
		if report, got := CheckExpect(context.Background(), &fakeSource{name: "cdp", reads: [][]Node{nodes}}, NewTable(), lines); got != ok {
			t.Errorf("%s: %v (%s)", line, got, report)
		}
	}
	if got, _ := locate(t, nodes, `name="Save" nth=2`); len(got) != 1 || got[0].Key != "k2" {
		t.Errorf("Locate nth=2 = %+v", got)
	}
}

func TestNearestRanksBySimilarity(t *testing.T) {
	var nodes []Node
	for _, n := range []string{"Home", "About", "Prices", "Docs", "Blog", "Careers", "Press", "Legal", "Help", "Sign in to your account", "Sign up"} {
		nodes = append(nodes, Node{Key: n, Role: "link", Name: n})
	}
	_, near := locate(t, nodes, `role=link name="Sign in"`)
	if len(near) != maxNear || near[0] != `link "Sign in to your account"` || near[1] != `link "Sign up"` {
		t.Errorf("near = %q", near)
	}
	// The wrong role: the name still helps.
	if _, near = locate(t, nodes, `role=button name="Sign up"`); len(near) == 0 || near[0] != `link "Sign up"` {
		t.Errorf("wrong role: near = %q", near)
	}
}

func TestNearMisses(t *testing.T) {
	tb := NewTable()
	tb.Assign([]Node{{Key: "1", Role: "button", Name: "Save changes", Y: 2}, {Key: "2", Role: "button", Name: "Cancel", Y: 1}, {Key: "3", Role: "link", Name: "Settings", Y: 3}})
	for expr, want := range map[string]string{
		`(?i)^save chnges$`: `button "Save changes"`,
		`Setings`:           `link "Settings"`,
		`zzzz`:              "",
		`.*`:                "",
	} {
		if got := strings.Join(NearMisses(tb, expr), ", "); got != want {
			t.Errorf("%s: %q, want %q", expr, got, want)
		}
	}
}
