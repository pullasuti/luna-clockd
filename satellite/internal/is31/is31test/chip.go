// Package is31test has a stand-in for the LED chip's device file, the write
// is31.New takes, for the tests of everything that drives the chip: it keeps
// the registers' values and the writes in order, and can fail a register's
// next writes.
package is31test

import (
	"errors"
	"slices"
	"sync"
)

// Chip is the stand-in.
type Chip struct {
	mu     sync.Mutex
	writes [][2]byte // register, value: every write, in order
	vals   []byte    // the registers' values as last written (nil: never)
	fail   map[byte]int
}

// New is an empty stand-in.
func New() *Chip { return &Chip{vals: make([]byte, 256), fail: map[byte]int{}} }

// Write is is31.New's write: records, or fails as Fail said.
func (c *Chip) Write(reg, val byte) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.writes = append(c.writes, [2]byte{reg, val})
	if c.fail[reg] > 0 {
		c.fail[reg]--
		return errors.New("write failed (as asked)")
	}
	c.vals[reg] = val
	return nil
}

// Fail makes the next n writes of reg fail.
func (c *Chip) Fail(reg byte, n int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.fail[reg] = n
}

// Writes is every write so far, in order.
func (c *Chip) Writes() [][2]byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return slices.Clone(c.writes)
}

// Reset forgets the writes (the registers keep their values).
func (c *Chip) Reset() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.writes = nil
}

// Value is a register's value as last written.
func (c *Chip) Value(reg byte) byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.vals[reg]
}
