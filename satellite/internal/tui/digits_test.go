package tui

import (
	"bytes"
	"testing"
	"time"
)

// The block digits: lit cells only where the glyph's segments are, unlit
// segments in their own colour (never the lit glyphs dimmed: everything read
// as 8), none without colour; the sizes the layouts plan with.
func TestFaceBlocks(t *testing.T) {
	const lit, unlit = Bold, Attr(CGhost) << 8
	f := Face{Scale: 1, Blocks: true}
	if w, h := f.Dims(); w != 25 || h != 5 {
		t.Fatalf("medium face %dx%d, want 25x5", w, h)
	}
	s := NewScreen(25, 5)
	f.Draw(s, 0, 0, [4]byte{Glyph('1'), Glyph('8'), Glyph(' '), Glyph('-')}, true, true, lit, unlit)
	at := func(x, y int) Cell { return s.c[y*s.W+x] }
	// "1": only the right column of the first digit is lit, full height
	for y := 0; y < 5; y++ {
		for x := 0; x < 5; x++ {
			c := at(x, y)
			if x == 4 && (c.Attr != lit || c.Ch == ' ') {
				t.Errorf("1: right column %d,%d not lit: %q %x", x, y, c.Ch, c.Attr)
			}
			if x < 4 && c.Attr == lit {
				t.Errorf("1 lights %d,%d", x, y)
			}
		}
	}
	// a blank digit: every segment unlit, nothing lit
	for y := 0; y < 5; y++ {
		for x := 14; x < 19; x++ {
			if at(x, y).Attr == lit {
				t.Errorf("a space lights %d,%d", x, y)
			}
		}
	}
	if at(14, 0).Attr != unlit || at(14, 0).Ch == ' ' {
		t.Errorf("unlit segment not drawn in its colour: %q %x", at(14, 0).Ch, at(14, 0).Attr)
	}
	// "8" vs "0" differ only in the middle row (g)
	s0, s8 := NewScreen(25, 5), NewScreen(25, 5)
	f.Draw(s0, 0, 0, [4]byte{Glyph('0')}, false, false, lit, unlit)
	f.Draw(s8, 0, 0, [4]byte{Glyph('8')}, false, false, lit, unlit)
	if s0.Text() == s8.Text() {
		t.Error("0 and 8 look the same")
	}
	// without colour the dark segments are spaces
	s = NewScreen(25, 5)
	f.Draw(s, 0, 0, [4]byte{Glyph('1'), Glyph('1'), Glyph('1'), Glyph('1')}, false, false, lit, unlit)
	for _, c := range s.c {
		if c.Attr == unlit {
			t.Fatal("unlit drawn without showUnlit")
		}
	}
	// the sizes, and the largest that fits
	for sc, want := range [][2]int{{17, 3}, {25, 5}, {42, 7}} {
		if w, h := (Face{Scale: sc, Blocks: true}).Dims(); w != want[0] || h != want[1] {
			t.Errorf("scale %d: %dx%d, want %v", sc, w, h, want)
		}
	}
	if FaceFor(true, 42, 7).Scale != 2 || FaceFor(true, 41, 7).Scale != 1 || FaceFor(true, 24, 7).Scale != 0 {
		t.Error("FaceFor picks the wrong size")
	}
	// drawing off the edge loses only the outside
	s = NewScreen(4, 2)
	(Face{Scale: 2, Blocks: true}).Draw(s, 2, 1, [4]byte{Glyph('8'), Glyph('8'), Glyph('8'), Glyph('8')}, true, true, lit, unlit)
	for i, c := range s.c {
		if i%4 < 2 && c.Ch != ' ' {
			t.Errorf("outside the face: %q", c.Ch)
		}
	}
}

// The ASCII digits: lit segments only, at their cells.
func TestFaceLines(t *testing.T) {
	f := Face{Scale: 1}
	if w, h := f.Dims(); w != 24 || h != 5 {
		t.Errorf("line face %dx%d", w, h)
	}
	if w, h := (Face{}).Dims(); w != 16 || h != 5 {
		t.Errorf("small line face %dx%d", w, h)
	}
	s := NewScreen(24, 5)
	f.Draw(s, 0, 0, [4]byte{Glyph('1'), 0, 0, 0}, false, true, Bold, Dim)
	for y := 0; y < 5; y++ {
		for x := 0; x < 24; x++ {
			c := s.c[y*s.W+x]
			want := x == 4 && y >= 1
			if want != (c.Ch == '|') {
				t.Errorf("1 at %d,%d: %q", x, y, c.Ch)
			}
			if c.Attr == Dim {
				t.Errorf("an unlit line segment drawn at %d,%d", x, y)
			}
		}
	}
}

