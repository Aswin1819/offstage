//go:build !linux

package desktop

import "github.com/hexadecimil/offstage/internal/screen"

// Hotkey needs uinput: Linux only.
func (d Desktop) Hotkey(combos []string) error {
	return screen.Errf(screen.CodeUnsupported, "", "hotkey needs Linux uinput")
}
