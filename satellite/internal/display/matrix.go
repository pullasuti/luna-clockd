package display

import (
	"cmp"
	"errors"
	"fmt"
	"slices"

	"lenovo-satellite/internal/is31"
)

// Face is what the face loop drives: the Essential's TM1652 clock face
// (Display), or the Smart Clock with Alexa's LED matrix (Matrix). The frames
// are the same on both (Frame, Icons, Font): each puts the bits where its
// hardware has them.
type Face interface {
	Show(f Frame)
	SetBrightness(level int)
	Close()
}

var _ Face = (*Display)(nil)

// Matrix is the Smart Clock with Alexa's clock face: 84 registers of an
// IS31FL3279 (is31.Chip, which the status LEDs share), one LED each. The
// Frame's bits light them through FaceRegs; the brightness is the lit
// registers' PWM value (pwm). Nothing here has a mutex: the face loop is
// its one caller, and the chip serialises its writes with the status LEDs'.
type Matrix struct {
	chip  *is31.Chip
	frame Frame
	level int // 0-16

	// OnLevel, when set, is told the full-bright symbols' PWM value at each
	// new brightness: for the mute symbol, which is not on the chip.
	OnLevel func(pwm byte)
}

// OpenMatrix is Face for the Smart Clock with Alexa's chip, which the daemon
// opens and shares with the status LEDs. Without one (nil) it is an error,
// as a clock without its display is.
func OpenMatrix(chip *is31.Chip) (*Matrix, error) {
	if chip == nil {
		return nil, errors.New("no LED chip")
	}
	return &Matrix{chip: chip, level: 10}, nil
}

// Show sends a frame: each register gets its value (the brightness's PWM
// while its bit is on, else 0) and the chip writes the ones that changed. A
// register the chip did not take stays unknown there, so the next Show
// writes it again.
func (m *Matrix) Show(f Frame) {
	m.frame = f
	m.draw()
}

// SetBrightness sets the lit registers' PWM for level 0 (off) .. 16 (full);
// the chip writes the ones whose value changed.
func (m *Matrix) SetBrightness(level int) {
	m.level = max(0, min(level, 16))
	if m.OnLevel != nil {
		m.OnLevel(pwm(m.level, pwmFull))
	}
	m.draw()
}

// Close blanks the face. The chip stays open: the status LEDs share it, and
// the daemon, which opened it, closes it.
func (m *Matrix) Close() {
	m.Show(Frame{})
}

func (m *Matrix) draw() {
	all := m.frame.testPattern()
	for _, r := range FaceRegs {
		var v byte
		if all || (r.Grid >= 0 && m.frame.grid(r.Grid)&r.Mask != 0) {
			v = pwm(m.level, r.Top())
		}
		m.chip.Set(r.Addr, v) // a failure: logged there, once; written again next time
	}
}

// grid is the Frame's byte i: 0-5 is A, 6-11 is B.
func (f Frame) grid(i int) byte {
	if i < 6 {
		return f.A[i]
	}
	return f.B[i-6]
}

// testPattern reports whether every segment of the frame is on: what the
// face loop sends for its test pattern (cmd/clockd's face.go). The matrix
// lights every register of the chip for it, the three no Frame bit drives
// yet included, so one photograph shows the whole map.
func (f Frame) testPattern() bool {
	for i := 0; i < 12; i++ {
		if f.grid(i) != 0x7f {
			return false
		}
	}
	return true
}

// The face's PWM values at full brightness are the stock's: 0xd4 on the big
// digits, the weekdays, the icons and the units; 0x7f where the stock runs
// the small digits' columns, the minus and the "1" (the dim registers, at
// that share of the rest at every level). Level 16 is that value, 0 is off,
// and between the two the value is linear, never under pwmLeast while lit:
// level 1 is dim but clearly on. pwm is the one place to tune the curve.
const (
	pwmFull  = 0xd4
	pwmDim   = 0x7f
	pwmLeast = 0x06
)

// pwm is a register's value at brightness level, top being its full value.
func pwm(level int, top byte) byte {
	if level <= 0 {
		return 0
	}
	v := (int(top)*level + 8) / 16 // rounded
	return byte(min(max(v, pwmLeast), int(top)))
}