// Glyph is the clock's own font: the same bits the hardware shows.
func TestGlyph(t *testing.T) {
	if Glyph('1') != 0x06 || Glyph('0') != 0x3f || Glyph('8') != 0x7f || Glyph('-') != 0x40 {
		t.Errorf("font bits moved: 1=%#x 0=%#x 8=%#x -=%#x", Glyph('1'), Glyph('0'), Glyph('8'), Glyph('-'))
	}
}

// The moods: the clock's state and its age decide; "responding" thinks
// first, then speaks.
func TestMoodOf(t *testing.T) {
	now := time.Date(2026, 11, 30, 11, 0, 0, 0, time.UTC)
	cases := []struct {
		state string
		for_  time.Duration
		want  Mood
	}{
		{"idle", time.Second, MoodNone},
		{"", time.Second, MoodNone},
		{"listening", time.Second, MoodListening},
		{"responding", 0, MoodThinking},
		{"responding", 1499 * time.Millisecond, MoodThinking},
		{"responding", 1500 * time.Millisecond, MoodSpeaking},
		{"responding", time.Minute, MoodSpeaking},
	}
	for _, c := range cases {
		if got := MoodOf(c.state, now.Add(-c.for_), now); got != c.want {
			t.Errorf("%s for %v: mood %d, want %d", c.state, c.for_, got, c.want)
		}
	}
}

// The eyes animate: a seeded pair is reproducible, blinks come within a
// few seconds, and the time is shown when nothing happens.
func TestEyesFrames(t *testing.T) {
	now := time.Date(2026, 11, 30, 11, 0, 0, 0, time.UTC)
	e := NewEyes(7)
	if _, _, ok := e.Frame(MoodNone, now); ok {
		t.Error("idle: no eyes")
	}
	// listening: the wake pop, then open eyes on the middle digits
	g, _, ok := e.Frame(MoodListening, now)
	if !ok || g[1] != eyeDown || g[2] != eyeDown || g[0] != 0 || g[3] != 0 {
		t.Errorf("wake pop: %x %v", g, ok)
	}
	g, _, _ = e.Frame(MoodListening, now.Add(400*time.Millisecond))
	if g[1] != eyeOpen || g[2] != eyeOpen {
		t.Errorf("open eyes: %x", g)
	}
	// a blink: some frame within 6 s shows shut eyes
	shut := false
	for i := 0; i < 600; i++ {
		g, _, _ = e.Frame(MoodListening, now.Add(time.Duration(i)*10*time.Millisecond))
		if g[1] == eyeShut && g[2] == eyeShut {
			shut = true
			break
		}
	}
	if !shut {
		t.Error("no blink within 6 s")
	}
	// speaking: the colon is the mouth and moves
	e = NewEyes(3)
	on, off := 0, 0
	for i := 0; i < 100; i++ {
		_, colon, ok := e.Frame(MoodSpeaking, now.Add(time.Duration(i)*20*time.Millisecond))
		if !ok {
			t.Fatal("speaking: eyes")
		}
		if colon {
			on++
		} else {
			off++
		}
	}
	if on == 0 || off == 0 {
		t.Errorf("the mouth never moved: on %d off %d", on, off)
	}
	// the same seed gives the same show
	a, b := NewEyes(42), NewEyes(42)
	var ga, gb [][4]byte
	for i := 0; i < 300; i++ {
		t := now.Add(time.Duration(i) * 20 * time.Millisecond)
		x, _, _ := a.Frame(MoodListening, t)
		y, _, _ := b.Frame(MoodListening, t)
		ga, gb = append(ga, x), append(gb, y)
	}
	if !bytes.Equal([]byte(ga[0][:]), []byte(gb[0][:])) || len(ga) != len(gb) {
		t.Error("the same seed must give the same frames")
	}
	for i := range ga {
		if ga[i] != gb[i] {
			t.Fatalf("frame %d differs: %x vs %x", i, ga[i], gb[i])
		}
	}
	// back to idle, then listening again: it starts over
	if _, _, ok := a.Frame(MoodNone, now.Add(10*time.Second)); ok {
		t.Error("idle again: no eyes")
	}
	g, _, _ = a.Frame(MoodListening, now.Add(11*time.Second))
	if g[1] != eyeDown {
		t.Errorf("the wake pop again: %x", g)
	}
}
