package desktop

import (
	"fmt"
	"strings"

	"github.com/hexadecimil/offstage/internal/screen"
)

// HotkeyDevice names the keyboard that Hotkey creates. Hyprland gives it an
// empty kb_options, so a swap such as altwin:ctrl_alt_win does not apply.
const HotkeyDevice = "offstage-hotkey"

// hotkeyMods are the evdev codes of the left modifiers.
var hotkeyMods = map[string]uint16{"ctrl": 29, "control": 29, "shift": 42, "alt": 56, "super": 125, "win": 125, "meta": 125}

// hotkeyKeys are the evdev codes of the keys that Hotkey can press.
var hotkeyKeys = func() map[string]uint16 {
	m := map[string]uint16{
		"return": 28, "enter": 28, "escape": 1, "tab": 15, "backspace": 14, "delete": 111, "insert": 110,
		"home": 102, "end": 107, "page_up": 104, "page_down": 109,
		"left": 105, "right": 106, "up": 103, "down": 108, "print": 99,
		"space": 57, "minus": 12, "equal": 13, "comma": 51, "period": 52, "slash": 53,
		"semicolon": 39, "apostrophe": 40, "bracketleft": 26, "bracketright": 27, "backslash": 43, "grave": 41,
		"f11": 87, "f12": 88, "0": 11,
	}
	for i, row := range []string{"qwertyuiop", "asdfghjkl", "zxcvbnm"} {
		for j, r := range row {
			m[string(r)] = uint16([]int{16, 30, 44}[i] + j)
		}
	}
	for i := 1; i <= 9; i++ {
		m[fmt.Sprint(i)] = uint16(1 + i)
	}
	for i := 1; i <= 10; i++ {
		m[fmt.Sprintf("f%d", i)] = uint16(58 + i)
	}
	return m
}()

// hotkeyCodes turns a combination such as alt+shift+2 into evdev codes:
// the modifiers first, the key last.
func hotkeyCodes(combo string) ([]uint16, error) {
	parts := strings.Split(strings.ToLower(combo), "+")
	var codes []uint16
	for _, p := range parts[:len(parts)-1] {
		c, ok := hotkeyMods[strings.TrimSpace(p)]
		if !ok {
			return nil, screen.Errf(screen.CodeUnsupported, "ctrl, shift, alt or super", "bad modifier %q in %q", p, combo)
		}
		codes = append(codes, c)
	}
	c, ok := hotkeyKeys[strings.TrimSpace(parts[len(parts)-1])]
	if !ok {
		return nil, screen.Errf(screen.CodeUnsupported, "a letter, a digit, F1-F12 or a name such as Return", "bad key in %q", combo)
	}
	return append(codes, c), nil
}

// hotkeyRuleCmd is the IPC request that clears kb_options for the hotkey
// keyboard, so that its codes mean what they name.
func (d Desktop) hotkeyRuleCmd() string {
	if d.D.Mode() == "lua" {
		return fmt.Sprintf(`eval hl.device({ name = "%s", kb_options = "" })`, HotkeyDevice)
	}
	return fmt.Sprintf("keyword device[%s]:kb_options ", HotkeyDevice)
}
