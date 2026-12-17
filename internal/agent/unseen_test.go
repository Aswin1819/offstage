package agent

import (
	"net"
	"strings"
	"testing"
)

func TestOverlayUnseen(t *testing.T) {
	a, b := net.Pipe()
	defer a.Close()
	go func() {
		buf := make([]byte, 4096)
		for {
			if _, err := b.Read(buf); err != nil {
				return
			}
		}
	}()
	o := &Overlay{conn: a}
	o.Say("I opened **Settings** and turned on Bluetooth.")
	view := strings.Join([]string{
		`[e1] button "Bluetooth" (100,40)`,
		`[o2] text "I opened Settings and" (900,700)`,
		`[o3] text "turned on Bluetooth." (900,720)`,
		`[o4] text "Bluetooth" (120,90)`,
		`[o5] text "Devices nearby" (120,120)`,
	}, "\n")
	got := o.Unseen(view)
	if strings.Contains(got, "opened Settings") || strings.Contains(got, "turned on") {
		t.Fatalf("bubble text kept:\n%s", got)
	}
	for _, want := range []string{`[e1] button "Bluetooth"`, `[o4] text "Bluetooth"`, `[o5] text "Devices nearby"`} {
		if !strings.Contains(got, want) {
			t.Fatalf("app text %q dropped:\n%s", want, got)
		}
	}
	if (*Overlay)(nil).Unseen(view) != view {
		t.Fatal("nil overlay must keep the view")
	}
}
