package desktop

import (
	"encoding/binary"
	"os"
	"slices"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"github.com/hexadecimil/offstage/internal/screen"
)

// uinput requests (linux/uinput.h).
const (
	uiSetEvBit   = 0x40045564
	uiSetKeyBit  = 0x40045565
	uiDevSetup   = 0x405c5503
	uiDevCreate  = 0x5501
	uiDevDestroy = 0x5502
	evSyn        = 0
	evKey        = 1
)

type uinputSetup struct {
	Bus, Vendor, Product, Version uint16
	Name                          [80]byte
	FFEffectsMax                  uint32
}

// Hotkey presses key combinations on a new uinput keyboard. Hyprland sees
// them as typed on a real keyboard, so the human's own shortcuts run (Key
// sends to one window and skips them). The keys go to the focused window
// when no shortcut matches.
func (d Desktop) Hotkey(combos []string) error {
	if err := d.session(); err != nil {
		return err
	}
	var all [][]uint16
	for _, c := range combos {
		codes, err := hotkeyCodes(c)
		if err != nil {
			return err
		}
		all = append(all, codes)
	}
	if out, err := d.H.Request(d.hotkeyRuleCmd()); err != nil || strings.Contains(strings.ToLower(out), "error") {
		return screen.Errf(screen.CodeHyprland, "", "clear kb_options of %s: %v %s", HotkeyDevice, err, out)
	}
	f, err := os.OpenFile("/dev/uinput", os.O_WRONLY|syscall.O_NONBLOCK, 0)
	if err != nil {
		return screen.Errf(screen.CodeUnsupported, "add the human to the input group, or a udev rule for /dev/uinput", "%v", err)
	}
	defer f.Close()
	ioctl := func(req, arg uintptr) error {
		if _, _, e := syscall.Syscall(syscall.SYS_IOCTL, f.Fd(), req, arg); e != 0 {
			return e
		}
		return nil
	}
	// a full key range: libinput and udev take only a real-looking keyboard
	err = ioctl(uiSetEvBit, evKey)
	for k := uintptr(1); k < 249 && err == nil; k++ {
		err = ioctl(uiSetKeyBit, k)
	}
	setup := uinputSetup{Bus: 0x06, Vendor: 0x1d6b, Product: 0x0105, Version: 1} // BUS_VIRTUAL
	copy(setup.Name[:], HotkeyDevice)
	if err == nil {
		err = ioctl(uiDevSetup, uintptr(unsafe.Pointer(&setup)))
	}
	if err == nil {
		err = ioctl(uiDevCreate, 0)
	}
	if err != nil {
		return screen.Errf(screen.CodeUnsupported, "", "uinput keyboard: %v", err)
	}
	defer ioctl(uiDevDestroy, 0)
	if err := d.waitKeyboard(); err != nil {
		return err
	}
	emit := func(typ, code uint16, value int32) error {
		var ev [24]byte // struct input_event on 64-bit: timeval, type, code, value
		binary.LittleEndian.PutUint16(ev[16:], typ)
		binary.LittleEndian.PutUint16(ev[18:], code)
		binary.LittleEndian.PutUint32(ev[20:], uint32(value))
		_, err := f.Write(ev[:])
		return err
	}
	press := func(code uint16, down bool) error {
		v := int32(0)
		if down {
			v = 1
		}
		if err := emit(evKey, code, v); err != nil {
			return err
		}
		if err := emit(evSyn, 0, 0); err != nil {
			return err
		}
		time.Sleep(15 * time.Millisecond)
		return nil
	}
	for _, codes := range all {
		for _, c := range codes {
			if err := press(c, true); err != nil {
				return screen.Errf(screen.CodeUnsupported, "", "uinput keyboard: %v", err)
			}
		}
		for _, c := range slices.Backward(codes) {
			if err := press(c, false); err != nil {
				return screen.Errf(screen.CodeUnsupported, "", "uinput keyboard: %v", err)
			}
		}
		time.Sleep(50 * time.Millisecond)
	}
	time.Sleep(100 * time.Millisecond) // let Hyprland read the last release before the device goes
	return nil
}

// waitKeyboard waits until Hyprland lists the hotkey keyboard: keys sent
// before that are lost.
func (d Desktop) waitKeyboard() error {
	var devs struct {
		Keyboards []struct{ Name string } `json:"keyboards"`
	}
	for deadline := time.Now().Add(2 * time.Second); time.Now().Before(deadline); time.Sleep(50 * time.Millisecond) {
		if d.H.RequestJSON("devices", &devs) == nil && slices.ContainsFunc(devs.Keyboards, func(k struct{ Name string }) bool { return k.Name == HotkeyDevice }) {
			return nil
		}
	}
	return screen.Errf(screen.CodeHyprland, "", "Hyprland did not list the %s keyboard within 2s", HotkeyDevice)
}
