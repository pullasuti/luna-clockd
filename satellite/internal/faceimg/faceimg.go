// Package faceimg draws the clock's face, as GET /api/face reports it, as an
// image: the same picture as the web page's, ported from its FACE table and
// buildFace/paintFace (internal/web/ui/index.html) into geometry.go. Stdlib
// only, so a TUI can show the face through a terminal's picture protocol, or
// turn it into braille; the picture is deterministic for the same input.
//
// The port keeps the page's layout, segment hexagons, icon outlines, the
// body's rounded outline, the status LEDs with their glow, the night light
// and the brightness rule (lit segments at opacity 0.45 + 0.55*(br-1)/15,
// unlit ones faint). Simplified: the labels (AM PM, weekday names) are a
// single-stroke font, not the page's system font; the body is one background
// colour, not its vertical gradient; the page's tilt easter egg is not drawn.
package faceimg

import (
	"image"
	"image/color"
	"math"
)

// Face is GET /api/face: the raw TM1652 grid bytes (see internal/display),
// the display brightness 1..16, the status LEDs (RGB per LED, 0..255) and the
// night light (0..255). Moving says the digits animate faster than the
// half-second blinks; Live false means the display is off and the bytes are
// not current (the picture still shows them, callers check it themselves).
type Face struct {
	Live       bool     `json:"live"`
	A          [6]int   `json:"a"`
	B          [6]int   `json:"b"`
	Brightness int      `json:"brightness"`
	LEDs       [][3]int `json:"leds"`
	NightLight int      `json:"night_light"`
	Moving     bool     `json:"moving"`
}

// Theme is what the picture is drawn with. Lit and Ghost colour the lit and
// the unlit segments (the page keeps the unlit ones faintly visible at 3 %
// opacity); Background is the colour behind everything, the face's body and
// the margin around it. With Transparent the background is left out, so the
// picture shows on the terminal's own background.
type Theme struct {
	Lit         color.RGBA
	Ghost       color.RGBA
	Background  color.RGBA
	Transparent bool
	// Body: with Transparent, fill the clock's body with Background anyway
	// (only the corners around it stay transparent), so the face reads on a
	// light or grey terminal too
	Body bool
}

// DefaultTheme is the web page's dark look: the segments in their near-white
// (#f3f6fa), unlit at the page's .03 opacity (alpha 8), on the face's dark
// panel (the middle of its gradient).
var DefaultTheme = Theme{
	Lit:        color.RGBA{0xf3, 0xf6, 0xfa, 0xff},
	Ghost:      color.RGBA{0xf3, 0xf6, 0xfa, 0x08},
	Background: color.RGBA{0x0f, 0x0f, 0x12, 0xff},
}

// Opacity is the lit segments' opacity at a display brightness, the page's
// rule: 0.45 at brightness 1 up to 1 at 16; 0 counts as 16, and it never
// exceeds 1.
func Opacity(brightness int) float64 {
	if brightness == 0 {
		brightness = 16
	}
	return min(1, 0.45+0.55*float64(max(0, brightness-1))/15)
}

// Size is the picture's size for a width: the page's viewBox, 1120 x 690.
func Size(width int) (w, h int) {
	if width < 1 {
		return 0, 0
	}
	return width, (width*int(viewH) + int(viewW)/2) / int(viewW)
}

