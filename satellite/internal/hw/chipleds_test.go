package hw

import (
	"sync"
	"testing"

	"lenovo-satellite/internal/display"
	"lenovo-satellite/internal/is31"
	"lenovo-satellite/internal/is31/is31test"
)

// started is the chip as Open leaves it: every register written once, off;
// dev forgets those writes.
func started(dev *is31test.Chip) *is31.Chip {
	chip := is31.New(dev.Write, nil)
	for reg := 0; reg < 256; reg++ {
		if is31.FaceReg(byte(reg)) || is31.LEDReg(byte(reg)) {
			chip.Set(byte(reg), 0)
		}
	}
	dev.Reset()
	return chip
}

// LED 1 is the leftmost, row 4; LED 5 the rightmost, row 0; red, green and
// blue are columns d, e, f; the values are the colours' as they are. Only
// the registers that changed are written.
func TestChipLEDsOrder(t *testing.T) {
	dev := is31test.New()
	l := NewChipLEDs(started(dev))
	amber, sky := RGB{R: 255, G: 180}, RGB{B: 200}
	if err := l.Set([5]RGB{amber, sky, {G: 255}, {R: 1, B: 254}, {}}); err != nil {
		t.Fatal(err)
	}
	want := map[byte]byte{0x4d: 255, 0x4e: 180, 0x3f: 200, 0x2e: 255, 0x1d: 1, 0x1f: 254}
	for reg, v := range want {
		if dev.Value(reg) != v {
			t.Errorf("%#02x = %#02x, want %#02x", reg, dev.Value(reg), v)
		}
	}
	w := dev.Writes()
	if len(w) != 6 {
		t.Errorf("%d writes for six lit channels: %v", len(w), w)
	}
	for _, x := range w {
		if !is31.LEDReg(x[0]) {
			t.Errorf("%#02x is not a status LED's register", x[0])
		}
	}
	// the same frame: nothing; one channel: one write
	dev.Reset()
	l.Set([5]RGB{amber, sky, {G: 255}, {R: 1, B: 254}, {}})
	if w := dev.Writes(); len(w) != 0 {
		t.Errorf("the same frame wrote %v", w)
	}
	dev.Reset()
	l.Set([5]RGB{amber, sky, {G: 255}, {R: 1, B: 254}, {R: 7}})
	if w := dev.Writes(); len(w) != 1 || w[0] != [2]byte{0x0d, 7} {
		t.Errorf("one channel more: %v, want 0d=07", w)
	}
	if l := NewChipLEDs(nil); l.Set([5]RGB{amber}) != nil {
		t.Error("a nil chip should write nothing and say nothing")
	}
	var none *ChipLEDs
	if none.Set([5]RGB{}) != nil {
		t.Error("no LEDs at all")
	}
}

// A register the chip did not take does not stop the others; the first
// failure is returned.
func TestChipLEDsFailure(t *testing.T) {
	dev := is31test.New()
	l := NewChipLEDs(started(dev))
	dev.Fail(0x3d, 1)
	dev.Fail(0x2d, 1)
	if err := l.Set([5]RGB{{R: 9}, {R: 9}, {R: 9}, {R: 9}, {R: 9}}); err == nil {
		t.Error("both failures swallowed")
	}
	for _, reg := range []byte{0x4d, 0x1d, 0x0d} {
		if dev.Value(reg) != 9 {
			t.Errorf("%#02x = %#02x after another register failed", reg, dev.Value(reg))
		}
	}
	if dev.Value(0x3d) != 0 || dev.Value(0x2d) != 0 {
		t.Error("the failures did not happen")
	}
	// the next frame writes them again, with the same value
	dev.Reset()
	if err := l.Set([5]RGB{{R: 9}, {R: 9}, {R: 9}, {R: 9}, {R: 9}}); err != nil {
		t.Error(err)
	}
	if w := dev.Writes(); len(w) != 2 || w[0] != [2]byte{0x3d, 9} || w[1] != [2]byte{0x2d, 9} {
		t.Errorf("the retry: %v", w)
	}
}