// FaceReg is one register of the face: its address, a name (the seg tool's
// walk prints them), the Frame byte and bits that light it (Grid: 0-5 is
// Frame.A, 6-11 Frame.B; -1: no bit lights it yet, only the test pattern
// does), and whether it is one of the dim registers.
type FaceReg struct {
	Addr byte
	Name string
	Grid int
	Mask byte
	Dim  bool
}

// Top is the register's PWM value at full brightness (pwm).
func (r FaceReg) Top() byte {
	if r.Dim {
		return pwmDim
	}
	return pwmFull
}

// digitCols are the Frame's digit grids on the chip's columns, left to
// right: the four big digits, the second small pair (lit by nothing but the
// test pattern for now: the face shows nothing there yet) and the
// temperature pair (Frame.B[0], Frame.B[1]). A digit's segments are its
// column's rows: a (bit 0) is row 6 ... g (bit 6) is row 0.
var digitCols = []struct {
	name string
	col  int
	grid int
	dim  bool
}{
	{"big 1", 1, 0, false}, {"big 2", 2, 1, false}, {"big 3", 3, 2, false}, {"big 4", 4, 3, false},
	{"small 1", 5, 4, true}, {"small 2", 6, 5, true}, {"temp 1", 7, 6, true}, {"temp 2", 8, 7, true},
}

// iconRegs are the symbols: the register, its name, and the Frame bits that
// light it (Icons' grid and bit; grid 6-11 is Frame.B[0-5]). There is no
// mute symbol among them: this clock's red one is not on the LED chip, so the
// Frame's mute bit lights nothing here.
var iconRegs = []FaceReg{
	// column 9: the weekdays, row 6 W1 Sunday ... row 0 W7 Saturday
	{0x69, "W1 Sunday", 11, 1 << 0, false}, {0x59, "W2 Monday", 11, 1 << 1, false},
	{0x49, "W3 Tuesday", 11, 1 << 2, false}, {0x39, "W4 Wednesday", 11, 1 << 3, false},
	{0x29, "W5 Thursday", 11, 1 << 4, false}, {0x19, "W6 Friday", 11, 1 << 5, false},
	{0x09, "W7 Saturday", 11, 1 << 6, false},
	// column a: the status row
	{0x6a, "alarm", 8, 1 << 0, false},
	{0x5a, "colon", 8, 1 << 3, false}, {0x4a, "colon", 8, 1 << 2, false},
	{0x3a, "am", 8, 1 << 4, false}, {0x2a, "pm", 8, 1 << 5, false},
	{0x1a, "thunder", 10, 1 << 5, false}, {0x0a, "rain", 10, 1 << 4, false},
	// column b: the weather row
	{0x6b, "cloudy", 10, 1 << 1, false}, {0x5b, "sun", 10, 1 << 0, false},
	{0x4b, "fog", 9, 1 << 5, false}, {0x3b, "house", -1, 0, false},
	{0x2b, "snow", 10, 1 << 3, false}, {0x1b, "wind", 10, 1 << 2, false},
	{0x0b, "warning", 9, 1 << 6, false},
	// column c: the temperature row
	{0x6c, "%", -1, 0, false}, {0x5c, "minus", 9, 1 << 0, true},
	{0x4c, "hundred", 9, 1 << 2, true}, {0x3c, "hundred", 9, 1 << 1, true},
	{0x2c, "fahrenheit", 9, 1 << 3, false}, {0x1c, "celsius", 9, 1 << 4, false},
	{0x0c, "dB", -1, 0, false},
}

// FaceRegs is the face's 84 registers: the digits' segments and the symbols,
// column by column from row 6 down (the order of the measured map, and of
// the seg tool's walk).
var FaceRegs = buildFaceRegs()

func buildFaceRegs() []FaceReg {
	var r []FaceReg
	for _, d := range digitCols {
		for bit := 0; bit < 7; bit++ {
			r = append(r, FaceReg{is31.Reg(6-bit, d.col), fmt.Sprintf("%s %c", d.name, 'a'+bit), d.grid, 1 << bit, d.dim})
		}
	}
	r = append(r, iconRegs...)
	slices.SortFunc(r, func(a, b FaceReg) int {
		if c := cmp.Compare(a.Addr&0xf, b.Addr&0xf); c != 0 {
			return c
		}
		return cmp.Compare(b.Addr>>4, a.Addr>>4) // row 6 first
	})
	return r
}