// Render draws the face at the given pixel width (nil for a width below 1);
// the height follows from the face's aspect ratio.
func Render(f Face, width int, th Theme) *image.RGBA {
	w, h := Size(width)
	if w == 0 {
		return nil
	}
	sx, sy := float64(w)/viewW, float64(h)/viewH
	L := newLayer(w, h)
	if !th.Transparent {
		L.clear(th.Background)
	}
	if f.NightLight > 0 {
		nightGlow(L, f.NightLight, sx, sy)
	}
	// the body: its inside shows the background (the night light glows from
	// under it), its outline is drawn
	body := bodyMask(sx, sy, w, h)
	if th.Transparent && !th.Body {
		L.erase(body)
	} else {
		L.over(body, th.Background, 1)
	}
	L.over(outlineMask(sx, sy, w, h), bodyStroke, 1)
	L.over(shapeMask(highlight.pixels(sx, sy), w, h), white, 0.10)
	for i := 0; i < 4; i++ {
		var c [3]int
		if i < len(f.LEDs) {
			c = f.LEDs[i]
		}
		drawLED(L, i, c, sx, sy, w, h)
	}
	// the segments: lit and unlit coverage, the lit ones blurred for the glow
	op := Opacity(f.Brightness)
	lit, ghost := make([]float32, w*h), make([]float32, w*h)
	for i, seg := range Table {
		m := shapeMask(shapes[i].pixels(sx, sy), w, h)
		if m == nil {
			continue
		}
		if v := grid(f, seg.Chip, seg.Grid); v&seg.Mask == seg.Mask {
			m.maxInto(lit, w)
		} else {
			m.maxInto(ghost, w)
		}
	}
	var glow []float32
	if g := gaussian(lit, w, h, float32(segSigma*sx)); g != nil {
		glow = g
	}
	drawSegments(L, lit, glow, ghost, op, th)
	return L.image()
}

// grid is a chip's grid byte, 0 for a grid the face does not have.
func grid(f Face, chip byte, g int) int {
	if g < 0 || g > 5 {
		return 0
	}
	if chip == 'a' {
		return f.A[g]
	}
	return f.B[g]
}

// drawSegments composites the segments: the glow under the lit shapes, both
// at the brightness opacity (the page scales the whole group), then the
// unlit ones at the ghost colour's alpha.
func drawSegments(L *layer, lit, glow, ghost []float32, op float64, th Theme) {
	r, g, b, _ := unit(th.Lit)
	gr, gg, gb, ga := unit(th.Ghost)
	k := float32(op)
	for i, c := range lit {
		if c == 0 && glow == nil && ghost[i] == 0 {
			continue
		}
		if c > 0 || glow != nil {
			m := c
			if glow != nil {
				m = c + glow[i]*(1-c) // feMerge: the blur under the source
			}
			L.blend(i, r, g, b, k*m)
		}
		if gh := ghost[i]; gh > 0 {
			L.blend(i, gr, gg, gb, ga*k*gh)
		}
	}
}

// boxRows is the pixel row range covering the pixel-space y range ya..yb,
// with a one-pixel margin, clamped to the picture's h rows.
func boxRows(ya, yb float64, h int) (y0, n int) {
	y0 = max(int(math.Floor(ya))-1, 0)
	return y0, min(int(math.Ceil(yb))+1, h) - y0
}

// bodyMask covers the body's rounded rectangle; outlineMask its 3-unit stroke.
func bodyMask(sx, sy float64, w, h int) *mask {
	rc := rrect{(0 - viewX) * sx, (0 - viewY) * sy, (panelW - viewX) * sx, (panelH - viewY) * sy, bodyRadius * sx}
	y0, n := boxRows(rc.y0, rc.y1, h)
	return rasterize(0, y0, w, n, func(s *scan) {
		if sp, ok := rc.span(s.y); ok {
			s.sp = append(s.sp, sp)
		}
	})
}

func outlineMask(sx, sy float64, w, h int) *mask {
	hw := bodyLineWidth / 2
	outer := rrect{(-hw - viewX) * sx, (-hw - viewY) * sy, (panelW + hw - viewX) * sx, (panelH + hw - viewY) * sy, (bodyRadius + hw) * sx}
	inner := rrect{(hw - viewX) * sx, (hw - viewY) * sy, (panelW - hw - viewX) * sx, (panelH - hw - viewY) * sy, (bodyRadius - hw) * sx}
	y0, n := boxRows(outer.y0, outer.y1, h)
	return rasterize(0, y0, w, n, func(s *scan) {
		so, ok := outer.span(s.y)
		if !ok {
			return
		}
		if si, ok := inner.span(s.y); ok { // the ring: outside the inner edge
			s.sp = append(s.sp, span{so.xa, si.xa}, span{si.xb, so.xb})
		} else {
			s.sp = append(s.sp, so)
		}
	})
}

