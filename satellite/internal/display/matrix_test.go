package display

import (
	"fmt"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"lenovo-satellite/internal/is31"
	"lenovo-satellite/internal/is31/is31test"
)

// matrix is a Matrix on a stand-in chip, opened as on the clock: every
// register written once (off), the writes forgotten.
func matrix(t *testing.T) (*Matrix, *is31test.Chip) {
	t.Helper()
	dev := is31test.New()
	chip := is31.New(dev.Write, nil)
	started(chip, dev)
	m, err := OpenMatrix(chip)
	if err != nil {
		t.Fatal(err)
	}
	return m, dev
}

// started writes every register of the chip once, off, as Open does before
// the first frame: nothing unknown is left, and the writes are forgotten.
func started(chip *is31.Chip, dev *is31test.Chip) {
	for reg := 0; reg < 256; reg++ {
		if is31.FaceReg(byte(reg)) || is31.LEDReg(byte(reg)) {
			chip.Set(byte(reg), 0)
		}
	}
	dev.Reset()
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

// The table: 84 registers, each of the face's once, column by column from
// row 6 down; three registers have no Frame bit yet (the house, dB and %
// symbols: the face shows nothing there, only the test pattern lights them).
func TestFaceRegsTable(t *testing.T) {
	if len(FaceRegs) != 84 {
		t.Fatalf("%d registers, want 84", len(FaceRegs))
	}
	seen := map[byte]bool{}
	lastCol, lastRow := 0, 7
	var noBit []byte
	for _, r := range FaceRegs {
		col, row := int(r.Addr&0xf), int(r.Addr>>4)
		if seen[r.Addr] || !is31.FaceReg(r.Addr) || r.Name == "" {
			t.Errorf("%#02x %q: twice, outside the face, or unnamed", r.Addr, r.Name)
		}
		seen[r.Addr] = true
		if col < lastCol || col == lastCol && row >= lastRow {
			t.Errorf("%#02x out of order (column %d row %d after column %d row %d)", r.Addr, col, row, lastCol, lastRow)
		}
		lastCol, lastRow = col, row
		if r.Grid >= 12 || r.Grid < -1 {
			t.Errorf("%#02x: grid %d", r.Addr, r.Grid)
		}
		if r.Grid < 0 {
			noBit = append(noBit, r.Addr)
		} else if r.Mask == 0 || r.Mask&^0x7f != 0 {
			t.Errorf("%#02x: mask %#02x", r.Addr, r.Mask)
		}
	}
	if !slices.Equal(noBit, []byte{0x3b, 0x0c}) {
		t.Errorf("registers without a Frame bit % x, want 3b 0c (house, dB)", noBit)
	}
	// the dim registers: columns 5-8 and the minus and the "1"
	var dim []byte
	for _, r := range FaceRegs {
		if r.Dim {
			dim = append(dim, r.Addr)
		}
	}
	if len(dim) != 28+3 || !slices.Contains(dim, 0x5c) || !slices.Contains(dim, 0x3c) || !slices.Contains(dim, 0x4c) || slices.Contains(dim, 0x1c) {
		t.Errorf("%d dim registers % x, want columns 5-8 and 3c 4c 5c", len(dim), dim)
	}
}

// Every Frame bit, one at a time, lights exactly the register(s) the map
// gives it.
func TestFaceBitToRegister(t *testing.T) {
	m, dev := matrix(t)
	want := map[[2]int][]byte{} // grid, bit -> registers
	for _, r := range FaceRegs {
		for bit := 0; bit < 7; bit++ {
			if r.Grid >= 0 && r.Mask&(1<<bit) != 0 {
				want[[2]int{r.Grid, bit}] = append(want[[2]int{r.Grid, bit}], r.Addr)
			}
		}
	}
	var dark []string
	for grid := 0; grid < 12; grid++ {
		for bit := 0; bit < 7; bit++ {
			var f Frame
			f.setBit(grid, bit)
			dev.Reset()
			m.Show(f)
			got := lit(dev)
			slices.Sort(got)
			if !slices.Equal(got, want[[2]int{grid, bit}]) {
				t.Errorf("grid %d bit %d lights % x, want % x", grid, bit, got, want[[2]int{grid, bit}])
			}
			if len(got) == 0 {
				dark = append(dark, fmt.Sprintf("%d-%d", grid, bit))
			}
			for _, reg := range got {
				if dev.Value(reg) != pwm(10, top(reg)) {
					t.Errorf("grid %d bit %d: %#02x = %#02x at level 10", grid, bit, reg, dev.Value(reg))
				}
			}
		}
	}
	// the bits nothing lights: the mute (no such symbol on the chip), the status byte's and the weather byte's bit 6
	// (grid 8 and 10); A[4] and A[5] (grid 4, 5) light the second small pair
	if strings.Join(dark, ",") != "8-1,10-6" {
		t.Errorf("bits without a register: %v, want grid 8 bit 1 (mute) and grid 10 bit 6", dark)
	}
}

func (f *Frame) setBit(grid, bit int) {
	if grid < 6 {
		f.A[grid] |= 1 << bit
	} else {
		f.B[grid-6] |= 1 << bit
	}
}

func top(reg byte) byte {
	for _, r := range FaceRegs {
		if r.Addr == reg {
			return r.Top()
		}
	}
	return 0
}

// The digits 0-9 on each of the six digit positions: the glyph's segments
// on that column's rows (a is row 6 ... g is row 0).
func TestMatrixDigits(t *testing.T) {
	m, dev := matrix(t)
	cols := []int{1, 2, 3, 4, 7, 8}
	for pos := 0; pos < 6; pos++ {
		for d := '0'; d <= '9'; d++ {
			var f Frame
			s := strings.Repeat(" ", 4) // the big digits: right-aligned
			if pos < 4 {
				b := []byte(s)
				b[pos] = byte(d)
				f.Big(string(b))
			} else {
				s := "  "
				b := []byte(s)
				b[pos-4] = byte(d)
				f.Small(string(b))
			}
			dev.Reset()
			m.Show(f)
			var want []byte
			for bit := 0; bit < 7; bit++ {
				if Font[d]&(1<<bit) != 0 {
					want = append(want, is31.Reg(6-bit, cols[pos]))
				}
			}
			got := lit(dev)
			slices.Sort(got)
			slices.Sort(want)
			if !slices.Equal(got, want) {
				t.Errorf("position %d, %c: % x, want % x", pos, d, got, want)
			}
		}
	}
}

// The brightness: 0 off, 16 the stock's values (0xd4, and 0x7f on the dim
// registers), linear between, level 1 at least 0x06, the dim share kept at
// every level. The face test pattern at 16 lights all 84 registers; a level
// change rewrites the lit registers and only those.
func TestMatrixBrightness(t *testing.T) {
	if pwm(0, pwmFull) != 0 || pwm(16, pwmFull) != 0xd4 || pwm(16, pwmDim) != 0x7f {
		t.Errorf("pwm 0/16: % x % x % x", pwm(0, pwmFull), pwm(16, pwmFull), pwm(16, pwmDim))
	}
	prevF, prevD := 0, 0
	for lvl := 1; lvl <= 16; lvl++ {
		f, d := int(pwm(lvl, pwmFull)), int(pwm(lvl, pwmDim))
		if f < prevF || d < prevD || f < 0x06 || d < 0x06 || f > 0xd4 || d > 0x7f {
			t.Errorf("level %d: %02x %02x", lvl, f, d)
		}
		// the linear value, rounded; the dim share within a step
		if abs(f-(0xd4*lvl+8)/16) > 0 || abs(d-(0x7f*lvl+8)/16) > 0 {
			t.Errorf("level %d: %02x %02x, want linear", lvl, f, d)
		}
		if r := float64(d) / float64(f); r < 0.56 || r > 0.64 {
			t.Errorf("level %d: dim share %.2f, want about 0.6", lvl, r)
		}
		prevF, prevD = f, d
	}
	m, dev := matrix(t)
	m.SetBrightness(16)
	var all Frame
	for i := range all.A {
		all.A[i], all.B[i] = 0x7f, 0x7f
	}
	m.Show(all)
	if got := lit(dev); len(got) != 84 || len(dev.Writes()) != 84 {
		t.Fatalf("the test pattern lights %d registers with %d writes; want 84 and 84", len(got), len(dev.Writes()))
	}
	for _, r := range FaceRegs {
		if dev.Value(r.Addr) != r.Top() {
			t.Errorf("%#02x at %#02x, want %#02x", r.Addr, dev.Value(r.Addr), r.Top())
		}
	}
	for _, reg := range []byte{0x4d, 0x0f, 0x5f, 0x90} {
		if dev.Value(reg) != 0 {
			t.Errorf("%#02x lit by the face", reg)
		}
	}
	// one level down: the 84 lit registers again, with new values only
	dev.Reset()
	m.SetBrightness(8)
	if w := dev.Writes(); len(w) != 84 {
		t.Fatalf("level 16 -> 8: %d writes, want 84", len(w))
	}
	dev.Reset()
	m.SetBrightness(8)
	if w := dev.Writes(); len(w) != 0 {
		t.Errorf("the same level again: %d writes", len(w))
	}
	// off: all lit registers to 0
	dev.Reset()
	m.SetBrightness(0)
	if w := dev.Writes(); len(w) != 84 || len(lit(dev)) != 0 {
		t.Errorf("level 0: %d writes, %d lit", len(w), len(lit(dev)))
	}
	// back at 16: the frame is still the test pattern
	dev.Reset()
	m.SetBrightness(16)
	if w := dev.Writes(); len(w) != 84 || len(lit(dev)) != 84 {
		t.Errorf("level 0 -> 16: %d writes, %d lit", len(w), len(lit(dev)))
	}
}

func abs(x int) int { return max(x, -x) }

// Only what changed is written: the same frame twice is one pass; one
// segment more is one write; a blank frame turns off what was lit.
func TestMatrixChangedOnly(t *testing.T) {
	m, dev := matrix(t)
	var f Frame
	f.Big("1230")
	f.Set("colon", true)
	m.Show(f)
	first := len(dev.Writes())
	if first == 0 {
		t.Fatal("nothing written for a frame with digits")
	}
	dev.Reset()
	m.Show(f)
	if w := dev.Writes(); len(w) != 0 {
		t.Errorf("the same frame again: %d writes", len(w))
	}
	dev.Reset()
	f.Set("rain", true)
	m.Show(f)
	if w := dev.Writes(); len(w) != 1 || w[0] != [2]byte{0x0a, pwm(10, pwmFull)} {
		t.Errorf("one symbol more: %v, want 0a lit", w)
	}
	dev.Reset()
	m.Close()
	if w := dev.Writes(); len(w) != first+1 || len(lit(dev)) != 0 { // + the rain
		t.Errorf("Close: %d writes for %d lit registers, %d still lit", len(w), first+1, len(lit(dev)))
	}
}

// A register the chip did not take is written again by the next Show, the
// same value, and only it.
func TestMatrixRetryAfterFailure(t *testing.T) {
	m, dev := matrix(t)
	var f Frame
	f.Big("12") // the 2 on the fourth digit: its segment d is register 34
	dev.Fail(0x34, 1)
	m.Show(f)
	if dev.Value(0x34) != 0 {
		t.Fatal("the failure did not happen")
	}
	dev.Reset()
	m.Show(f)
	w := dev.Writes()
	if len(w) != 1 || w[0] != [2]byte{0x34, pwm(10, pwmFull)} {
		t.Errorf("the retry: %v, want one write of 34", w)
	}
	if dev.Value(0x34) != pwm(10, pwmFull) {
		t.Error("the retry failed")
	}
	dev.Reset()
	m.Show(f)
	if w := dev.Writes(); len(w) != 0 {
		t.Errorf("after the retry: %v", w)
	}
}

// Random frames, random brightness: nothing but the face's registers is
// ever written, each with at most its top value, and the lit set is the
// map's.
func FuzzMatrixRegisters(f *testing.F) {
	f.Add(int64(1), 10, false)
	f.Add(int64(0x7f7f7f7f7f7f7f7f), 16, true)
	f.Fuzz(func(t *testing.T, bits int64, level int, dim bool) {
		dev := is31test.New()
		m, _ := OpenMatrix(is31.New(dev.Write, nil))
		var fr Frame
		for i := range fr.A {
			fr.A[i], fr.B[i] = byte(bits>>(8*i)), byte(bits>>(8*(i+6)))
		}
		if dim {
			fr.B[4] |= 0x80 // a bit no Icon has
		}
		m.SetBrightness(level)
		m.Show(fr)
		all := fr.testPattern()
		for _, w := range dev.Writes() {
			if !is31.FaceReg(w[0]) || w[1] > top(w[0]) {
				t.Fatalf("written %#02x=%#02x", w[0], w[1])
			}
		}
		for _, r := range FaceRegs {
			on := all || (r.Grid >= 0 && fr.grid(r.Grid)&r.Mask != 0)
			if want := map[bool]byte{false: 0, true: pwm(max(0, min(level, 16)), r.Top())}[on]; dev.Value(r.Addr) != want {
				t.Fatalf("%#02x (%s) = %#02x, want %#02x", r.Addr, r.Name, dev.Value(r.Addr), want)
			}
		}
	})
}

// OpenMatrix without a chip is an error; the TM1652 Display is a Face.
func TestOpenMatrix(t *testing.T) {
	if m, err := OpenMatrix(nil); err == nil || m != nil {
		t.Error("a matrix without a chip")
	}
	var _ Face = &Display{}
	// random frames never count as the test pattern unless every bit is on
	m, _ := matrix(t)
	for i := 0; i < 1000; i++ {
		var fr Frame
		for j := range fr.A {
			fr.A[j], fr.B[j] = byte(rand.IntN(128)), byte(rand.IntN(128))
		}
		all := true
		for j := 0; j < 12; j++ {
			all = all && fr.grid(j) == 0x7f
		}
		if fr.testPattern() != all {
			t.Fatal("testPattern")
		}
		m.Show(fr)
	}
}

// The humidity lights the second small pair and its "%", and nothing of the
// temperature's; NoHumidity takes all of it back.
func TestHumidity(t *testing.T) {
	for p, want := range map[int][2]byte{
		-5: {0, Font['0']}, 0: {0, Font['0']}, 7: {0, Font['7']}, 45: {Font['4'], Font['5']},
		99: {Font['9'], Font['9']}, 100: {Font['9'], Font['9']},
	} {
		var f Frame
		f.Temperature(-12)
		before := f
		f.Humidity(p)
		if f.A[4] != want[0] || f.A[5] != want[1] || f.B[2] != 1<<6 {
			t.Errorf("%d %%: digits %02x %02x, B[2] %02x; want %02x and 40", p, f.A[4], f.A[5], f.B[2], want)
		}
		if f.B[0] != before.B[0] || f.B[1] != before.B[1] || f.B[3] != before.B[3] {
			t.Errorf("%d %%: the temperature changed", p)
		}
		if f.NoHumidity(); f != before {
			t.Errorf("%d %%: NoHumidity left %v, want %v", p, f, before)
		}
	}
}
