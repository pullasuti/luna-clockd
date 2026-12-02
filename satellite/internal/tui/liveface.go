package tui

import (
	"strings"
	"time"

	"lenovo-satellite/internal/display"
	"lenovo-satellite/internal/faceimg"
)

// The live face: Home's clock card drawn from what the clock's display
// shows now (GET /api/face, the web page's picture), in text: the big
// digits from their segments, the LEDs in their own colours, the weekday,
// alarm, mute, AM/PM and weather marks lit or ghosted, the small number
// (temperature) as characters. Without a fresh face (an older clockd, the
// poll failing, f switched it off) the card draws the time itself as before.

// liveFace is the face to draw, nil when there is none or it is stale.
func (m *Model) liveFace() *faceimg.Face {
	if m.FaceMode == FaceTime || m.LiveFace == nil || !m.LiveFace.Live || m.Now.Sub(m.LiveFaceAt) > 3*time.Second {
		return nil
	}
	return m.LiveFace
}

// faceDigit: the segment bits of digit i of chip c ("a0".."a3", "b0", "b1").
func faceDigit(f *faceimg.Face, name string) byte {
	var g byte
	for k, l := range "abcdefg" {
		if faceimg.On(*f, name+"."+string(l)) {
			g |= 1 << k
		}
	}
	return g
}

// faceChar: the character a small digit's segments show ("" for none).
func faceChar(g byte) string {
	if g == 0 {
		return " "
	}
	for _, r := range "0123456789-°" {
		if display.Font[r] == g {
			return string(r)
		}
	}
	for r, v := range display.Font {
		if v == g {
			return string(r)
		}
	}
	return "?"
}

// faceMarks: the weather marks in the clock's order, one character each.
var faceMarks = []struct{ name, u, a string }{
	{"sun", "☼", "o"}, {"cloudy", "☁", "c"}, {"wind", "~", "~"}, {"fog", "≡", "="},
	{"snow", "❄", "*"}, {"rain", "☂", "r"}, {"thunder", "ϟ", "z"}, {"warning", "!", "!"},
}