// Random colours: only the 15 registers of the status LEDs are written,
// and one frame is at most 15 writes.
func FuzzChipLEDsRegisters(f *testing.F) {
	f.Add([]byte{}, []byte{255, 255, 255})
	f.Fuzz(func(t *testing.T, a, b []byte) {
		var c [5]RGB
		for i := range c {
			for ch := 0; ch < 3; ch++ {
				if i*3+ch < len(a) && i*3+ch < len(b) {
					*channel(&c[i], ch) = a[i*3+ch] ^ b[i*3+ch]
				}
			}
		}
		dev := is31test.New()
		l := NewChipLEDs(started(dev))
		l.Set(c)
		l.Set(c)
		for _, w := range dev.Writes() {
			if !is31.LEDReg(w[0]) {
				t.Fatalf("written %#02x", w[0])
			}
		}
		for i, x := range c {
			for ch, v := range [3]byte{x.R, x.G, x.B} {
				if dev.Value(ledReg(i, ch)) != v {
					t.Fatalf("LED %d channel %d: %#02x, want %#02x", i+1, ch, dev.Value(ledReg(i, ch)), v)
				}
			}
		}
		if n := len(dev.Writes()); n > 15 {
			t.Fatalf("%d writes for one frame", n)
		}
	})
}

// The classic palette on five: blue, red, yellow, green, blue; on four the
// ClassicColours. Record keeps the four the page shows.
func TestClassicFive(t *testing.T) {
	var five [5]RGB
	for i := range five {
		five[i] = Classic(i)
	}
	if five != [5]RGB{ClassicColours[0], ClassicColours[1], ClassicColours[2], ClassicColours[3], {B: 255}} {
		t.Errorf("classic on five: %v", five)
	}
	if Classic(4) != ClassicColours[0] || Classic(7) != ClassicColours[0] {
		t.Error("the fifth LED takes the first colour again")
	}
	var s StatusLEDs
	if c := s.Last(); c != [4]RGB{} {
		t.Errorf("before anything: %v", c)
	}
	s.Record([4]RGB{{R: 1}, {G: 2}, {B: 3}, {R: 4, G: 5, B: 6}})
	if c := s.Last(); c != [4]RGB{{R: 1}, {G: 2}, {B: 3}, {R: 4, G: 5, B: 6}} {
		t.Errorf("after Record: %v", c)
	}
}

// The face loop and the LED loop write the same chip at once: the matrix
// and the five LEDs, under the race detector, and nothing but the two
// tables' registers is written.
func TestChipLEDsWithFace(t *testing.T) {
	dev := is31test.New()
	chip := started(dev)
	faces, err := display.OpenMatrix(chip)
	if err != nil {
		t.Fatal(err)
	}
	leds := NewChipLEDs(chip)
	frames := make([]display.Frame, 64)
	for i := range frames {
		frames[i] = display.Frame{A: [6]byte{byte(i), byte(i * 3), byte(i * 7), 0x7f, 0, byte(i)}, B: [6]byte{byte(i), 2, byte(i * 5), 0x3f, 0x1f, byte(i)}}
	}
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 2000; i++ {
			faces.Show(frames[i%len(frames)])
			faces.SetBrightness(i % 17)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 2000; i++ {
			leds.Set([5]RGB{{R: byte(i), G: byte(i / 3)}, {B: byte(i * 2)}, {R: byte(i), B: byte(i * 5)}, {G: byte(i * 7)}, {R: byte(i * 11), G: byte(i * 13), B: byte(i)}})
		}
	}()
	wg.Wait()
	for _, w := range dev.Writes() {
		if !is31.FaceReg(w[0]) && !is31.LEDReg(w[0]) {
			t.Fatalf("written %#02x", w[0])
		}
	}
	if n := len(dev.Writes()); n == 0 {
		t.Fatal("nothing written")
	}
	// after the run the chip is still all there: a blank face, then the five
	// LEDs in one colour, light the 15 LED registers and nothing else
	faces.Show(display.Frame{})
	dev.Reset()
	leds.Set([5]RGB{{R: 1, G: 2, B: 3}, {R: 1, G: 2, B: 3}, {R: 1, G: 2, B: 3}, {R: 1, G: 2, B: 3}, {R: 1, G: 2, B: 3}})
	if dev.Value(0x4d) != 1 || dev.Value(0x4e) != 2 || dev.Value(0x0f) != 3 {
		t.Errorf("after the run: % x % x % x", dev.Value(0x4d), dev.Value(0x4e), dev.Value(0x0f))
	}
	if len(lit(dev)) != 15 {
		t.Errorf("%d registers lit, want the 15 of the status LEDs alone", len(lit(dev)))
	}
}

// channel is c's channel 0 red, 1 green, 2 blue.
func channel(c *RGB, ch int) *uint8 {
	switch ch {
	case 0:
		return &c.R
	case 1:
		return &c.G
	}
	return &c.B
}

// lit is the set of the registers lit on the stand-in.
func lit(dev *is31test.Chip) []byte {
	var r []byte
	for reg := 0; reg < 256; reg++ {
		if dev.Value(byte(reg)) != 0 {
			r = append(r, byte(reg))
		}
	}
	return r
}
