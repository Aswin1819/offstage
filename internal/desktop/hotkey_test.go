package desktop

import (
	"slices"
	"testing"
)

func TestHotkeyCodes(t *testing.T) {
	for combo, want := range map[string][]uint16{
		"alt+shift+3":  {56, 42, 4},
		"Alt+Shift+F":  {56, 42, 33},
		"super+Return": {125, 28},
		"ctrl+F12":     {29, 88},
		"0":            {11},
	} {
		got, err := hotkeyCodes(combo)
		if err != nil || !slices.Equal(got, want) {
			t.Errorf("%s: got %v, %v; want %v", combo, got, err, want)
		}
	}
	for _, bad := range []string{"hyper+a", "alt+F13", "alt+"} {
		if _, err := hotkeyCodes(bad); err == nil {
			t.Errorf("%s: no error", bad)
		}
	}
}