func (m *Model) homeLiveFace(s *Screen, f *faceimg.Face) {
	p := m.palette()
	if m.FaceMode == FacePicture && m.Pictures && m.Drop == nil && m.Dlg == nil && s.H >= 4 && s.W >= 12 {
		m.homePicture(s, f)
		return
	}
	lit, ghost := p.seg, p.segOff
	mark := func(x, y int, text string, on bool) int {
		switch {
		case on:
			return s.Write(x, y, text, lit|Bold)
		case p.showUnlit:
			return s.Write(x, y, text, ghost)
		}
		return x + runeLen(text)
	}
	face := FaceFor(m.U(), s.W-14, s.H-5) // LEDs, weekdays, marks and two text rows around it
	fw, fh := face.Dims()
	rows := 2 + fh + 1
	extra := min(2, max(0, s.H-rows-1))
	top := max(0, (s.H-rows-extra)/2)
	fx := max(0, (s.W-fw)/2)
	// the LEDs, in their colours
	y := top
	n := len(f.LEDs)
	x := (s.W - (2*n - 1)) / 2
	for i, c := range f.LEDs {
		ch := '●'
		if !m.U() {
			ch = 'o'
		}
		if c[0]|c[1]|c[2] == 0 {
			if p.showUnlit {
				s.Set(x+2*i, y, ch, ghost)
			}
			continue
		}
		s.SetRGB(x+2*i, y, ch, lit|Bold, uint8(c[0]), uint8(c[1]), uint8(c[2]))
	}
	// the weekdays (W1 is Sunday)
	y++
	days := []string{"Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"}
	if s.W < 28 {
		days = []string{"S", "M", "T", "W", "T", "F", "S"}
	}
	wx := (s.W - runeLen(strings.Join(days, " "))) / 2
	for i, d := range days {
		wx = mark(wx, y, d, faceimg.On(*f, "W"+string(rune('1'+i)))) + 1
	}
	// the digits, alarm and mute on the left, AM and PM on the right
	y++
	g := [4]byte{faceDigit(f, "a0"), faceDigit(f, "a1"), faceDigit(f, "a2"), faceDigit(f, "a3")}
	face.Draw(s, fx, y, g, faceimg.On(*f, "colon"), p.showUnlit, lit, ghost)
	alarm, mute := "alarm", "mute"
	if fx < 7 {
		alarm, mute = "A", "M"
	}
	mark(fx-runeLen(alarm)-2, y, alarm, faceimg.On(*f, "alarm"))
	mark(fx-runeLen(mute)-2, y+fh-1, mute, faceimg.On(*f, "mute"))
	mark(fx+fw+2, y, "AM", faceimg.On(*f, "am"))
	mark(fx+fw+2, y+fh-1, "PM", faceimg.On(*f, "pm"))
	// the weather marks and the small number
	y += fh
	var marks []string
	for _, k := range faceMarks {
		marks = append(marks, map[bool]string{true: k.u, false: k.a}[m.U()])
	}
	num := map[bool]string{true: "-", false: " "}[faceimg.On(*f, "minus")] +
		map[bool]string{true: "1", false: " "}[faceimg.On(*f, "hundred")] +
		faceChar(faceDigit(f, "b0")) + faceChar(faceDigit(f, "b1"))
	unit := ""
	switch {
	case faceimg.On(*f, "celsius"):
		unit = "°C"
	case faceimg.On(*f, "fahrenheit"):
		unit = "°F"
	}
	gap := 1
	if s.W >= 40 { // room to breathe
		gap = 2
	}
	w := len(marks)*(1+gap) + 2 + 6
	mx := (s.W - w) / 2
	for i, k := range faceMarks {
		mx = mark(mx, y, marks[i], faceimg.On(*f, k.name)) + gap
	}
	mx += 2
	if t := strings.TrimSpace(num); t != "" {
		s.Write(mx, y, t+unit, lit|Bold)
	}
	// the date and the room as before, when there is room
	y += 2
	if extra > 0 && y < s.H {
		date := m.Clock().Format("Monday 2 January")
		if wx := m.weatherShort(); wx != "" && runeLen(date)+3+runeLen(wx) <= s.W {
			date += " · " + wx
		}
		date = Cut(date, s.W)
		s.Write((s.W-runeLen(date))/2, y, date, p.val)
	}
}

// The face modes f on Home cycles through.
const (
	FaceText    = iota // the clock's display drawn in text (the default)
	FacePicture        // the clock's display as a picture (Kitty graphics)
	FaceTime           // the time drawn here, not the clock's display
)

// PictureSpot is a face picture's place on the screen, in cells.
type PictureSpot struct {
	X, Y, Cols, Rows int
	Face             faceimg.Face
	PxW              int // the picture's width in pixels
}

// homePicture keeps the card's cells for the picture (the app puts it
// there after the frame) and writes the date under it.
func (m *Model) homePicture(s *Screen, f *faceimg.Face) {
	p := m.palette()
	cw, ch := m.CellW, m.CellH
	if cw <= 0 || ch <= 0 {
		cw, ch = 10, 20
	}
	rows := s.H - 2 // the date under it
	// as wide as fits, the face's 1120x690 kept
	pw := min(s.W*cw, rows*ch*1120/690)
	pw = min(pw, 1120)
	_, ph := faceimg.Size(pw)
	cols, rws := (pw+cw-1)/cw, (ph+ch-1)/ch
	x, y := (s.W-cols)/2, max(0, (rows-rws)/2)
	ax, ay := s.Abs(x, y)
	m.Picture = &PictureSpot{X: ax, Y: ay, Cols: cols, Rows: rws, Face: *f, PxW: pw}
	date := m.Clock().Format("Monday 2 January")
	if wx := m.weatherShort(); wx != "" && runeLen(date)+3+runeLen(wx) <= s.W {
		date += " · " + wx
	}
	date = Cut(date, s.W)
	s.Write((s.W-runeLen(date))/2, min(s.H-1, y+rws+1), date, p.val)
}
