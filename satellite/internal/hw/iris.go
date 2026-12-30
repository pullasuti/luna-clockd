package hw

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// The Smart Clock with Alexa's buttons, mute switch and LED class device.
// Its buttons are not the Essential's gpio_keypad (ReadKeys): the stock
// kernel exports each line under /sys/class/gpio and reports none of them on
// an input device (its event0 is the accelerometer), so clockd polls the
// value files itself, from one goroutine, on files kept open. A button reads
// "1" while it is up and "0" while it is down; nothing is ever written to a
// button's GPIO. The GPIO numbers and the levels were read off a unit.
//
// The mute is a switch on a line the stock's g-sensor driver leaves as an
// output; the stock's own button program turns it to an input before it
// reads it, and so does clockd: the direction is set to "in" once, when the
// files are opened, the one write made to a GPIO, and the value is only ever
// read. Which level means "muted" is not verified (IrisMutedLevel).

// The Smart Clock with Alexa's GPIOs, as the stock kernel numbers them.
const (
	IrisGPIOAlarm      = 411 // the alarm button
	IrisGPIOVolumeDown = 417
	IrisGPIOVolumeUp   = 418
	IrisGPIOMute       = 500 // the microphone mute switch
	IrisGPIOAction     = 504 // the play/pause (action) button
)

// IrisMutedLevel is what the mute switch's value file reads while the
// microphones are muted. NOT VERIFIED: the line read "1" on a unit whose
// microphones were live, which fits, but the muted position was not seen.
// The reader logs the raw level at start and on every change, so the first
// flip on a device settles it.
const IrisMutedLevel = "0"

// irisButtons: the four buttons with the clock's key codes they report as,
// in the order they are read.
var irisButtons = [...]struct {
	gpio int
	code uint16
	name string
}{
	{IrisGPIOVolumeDown, KeyVolumeDown, "volume down"},
	{IrisGPIOVolumeUp, KeyVolumeUp, "volume up"},
	{IrisGPIOAction, KeyPlay, "action"},
	{IrisGPIOAlarm, KeyAlarm, "alarm"},
}

// What a GPIO's value file reads.
const (
	gpioLow  = "0"
	gpioHigh = "1"
)

// gpioLine is one exported GPIO: its directory and its value file, kept open
// and read with pread from offset 0.
type gpioLine struct {
	gpio int
	dir  string
	f    *os.File
}

// openGPIOLine opens the value file of gpio under root (/sys/class/gpio on
// the device). A missing directory or file is an error naming the GPIO.
func openGPIOLine(root string, gpio int) (*gpioLine, error) {
	dir := filepath.Join(root, "gpio"+strconv.Itoa(gpio))
	f, err := os.Open(filepath.Join(dir, "value"))
	if err != nil {
		return nil, fmt.Errorf("gpio %d: %w", gpio, err)
	}
	return &gpioLine{gpio: gpio, dir: dir, f: f}, nil
}

func (l *gpioLine) close() error { return l.f.Close() }

// level reads the value once: "0" or "1", without allocating (the steady
// state of a loop that runs 50 times a second). sysfs answers a read past
// the end with EOF, which ReadAt hands back with the bytes it got.
func (l *gpioLine) level() (string, error) {
	var buf [4]byte
	n, err := l.f.ReadAt(buf[:], 0)
	if err != nil && !errors.Is(err, io.EOF) {
		return "", fmt.Errorf("gpio %d: %w", l.gpio, err)
	}
	switch {
	case n >= 1 && buf[0] == '0':
		return gpioLow, nil
	case n >= 1 && buf[0] == '1':
		return gpioHigh, nil
	}
	return "", fmt.Errorf("gpio %d: value %q, want 0 or 1", l.gpio, strings.TrimSpace(string(buf[:n])))
}

// setInput makes the line an input if it is not one, and reports what its
// direction file read before ("in" when nothing was written). For the mute
// switch only: the one write clockd makes to a GPIO. The value is never
// written. A line that will not become an input is an error: its value would
// be what the driver drives, not where the switch is.
func (l *gpioLine) setInput() (was string, err error) {
	path := filepath.Join(l.dir, "direction")
	b, err := os.ReadFile(path)
	if err != nil {
		return "", fmt.Errorf("gpio %d: direction: %w", l.gpio, err)
	}
	was = strings.TrimSpace(string(b))
	if was == "in" {
		return was, nil
	}
	if err := os.WriteFile(path, []byte("in\n"), 0); err != nil {
		return was, fmt.Errorf("gpio %d: direction: %w", l.gpio, err)
	}
	if b, err = os.ReadFile(path); err != nil {
		return was, fmt.Errorf("gpio %d: direction: %w", l.gpio, err)
	}
	if now := strings.TrimSpace(string(b)); now != "in" {
		return was, fmt.Errorf("gpio %d: direction reads %q after writing in", l.gpio, now)
	}
	return was, nil
}

// debounced is a line's level as taken for true: a new level counts once two
// reads in a row agree, so a bounce, or a change and change-back between two
// reads, is noise. stable is the level in effect, prev the last read.
type debounced struct {
	stable, prev string
}

// take reads v and reports whether the level in effect changed to it.
func (d *debounced) take(v string) bool {
	switch {
	case v == d.stable:
		d.prev = v
	case v == d.prev: // the second read of a change
		d.stable, d.prev = v, v
		return true
	default: // the first read of a change: the next read decides
		d.prev = v
	}
	return false
}

