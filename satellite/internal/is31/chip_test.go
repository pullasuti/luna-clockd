package is31

import (
	"bytes"
	"errors"
	"log/slog"
	"sync"
	"testing"

	"lenovo-satellite/internal/is31/is31test"
)

func quiet() *slog.Logger { return slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)) }

// The tables: 84 registers of the face (columns 1-c, rows 0-6) and 15 of the
// status LEDs (columns d-f, rows 0-4), and nothing else; the current and
// scaling registers are outside both.
func TestTables(t *testing.T) {
	face, leds := 0, 0
	for reg := 0; reg < 256; reg++ {
		f, l := FaceReg(byte(reg)), LEDReg(byte(reg))
		if f && l || f && (reg&0xf < 1 || reg&0xf > 0xc || reg>>4 > 6) || l && (reg&0xf < 0xd || reg>>4 > 4) {
			t.Errorf("%#02x: face %v, LED %v", reg, f, l)
		}
		if f {
			face++
		}
		if l {
			leds++
		}
	}
	if face != 84 || leds != 15 {
		t.Errorf("%d face registers, %d LED registers; want 84 and 15", face, leds)
	}
	for _, reg := range []byte{0x90, 0x9f, 0xa0, 0xa1, 0xb2, 0x5f, 0x00, 0x70, 0xff} {
		if FaceReg(reg) || LEDReg(reg) {
			t.Errorf("%#02x counted as a register of the face or the LEDs", reg)
		}
	}
	if Reg(4, 0xd) != 0x4d || Reg(0, 0xf) != 0x0f || Reg(6, 1) != 0x61 {
		t.Error("Reg: row nibble above the column nibble")
	}
}

// The start: the stop write first, then every register of the face and of
// the LEDs once, off; all known after it.
func TestStart(t *testing.T) {
	dev := is31test.New()
	c := New(dev.Write, quiet())
	if err := c.start(); err != nil {
		t.Fatal(err)
	}
	w := dev.Writes()
	if len(w) != 100 || w[0] != [2]byte{0x5f, 0} {
		t.Fatalf("%d writes, the first %#02x: want 100, the first the stop register 0x5f", len(w), w[0])
	}
	seen := map[byte]bool{}
	for _, x := range w[1:] {
		if x[1] != 0 || seen[x[0]] || !(FaceReg(x[0]) || LEDReg(x[0])) {
			t.Errorf("start wrote %#02x=%#02x", x[0], x[1])
		}
		seen[x[0]] = true
	}
	if len(seen) != 99 {
		t.Errorf("%d registers started, want 99", len(seen))
	}
	dev.Reset()
	c.Set(0x61, 0) // known: nothing written
	if w := dev.Writes(); len(w) != 0 {
		t.Errorf("a known register written again: %v", w)
	}
}

// The stop write failing is Open's failure.
func TestStartNeedsStop(t *testing.T) {
	dev := is31test.New()
	dev.Fail(0x5f, 1)
	c := New(dev.Write, quiet())
	if err := c.start(); err == nil {
		t.Fatal("start without the stop write")
	}
	if w := dev.Writes(); len(w) != 1 {
		t.Errorf("written on after the stop failed: %v", w)
	}
}

// Only what changed is written; a register outside the tables never.
func TestSet(t *testing.T) {
	dev := is31test.New()
	c := New(dev.Write, quiet())
	if err := c.Set(0x61, 0xd4); err != nil {
		t.Fatal(err)
	}
	if err := c.Set(0x61, 0xd4); err != nil {
		t.Fatal(err)
	}
	if err := c.Set(0x61, 0x7f); err != nil {
		t.Fatal(err)
	}
	if err := c.Set(0x4d, 255); err != nil {
		t.Fatal(err)
	}
	for _, reg := range []byte{0x5f, 0x90, 0x9f, 0xa1, 0xb2, 0x00, 0x10, 0x70, 0xc1, 0xf5, 0xff} {
		if err := c.Set(reg, 1); err == nil {
			t.Errorf("%#02x accepted", reg)
		}
	}
	if w := dev.Writes(); len(w) != 3 || w[0] != [2]byte{0x61, 0xd4} || w[1] != [2]byte{0x61, 0x7f} || w[2] != [2]byte{0x4d, 255} {
		t.Errorf("writes %v, want 61=d4, 61=7f, 4d=ff", w)
	}
}

