package agent

import (
	"reflect"
	"testing"
)

func TestFindPhrase(t *testing.T) {
	// tesseract TSV at scale 2: two lines; "pouers" is a misread of "powers"
	tsv := "level\tpage_num\tblock_num\tpar_num\tline_num\tword_num\tleft\ttop\twidth\theight\tconf\ttext\n" +
		"4\t1\t1\t1\t1\t0\t20\t40\t400\t30\t-1\t\n" +
		"5\t1\t1\t1\t1\t1\t20\t42\t100\t24\t95\tthe\n" +
		"5\t1\t1\t1\t1\t2\t140\t42\t120\t24\t95\tcurrent\n" +
		"5\t1\t1\t1\t1\t3\t280\t42\t80\t24\t95\tthat\n" +
		"4\t1\t1\t1\t2\t0\t20\t80\t400\t30\t-1\t\n" +
		"5\t1\t1\t1\t2\t1\t20\t82\t120\t24\t95\tpouers,\n" +
		"5\t1\t1\t1\t2\t2\t160\t82\t80\t24\t95\tyour\n" +
		"5\t1\t1\t1\t2\t3\t260\t82\t80\t24\t95\tthat\n"
	words := parseWords(tsv, 2, 1000, 0)
	boxes, _ := findPhrase(words, "current that powers", 0)
	if want := [][4]int{{1070, 20, 110, 15}, {1010, 40, 60, 15}}; !reflect.DeepEqual(boxes, want) {
		t.Fatalf("boxes %v, want %v", boxes, want)
	}
	if boxes, _ := findPhrase(words, "that", 2); !reflect.DeepEqual(boxes, [][4]int{{1130, 40, 40, 15}}) {
		t.Fatalf("second that: %v", boxes)
	}
	if boxes, near := findPhrase(words, "solar panels", 0); boxes != nil || near == "" {
		t.Fatalf("missing words: %v %q", boxes, near)
	}
}