// irisKey is a button: its line, the key code it reports as, and whether a
// press counts.
type irisKey struct {
	line  *gpioLine
	code  uint16
	level debounced
	armed bool // false while a button that was down when the files were opened is still down: no press of clockd's, so no release either
}

// poll reads the button and returns its key event, if it has one: a press
// (Value 1) or a release (0), never a repeat (the reader repeats by itself).
func (b *irisKey) poll() (KeyEvent, bool, error) {
	v, err := b.line.level()
	if err != nil {
		return KeyEvent{}, false, err
	}
	if !b.level.take(v) {
		return KeyEvent{}, false, nil
	}
	if !b.armed { // a button held when the files were opened is let go: the next press counts
		b.armed = true
		return KeyEvent{}, false, nil
	}
	value := int32(0) // high: released
	if v == gpioLow {
		value = 1 // low: pressed
	}
	return KeyEvent{Code: b.code, Value: value}, true, nil
}

// IrisKeys is the Smart Clock with Alexa's buttons and mute switch opened for
// polling (OpenIrisKeys): their value files kept open.
type IrisKeys struct {
	buttons    []irisKey
	mute       *gpioLine
	muteLevel  debounced
	muteDirWas string
}

// OpenIrisKeys opens the Smart Clock with Alexa's buttons and mute switch
// under root (/sys/class/gpio on the device). The mute's direction is set to
// "in" if it is not (MuteDirection says what it was). A button that is down
// now is left alone until it is released. A missing line or an unreadable
// file is an error naming the GPIO, and nothing stays open.
func OpenIrisKeys(root string) (*IrisKeys, error) {
	k := new(IrisKeys)
	fail := func(err error) (*IrisKeys, error) {
		k.Close()
		return nil, err
	}
	for _, b := range irisButtons {
		l, err := openGPIOLine(root, b.gpio)
		if err != nil {
			return fail(err)
		}
		k.buttons = append(k.buttons, irisKey{line: l, code: b.code})
		key := &k.buttons[len(k.buttons)-1]
		if key.level.stable, err = l.level(); err != nil {
			return fail(err)
		}
		key.level.prev, key.armed = key.level.stable, key.level.stable == gpioHigh
	}
	m, err := openGPIOLine(root, IrisGPIOMute)
	if err != nil {
		return fail(err)
	}
	k.mute = m
	if k.muteDirWas, err = m.setInput(); err != nil {
		return fail(err)
	}
	if k.muteLevel.stable, err = m.level(); err != nil {
		return fail(err)
	}
	k.muteLevel.prev = k.muteLevel.stable
	return k, nil
}

// Describe names the lines for the log: the buttons with their GPIOs, and
// the mute switch.
func (k *IrisKeys) Describe() string {
	var s []string
	for _, b := range irisButtons {
		s = append(s, "gpio"+strconv.Itoa(b.gpio)+" "+b.name)
	}
	return strings.Join(s, ", ") + "; mute switch gpio" + strconv.Itoa(IrisGPIOMute)
}

// Mute is the mute switch's level taken for true: the raw value of its file
// ("0" or "1") and whether that counts as muted (IrisMutedLevel).
func (k *IrisKeys) Mute() (level string, muted bool) {
	return k.muteLevel.stable, k.muteLevel.stable == IrisMutedLevel
}

// MuteDirection is what the mute line's direction file read when the files
// were opened: "in", or the output clockd set it from.
func (k *IrisKeys) MuteDirection() string { return k.muteDirWas }

// Poll reads every line once and returns the buttons' key events (presses and
// releases, in the order the buttons are read) and whether the mute switch's
// level changed since the last poll (Mute has it). A read that fails is the
// error, and nothing of that poll counts.
func (k *IrisKeys) Poll() (events []KeyEvent, muteChanged bool, err error) {
	for i := range k.buttons {
		if e, ok, err := k.buttons[i].poll(); err != nil {
			return nil, false, err
		} else if ok {
			events = append(events, e)
		}
	}
	v, err := k.mute.level()
	if err != nil {
		return nil, false, err
	}
	return events, k.muteLevel.take(v), nil
}

// Run polls every interval until ctx ends (with its error) or a read fails
// (with that error). Each button event goes to key; each change of the mute's
// level to mute, with its raw level and whether it counts as muted. The
// level at open is not reported here: Mute has it.
func (k *IrisKeys) Run(ctx context.Context, interval time.Duration, key func(KeyEvent), mute func(level string, muted bool)) error {
	t := time.NewTicker(interval)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-t.C:
		}
		events, changed, err := k.Poll()
		if err != nil {
			return err
		}
		for _, e := range events {
			key(e)
		}
		if changed {
			mute(k.Mute())
		}
	}
}

// Close closes the value files.
func (k *IrisKeys) Close() {
	for i := range k.buttons {
		k.buttons[i].line.close()
	}
	if k.mute != nil {
		k.mute.close()
	}
}

// irisNightLight is the Smart Clock with Alexa's one LED class device. NOT
// VERIFIED to be the night light: the stock software leaves it at the face's
// brightness level (0xd4), so it may light the face instead. A variable for
// the tests.
var irisNightLight = "/sys/class/leds/sys_led/brightness"

// SetIrisNightLight sets the Smart Clock with Alexa's LED class device to
// level (0-255), 0 = off: the night light as far as clockd knows
// (irisNightLight).
func SetIrisNightLight(level int) error {
	level = max(0, min(level, 255))
	return os.WriteFile(irisNightLight, []byte(fmt.Sprintf("%d\n", level)), 0)
}
