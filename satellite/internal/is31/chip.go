// Package is31 drives the IS31FL3279 LED driver of the Lenovo Smart Clock
// with Alexa through its kernel driver's device file (/dev/LED_Display_cdev):
// 84 of the chip's registers light the clock face, 15 others the five RGB
// status LEDs. One write() of exactly two bytes, register and value (0-255,
// the LED's PWM), reaches the chip as is: the driver has no auto-increment of
// its own.
//
// A Chip is the one writer of a device file in this process: the face
// (internal/display) and the status LEDs (internal/hw) share it, every write
// goes through one mutex, and a shadow of the registers' values keeps it
// from writing what did not change. A register is addressed as its row
// nibble above its column nibble: columns 1-c, rows 0-6, are the face;
// columns d-f, rows 0-4, the status LEDs (red, green, blue; row 4 is the
// leftmost LED, row 0 the rightmost). Nothing else is ever written: the
// current and scaling registers (0x90-0x9f, 0xa0-0xb2) cover the status
// LEDs too and stay as the stock left them, and Set refuses any other
// address.
package is31

import (
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"

	"golang.org/x/sys/unix"
)

// Device is the LED driver's device file (the stock kernel's LED class).
const Device = "/dev/LED_Display_cdev"

// stopReg ends the driver's boot animation on the status LEDs: it stops at
// the first write to 0x4f, 0x5f or 0x6f, and 0x5f lights nothing, so it is
// the clean one to use.
const stopReg = 0x5f

// ErrClosed is Set's answer once Close ran.
var ErrClosed = errors.New("LED chip closed")

// Chip is the one writer of an IS31FL3279's registers.
type Chip struct {
	mu      sync.Mutex
	write   func(reg, val byte) error // the device file, or a stand-in
	closeFn func() error
	log     *slog.Logger
	val     [256]byte // what the chip is believed to hold
	known   [256]bool // ... when the last write of it worked
	failing bool      // a failure is logged; the next one is not, until a write works again
	closed  bool
}

// Open opens the device file and takes the chip over from the driver's boot
// animation: the stop write first (Open fails without it), then every
// register of the face and of the status LEDs once, off, so the shadow
// starts known. A register the chip does not take in that pass stays
// unknown (Set's rule): the next write of it retries it.
func Open(path string, log *slog.Logger) (*Chip, error) {
	fd, err := unix.Open(path, unix.O_WRONLY|unix.O_CLOEXEC, 0)
	if err != nil {
		return nil, err
	}
	c := New(func(reg, val byte) error {
		n, err := unix.Write(fd, []byte{reg, val})
		if err != nil {
			return err
		}
		if n != 2 {
			return fmt.Errorf("short write: %d of 2 bytes", n)
		}
		return nil
	}, log)
	c.closeFn = func() error { return unix.Close(fd) }
	if err := c.start(); err != nil {
		unix.Close(fd)
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// New is a Chip that writes through write (the tests' stand-in for the
// device file); log may be nil.
func New(write func(reg, val byte) error, log *slog.Logger) *Chip {
	if log == nil {
		log = slog.New(slog.NewTextHandler(io.Discard, nil))
	}
	return &Chip{write: write, log: log}
}

// start is Open's first writes, before anyone else has the chip.
func (c *Chip) start() error {
	if err := c.write(stopReg, 0); err != nil {
		return fmt.Errorf("register %#02x: %w", stopReg, err)
	}
	for reg := 0; reg < 256; reg++ {
		if LEDReg(byte(reg)) || FaceReg(byte(reg)) {
			_ = c.Set(byte(reg), 0) // a failure: logged once there, the register left unknown
		}
	}
	return nil
}

// Close releases the device file. The face blanks itself before (Matrix's
// Close); the status LEDs keep their last frame, as the Essential's do.
func (c *Chip) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return nil
	}
	c.closed = true
	if c.closeFn == nil {
		return nil
	}
	return c.closeFn()
}

// Set writes a register's value unless the chip is believed to hold it
// already. A failed write leaves the register unknown, so the next Set
// writes it again; the failure is logged once, and the next one after a
// write worked again. A register outside the face's and the status LEDs'
// tables is refused, not written.
func (c *Chip) Set(reg, val byte) error {
	if !LEDReg(reg) && !FaceReg(reg) {
		return fmt.Errorf("register %#02x: not one of the face or the status LEDs", reg)
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.closed {
		return ErrClosed
	}
	if c.known[reg] && c.val[reg] == val {
		return nil
	}
	if err := c.write(reg, val); err != nil {
		c.known[reg] = false
		if !c.failing {
			c.failing = true
			c.log.Warn("LED chip: write failed", "register", fmt.Sprintf("%#02x", reg), "err", err)
		}
		return err
	}
	c.known[reg], c.val[reg] = true, val
	c.failing = false
	return nil
}

// Reg is a register's address: the row nibble above the column nibble.
func Reg(row, col int) byte { return byte(row)<<4 | byte(col) }

// FaceReg reports whether reg is one of the face's registers (columns 1-c,
// rows 0-6).
func FaceReg(reg byte) bool {
	col, row := reg&0xf, reg>>4
	return col >= 1 && col <= 0xc && row <= 6
}

// LEDReg reports whether reg is one of the status LEDs' registers (columns
// d-f, rows 0-4: red, green, blue; row 4 the leftmost LED).
func LEDReg(reg byte) bool {
	col, row := reg&0xf, reg>>4
	return col >= 0xd && col <= 0xf && row <= 4
}
