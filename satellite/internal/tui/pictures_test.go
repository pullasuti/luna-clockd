package tui

import (
	"bytes"
	"strings"
	"testing"

	"lenovo-satellite/internal/faceimg"
)

// A look is sent once, then re-shown by its id; no picture wanted takes
// it away; exit forgets them all.
func TestPictureCache(t *testing.T) {
	var out bytes.Buffer
	m := fixture()
	a := &App{Model: m, Out: &out, rend: NewRenderer(&bytes.Buffer{}, StyleTrue, Palette{})}
	a.rend.Flush(NewScreen(10, 5)) // the first flush clears
	a.rend.Flush(NewScreen(10, 5))
	on := faceimg.Face{Live: true, Brightness: 16, A: [6]int{1}}
	off := faceimg.Face{Live: true, Brightness: 16}
	spot := func(f faceimg.Face) *PictureSpot {
		return &PictureSpot{X: 2, Y: 3, Cols: 20, Rows: 5, Face: f, PxW: 200}
	}
	m.Picture = spot(on)
	a.showPicture()
	first := out.String()
	if !strings.Contains(first, "a=T") || !strings.Contains(first, "\x1b[4;3H") {
		t.Fatalf("first: %q", first[:min(80, len(first))])
	}
	out.Reset()
	a.showPicture()
	if out.Len() != 0 {
		t.Fatal("the same picture is not sent again")
	}
	m.Picture = spot(off)
	a.showPicture()
	m.Picture = spot(on)
	out.Reset()
	a.showPicture()
	if s := out.String(); strings.Contains(s, "a=T") || !strings.Contains(s, "a=p") {
		t.Fatalf("a kept look is re-shown, not sent: %q", s)
	}
	out.Reset()
	m.Picture = nil
	a.showPicture()
	if !strings.Contains(out.String(), "d=a") {
		t.Fatal("no picture wanted: it goes")
	}
	out.Reset()
	a.forgetPictures()
	if !strings.Contains(out.String(), "d=A") {
		t.Fatal("exit forgets them")
	}
}