// A failed write leaves the register unknown, so the next Set of the same
// value writes it again; the failure is logged once, and again only after a
// write worked.
func TestSetFailure(t *testing.T) {
	dev := is31test.New()
	var buf bytes.Buffer
	c := New(dev.Write, slog.New(slog.NewTextHandler(&buf, nil)))
	dev.Fail(0x61, 2)
	if err := c.Set(0x61, 1); err == nil {
		t.Fatal("the first write should have failed")
	}
	if err := c.Set(0x61, 1); err == nil {
		t.Fatal("the retry should have failed too")
	}
	if n := bytes.Count(buf.Bytes(), []byte("LED chip: write failed")); n != 1 {
		t.Errorf("%d failure lines, want 1:\n%s", n, buf.String())
	}
	if err := c.Set(0x61, 1); err != nil {
		t.Fatal(err)
	}
	if dev.Value(0x61) != 1 || len(dev.Writes()) != 3 {
		t.Errorf("the register not written again after two failures: %v", dev.Writes())
	}
	// the same value is known now: no fourth write
	if err := c.Set(0x61, 1); err != nil || len(dev.Writes()) != 3 {
		t.Errorf("a known register written: %v %v", err, dev.Writes())
	}
	// a failure, a success, a failure: two lines
	dev.Fail(0x62, 1)
	c.Set(0x62, 1)
	c.Set(0x63, 1)
	dev.Fail(0x62, 1)
	c.Set(0x62, 2)
	if n := bytes.Count(buf.Bytes(), []byte("LED chip: write failed")); n != 3 {
		t.Errorf("%d failure lines after a success in between, want 3 (one per failure, none repeated):\n%s", n, buf.String())
	}
}

// After Close nothing is written, and without a complaint.
func TestClose(t *testing.T) {
	dev := is31test.New()
	var buf bytes.Buffer
	c := New(dev.Write, slog.New(slog.NewTextHandler(&buf, nil)))
	closed := false
	c.closeFn = func() error { closed = true; return nil }
	if err := c.Close(); err != nil {
		t.Fatal(err)
	}
	if !closed || !c.closed {
		t.Error("not closed")
	}
	if err := c.Set(0x61, 1); !errors.Is(err, ErrClosed) {
		t.Errorf("Set after Close: %v", err)
	}
	if w := dev.Writes(); len(w) != 0 || buf.Len() != 0 {
		t.Errorf("written %v or logged %q after Close", w, buf.String())
	}
	if err := c.Close(); err != nil {
		t.Errorf("Close twice: %v", err)
	}
}

// Many writers at once (the face loop and the status LEDs): every write
// whole, nothing lost of the shadow, under the race detector.
func TestConcurrent(t *testing.T) {
	dev := is31test.New()
	c := New(dev.Write, quiet())
	c.start()
	var wg sync.WaitGroup
	for g := 0; g < 4; g++ {
		wg.Add(1)
		go func(g int) {
			defer wg.Done()
			for i := 0; i < 2000; i++ {
				c.Set(byte(g*0x10+i%16), byte(i))
			}
		}(g)
	}
	wg.Wait()
	if len(dev.Writes()) > 4*2000 {
		t.Errorf("%d writes for 8000 Sets: the shadow wrote known values again", len(dev.Writes()))
	}
	for g := 0; g < 4; g++ {
		for i := 0; i < 16; i++ {
			reg := byte(g*0x10 + i)
			if FaceReg(reg) || LEDReg(reg) {
				if c.known[reg] && c.val[reg] != dev.Value(reg) {
					t.Errorf("%#02x: shadow %#02x, device %#02x", reg, c.val[reg], dev.Value(reg))
				}
			}
		}
	}
}
