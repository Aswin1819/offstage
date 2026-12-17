package cli

import (
	"testing"

	"github.com/hexadecimil/offstage/internal/hypr"
)

func TestMozLz4(t *testing.T) {
	in := append([]byte("mozLz40\x00\x09\x00\x00\x00"), 0x32, 'a', 'b', 'c', 3, 0)
	got, err := mozLz4(in)
	if err != nil || string(got) != "abcabcabc" {
		t.Fatalf("mozLz4 = %q, %v", got, err)
	}
	if _, err := mozLz4(append([]byte("mozLz40\x00\x09\x00\x00\x00"), 0x32, 'a', 'b', 'c', 9, 0)); err == nil {
		t.Error("bad offset decoded")
	}
}

func TestFirefoxMatchTitle(t *testing.T) {
	w := hypr.Client{Title: "(3) Chat | Microsoft Teams — Mozilla Firefox"}
	if !hasShown(w, "(10) Chat | Microsoft Teams") || hasShown(w, "Gmail") {
		t.Error("title match")
	}
}
