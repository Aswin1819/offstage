package perceive

import "testing"

func TestJoinText(t *testing.T) {
	got := joinText([]textPart{
		{"h", "heading", "Efficiency"},
		{"p", "paragraph", "the record set by"}, {"p", "paragraph", "Fraunhofer ISE"}, {"p", "paragraph", ", with a cell."}, {"p", "paragraph", "["}, {"p", "paragraph", "66"}, {"p", "paragraph", "]"},
		{"q", "paragraph", "  next  para "},
	})
	if want := "# Efficiency\nthe record set by Fraunhofer ISE, with a cell. [66]\nnext para"; got != want {
		t.Fatalf("got %q\nwant %q", got, want)
	}
}

func TestPickTop(t *testing.T) {
	a, b := atspiRef{Path: "/a"}, atspiRef{Path: "/b"}
	tops := []textNode{{a, "(2) Feed | LinkedIn - Google Chrome"}, {b, "Inbox"}, {atspiRef{Path: "/c"}, ""}}
	if r, ok := pickTop(tops, "(1) Feed | LinkedIn - Google Chrome"); !ok || r != a {
		t.Fatalf("the count in front changed: %v %v", r, ok)
	}
	if r, ok := pickTop(tops, "Inbox - Google Chrome"); !ok || r != b {
		t.Fatalf("prefix: %v %v", r, ok)
	}
	if r, ok := pickTop([]textNode{{a, "x"}, {b, ""}}, "anything"); !ok || r != a {
		t.Fatal("the single named window must match")
	}
}
