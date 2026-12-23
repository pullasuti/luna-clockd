package hw

import (
	"encoding/hex"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
)

// The Echo Dot 2's LED ring: an ISSI IS31FL3236 at I2C bus 0 address 0x3f, 36
// PWM channels = 12 RGB segments, through Amazon's kernel driver
// (CONFIG_LEDS_IS31FL3236) and its sysfs attributes. The device tree also
// lists four LP55231 on other board revisions: not this unit's.
//
// Facts from techo5-dot (docs/hardware.md) and EchoLocal's led package (both
// MIT): the directory, the frame format and the segment layout. Measured on
// Dot #1 (2026-12-04): 72 hex characters are the frame, with or without a
// newline; 71 characters or a space-separated list are refused with EINVAL.
// The file reads back the last frame as 72 lowercase hex characters and a
// newline (73 bytes). A write takes 13 ms (the I2C transaction: at most 76
// frames a second) and about 2.7 ms of CPU.
//
// Segment n is channels 3n..3n+2 in R, G, B order; segment 0 sits between the
// microphone and the volume-down button and the numbers run clockwise. Each
// channel is a linear 0-255 duty.
const (
	RingSegments = 12
	ringChannels = 3 * RingSegments
	// RingDir is the driver's sysfs directory (the only one probed).
	RingDir = "/sys/bus/i2c/devices/0-003f"
)

// Ring writes whole frames to the ring's driver. The chip keeps the last
// frame with nothing driving it, and a frame identical to the last one
// written is not written again (the clock's StatusLEDs discipline).
type Ring struct {
	dir string

	mu     sync.Mutex
	last   [ringChannels]byte
	set    bool   // a frame was written since the last Forget
	frames uint64 // frames written (for the status and the log)
}

// OpenRing finds the ring: its sysfs directory with the frame file. A device
// without one gets the error (never fatal: a Dot without its ring must still
// run).
func OpenRing() (*Ring, error) {
	if _, err := os.Stat(RingDir + "/frame"); err != nil {
		return nil, fmt.Errorf("LED ring: %w", err)
	}
	return &Ring{dir: RingDir}, nil
}

// OpenRingDir is OpenRing at a directory (tests).
func OpenRingDir(dir string) (*Ring, error) {
	if _, err := os.Stat(dir + "/frame"); err != nil {
		return nil, fmt.Errorf("LED ring: %w", err)
	}
	return &Ring{dir: dir}, nil
}

// Setup takes the ring over from the kernel driver, as EchoLocal does at its
// start: the driver's own boot animation off (it repaints the ring over
// whatever is written) and led_current at 0, the full current (the driver's
// default is an attenuation index; the ring's brightness is in the frames).
// Both are the driver's registers, nothing stored. A file the driver does
// not have is left alone; an error is returned (logged by the caller).
func (r *Ring) Setup() error {
	var errs []error
	if err := os.WriteFile(r.dir+"/boot_animation", []byte("0"), 0); err != nil && !errors.Is(err, os.ErrNotExist) {
		errs = append(errs, fmt.Errorf("boot_animation: %w", err))
	}
	if err := os.WriteFile(r.dir+"/led_current", []byte("0"), 0); err != nil && !errors.Is(err, os.ErrNotExist) {
		errs = append(errs, fmt.Errorf("led_current: %w", err))
	}
	return errors.Join(errs...)
}

// Set writes all twelve segments. A frame the ring shows already is not
// written again (also after an error: the next write goes through).
func (r *Ring) Set(c [RingSegments]RGB) error {
	var b [ringChannels]byte
	for i, x := range c {
		b[i*3], b[i*3+1], b[i*3+2] = x.R, x.G, x.B
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.set && b == r.last {
		return nil
	}
	// 36 bytes as 72 hex characters and a newline, the layout EchoLocal
	// writes (the newline is optional; 71 characters or spaces are EINVAL).
	if err := writeFile(r.dir+"/frame", []byte(hex.EncodeToString(b[:])+"\n")); err != nil {
		return fmt.Errorf("LED ring: %w", err)
	}
	r.last, r.set = b, true
	r.frames++
	return nil
}

// Frame reads the frame back from the driver (what the ring shows).
func (r *Ring) Frame() ([RingSegments]RGB, error) {
	b, err := os.ReadFile(r.dir + "/frame")
	if err != nil {
		return [RingSegments]RGB{}, err
	}
	raw, err := hex.DecodeString(strings.TrimSpace(string(b)))
	if err != nil || len(raw) != ringChannels {
		return [RingSegments]RGB{}, fmt.Errorf("LED ring: frame %q", strings.TrimSpace(string(b)))
	}
	var c [RingSegments]RGB
	for i := range c {
		c[i] = RGB{R: raw[i*3], G: raw[i*3+1], B: raw[i*3+2]}
	}
	return c, nil
}

// Last is the frame last written (all off before the first one).
func (r *Ring) Last() [RingSegments]RGB {
	r.mu.Lock()
	defer r.mu.Unlock()
	return ringColours(r.last)
}

// Frames is how many frames were written.
func (r *Ring) Frames() uint64 {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.frames
}

// Off blanks the ring.
func (r *Ring) Off() error { return r.Set([RingSegments]RGB{}) }

// Current is the driver's led_current (attenuation index, 0 = full).
func (r *Ring) Current() (int, error) {
	b, err := os.ReadFile(r.dir + "/led_current")
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(b)))
}

func ringColours(b [ringChannels]byte) [RingSegments]RGB {
	var c [RingSegments]RGB
	for i := range c {
		c[i] = RGB{R: b[i*3], G: b[i*3+1], B: b[i*3+2]}
	}
	return c
}

// writeFile is os.WriteFile without O_CREATE: the driver's file must be there.
func writeFile(p string, b []byte) error {
	f, err := os.OpenFile(p, os.O_WRONLY|os.O_TRUNC, 0)
	if err != nil {
		return err
	}
	_, err = f.Write(b)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	return err
}
