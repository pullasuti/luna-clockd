package hw

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unsafe"

	"golang.org/x/sys/unix"
)

// The Echo Dot 2's buttons and microphone cut. They are not the clock's:
// three input devices share four buttons, the mute is a momentary button the
// keypad driver acts on itself, and the codes are others. Key codes and the
// mute line are techo5-dot's findings (docs/hardware.md, MIT) and
// EchoLocal's (internal/hardware/buttons, internal/hardware/privacy, MIT).
const (
	// Linux key codes of the Dot's buttons. On Dot #1 under techo5 Linux the
	// key capability bits read: mtk-kpd (event1) carries 113, 114 and 138;
	// gpio-keys "keys" (event2) carries 114 and 115; ACCDET (event0) none.
	KeyDotMute       = 113 // KEY_MUTE: the microphone mute button (the driver cuts the line; see PrivacyState)
	KeyDotVolumeDown = 114
	KeyDotVolumeUp   = 115
	KeyDotAction     = 138 // KEY_HELP: the action button, the clock's play button

)

// DotKeys: every code the Dot's buttons come as.
var DotKeys = []uint16{KeyDotMute, KeyDotVolumeDown, KeyDotVolumeUp, KeyDotAction}

// privacyState is the only file in the amz_privacy directory that is ever
// read. power_button_state next to it must never be opened: the driver has
// no GPIO behind it and reading it crashes the kernel (watchdog reboot).
const privacyState = "/sys/devices/soc/10010000.keypad/amz_privacy/privacy_state"

// PrivacyState reports whether the Echo Dot 2's microphone line is cut by
// the hardware mute (the keypad driver's amz_privacy, "1" = cut). The mute
// button acts on it by itself; a cut shows about 300 ms after the press, a
// release at once.
func PrivacyState() (bool, error) {
	b, err := os.ReadFile(privacyState)
	if err != nil {
		return false, err
	}
	return strings.TrimSpace(string(b)) == "1", nil
}

// KeyDevices lists the input devices (/dev/input/eventN) that report any of
// the codes, by their key capability bits (EVIOCGBIT): which device a button
// sits on is a question about the board, and on the Dot a volume key sits on
// two devices at once.
func KeyDevices(codes ...uint16) ([]string, error) {
	paths, err := filepath.Glob("/dev/input/event*")
	if err != nil {
		return nil, err
	}
	sort.Strings(paths)
	var devs []string
	var errs []error
	for _, p := range paths {
		has, err := reportsKeys(p, codes...)
		if err != nil {
			errs = append(errs, fmt.Errorf("%s: %w", p, err))
			continue
		}
		if has {
			devs = append(devs, p)
		}
	}
	if len(devs) == 0 && len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return devs, nil
}

// InputName is an input device's name (sysfs), "" without one: for the log.
func InputName(dev string) string {
	if _, base := filepath.Split(dev); strings.HasPrefix(base, "event") {
		if b, err := os.ReadFile("/sys/class/input/" + base + "/device/name"); err == nil {
			return strings.TrimSpace(string(b))
		}
	}
	return ""
}

// reportsKeys: the device's EV_KEY capability covers any of the codes.
func reportsKeys(dev string, codes ...uint16) (bool, error) {
	f, err := os.Open(dev)
	if err != nil {
		return false, err
	}
	defer f.Close()
	var bits [96]byte // KEY_MAX 0x2ff -> 768 bits
	// EVIOCGBIT(EV_KEY, len) = _IOC(_IOC_READ, 'E', 0x20 + EV_KEY, len); the
	// generic _IOC layout on 32-bit ARM (EABI) and aarch64 alike (uintptr:
	// the direction is bit 31). The kernel hands the bits in the caller's
	// own long layout (compat conversions included): bytes are bytes.
	req := uintptr(2)<<30 | uintptr(len(bits))<<16 | uintptr('E')<<8 | 0x21
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, f.Fd(), req, uintptr(unsafe.Pointer(&bits[0]))); e != 0 {
		return false, e
	}
	for _, c := range codes {
		if int(c) < len(bits)*8 && bits[c/8]&(1<<(c%8)) != 0 {
			return true, nil
		}
	}
	return false, nil
}