// nightGlow draws the night light: a soft orange ellipse under the clock
// (cx 500, cy 560, 560 x 70), its gradient falling from 0.9 at the centre,
// at the light's level (0..255). The body is drawn over it afterwards.
func nightGlow(L *layer, level int, sx, sy float64) {
	x0 := int(math.Floor((nightCX - nightRX - viewX) * sx))
	x1 := int(math.Ceil((nightCX + nightRX - viewX) * sx))
	y0 := int(math.Floor((nightCY - nightRY - viewY) * sy))
	y1 := int(math.Ceil((nightCY + nightRY - viewY) * sy))
	x0, y0 = max(x0, 0), max(y0, 0)
	x1, y1 = min(x1, L.w), min(y1, L.h)
	a := nightPeak * float64(level) / 255
	for py := y0; py < y1; py++ {
		ny := ((float64(py)+0.5)/sy + viewY - nightCY) / nightRY
		for px := x0; px < x1; px++ {
			nx := ((float64(px)+0.5)/sx + viewX - nightCX) / nightRX
			if q := nx*nx + ny*ny; q < 1 {
				L.blend(py*L.w+px, float32(nightColor.R)/255, float32(nightColor.G)/255, float32(nightColor.B)/255, float32(a*(1-math.Sqrt(q))))
			}
		}
	}
}

// drawLED draws status LED i (x 440 + i*40, y 62): an unlit one is a dark
// disc, a lit one its colour with the page's drop-shadow glow around it.
func drawLED(L *layer, i int, c [3]int, sx, sy float64, w, h int) {
	cx, cy := (ledX0+ledDY*float64(i)-viewX)*sx, (ledY-viewY)*sy
	lit := c[0]+c[1]+c[2] > 0
	if lit {
		r, g, b := float32(c[0])/255, float32(c[1])/255, float32(c[2])/255
		reach := (ledR + 4*ledSigma) * sx
		x0, x1 := max(int(cx-reach), 0), min(int(cx+reach)+2, w)
		y0, y1 := max(int(cy-reach), 0), min(int(cy+reach)+2, h)
		for py := y0; py < y1; py++ {
			for px := x0; px < x1; px++ {
				if a := halo(math.Hypot((float64(px)+0.5-cx)/sx, (float64(py)+0.5-cy)/sy)); a > 0 {
					L.blend(py*L.w+px, r, g, b, a)
				}
			}
		}
	}
	fill := ledOff
	if lit {
		fill = color.RGBA{uint8(c[0]), uint8(c[1]), uint8(c[2]), 0xff}
	}
	L.over(shapeMask(ledDiscs[i].pixels(sx, sy), w, h), fill, 1)
}

// Segments lists the names of the segments that are on, in Table order: the
// digit segments "a0.a" .. "a3.g" and "b0.a" .. "b1.g" (chip, grid, segment)
// and the icon groups by their internal/display names (alarm, mute, colon,
// am, pm, minus, hundred, fahrenheit, celsius, fog, warning, sun, cloudy,
// wind, snow, rain, thunder, W1 .. W7).
func Segments(f Face) []string {
	var out []string
	for _, seg := range Table {
		if v := grid(f, seg.Chip, seg.Grid); v&seg.Mask == seg.Mask {
			out = append(out, seg.Name)
		}
	}
	return out
}

// On says whether the named segment (see Segments) is lit.
func On(f Face, name string) bool {
	i, ok := byName[name]
	if !ok {
		return false
	}
	seg := Table[i]
	return grid(f, seg.Chip, seg.Grid)&seg.Mask == seg.Mask
}
