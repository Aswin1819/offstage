package perceive

import "testing"

const tsvHead = "level\tpage_num\tblock_num\tpar_num\tline_num\tword_num\tleft\ttop\twidth\theight\tconf\ttext\n"

func TestParseWordsSplitsWideGaps(t *testing.T) {
	tsv := tsvHead +
		"5\t1\t1\t1\t1\t1\t10\t10\t40\t10\t90\tbeta\n" +
		"5\t1\t1\t1\t1\t2\t200\t10\t40\t10\t90\talpha\n" +
		"5\t1\t1\t1\t1\t3\t245\t10\t40\t10\t90\tdocs\n"
	got := parseWords([]byte(tsv), sparseMinConf, true)
	if len(got) != 2 || got[0].Name != "beta" || got[1].Name != "alpha docs" {
		t.Fatalf("split: %+v", got)
	}
	if got := parseWords([]byte(tsv), sparseMinConf, false); len(got) != 1 {
		t.Fatalf("no split: %+v", got)
	}
}

func TestParseWordsDropsIconNoise(t *testing.T) {
	tsv := tsvHead +
		"5\t1\t1\t1\t1\t1\t10\t10\t10\t10\t90\t@\n" +
		"5\t1\t2\t1\t1\t1\t10\t50\t10\t10\t40\t7\n" +
		"5\t1\t3\t1\t1\t1\t10\t90\t10\t10\t90\ta\n" +
		"5\t1\t4\t1\t1\t1\t10\t130\t40\t10\t35\tTrash\n"
	got := parseWords([]byte(tsv), sparseMinConf, true)
	if len(got) != 2 || got[0].Name != "a" || got[1].Name != "Trash" {
		t.Fatalf("got %+v", got)
	}
}

func TestMergeWordsAddsOnlyNewBoxes(t *testing.T) {
	base := []Node{{Name: "beta", X: 50, Y: 50, W: 40, H: 10}}
	extra := []Node{
		{Name: "bota", X: 52, Y: 50, W: 40, H: 10},
		{Name: "alpha", X: 200, Y: 50, W: 40, H: 10},
	}
	got := mergeWords(base, extra)
	if len(got) != 2 || got[1].Name != "alpha" {
		t.Fatalf("got %+v", got)
	}
}

func TestUncovered(t *testing.T) {
	tree := []Node{
		{Key: "1", Role: "button", Name: "Edit", X: 50, Y: 10, W: 40, H: 20},
		{Key: "2", Role: "menuitem", Name: "View", X: 100, Y: 10, W: 40, H: 20},
		{Key: "3", Role: "table cell", Name: "Trash", X: 50, Y: 100, W: 80, H: 20},
		{Key: "4", Role: "button", Name: "Far", X: 500, Y: 500, W: 40, H: 20, Offscreen: true},
	}
	words := []Node{
		{Key: "ocr:0", Name: "Edit View", X: 75, Y: 10, W: 90, H: 12},
		{Key: "ocr:1", Name: "Trash", X: 50, Y: 100, W: 40, H: 12},
		{Key: "ocr:2", Name: "beta", X: 300, Y: 300, W: 40, H: 12},
		{Key: "ocr:3", Name: "Far", X: 500, Y: 500, W: 40, H: 12},
	}
	got := uncovered(tree, words)
	want := []string{"ocr:1", "ocr:2", "ocr:3"}
	if len(got) != len(want) {
		t.Fatalf("got %+v", got)
	}
	for i, k := range want {
		if got[i].Key != k {
			t.Fatalf("got %+v, want keys %v", got, want)
		}
	}
}

func TestFilterInteractiveKeepsOCR(t *testing.T) {
	nodes := []Node{{Key: "g", Role: "generic"}, {Key: "ocr:0", Role: "text", Name: "beta"}}
	if got := Filter(nodes, ModeInteractive, ""); len(got) != 1 || got[0].Key != "ocr:0" {
		t.Fatalf("got %+v", got)
	}
}
