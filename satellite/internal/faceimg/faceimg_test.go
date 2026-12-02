package faceimg

import (
	"bytes"
	"encoding/json"
	"flag"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
)

var (
	pngPath  = flag.String("png", "", "write sample faces next to this file (out-12-34.png, out-all.png, out-clear.png) and exit")
	pngWidth = flag.Int("pngw", 1120, "their width in pixels (1120 is the page's viewBox, one pixel per panel unit)")
)

// sample is 12:34 with the colon, every LED blue, full brightness (segment
// bits as in internal/display: a=0 .. g=6).
func sample() Face {
	return Face{Live: true, A: [6]int{0x06, 0x5b, 0x4f, 0x66}, B: [6]int{0, 0, 0x0c}, Brightness: 16,
		LEDs: [][3]int{{0, 0, 255}, {0, 0, 255}, {0, 0, 255}, {0, 0, 255}}}
}

func probe() Theme { // black, red lit segments, no ghosts: pixels read directly
	return Theme{Lit: color.RGBA{255, 0, 0, 255}, Ghost: color.RGBA{255, 0, 0, 0}, Background: color.RGBA{0, 0, 0, 255}}
}

// at returns the pixel at panel coordinates (x, y) in a picture of width w.
func at(img *image.RGBA, x, y float64) color.RGBA {
	sx := float64(img.Bounds().Dx()) / viewW
	sy := float64(img.Bounds().Dy()) / viewH
	return img.At(int((x-viewX)*sx), int((y-viewY)*sy)).(color.RGBA)
}

// probePoint is a point on a shape: the centre of its first polygon, or the
// middle of its first stroke's first segment.
func probePoint(s *shape) pt {
	if len(s.polys) > 0 {
		var x0, y0, x1, y1 float64 = math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
		for _, p := range s.polys[0] {
			x0, y0, x1, y1 = math.Min(x0, p.x), math.Min(y0, p.y), math.Max(x1, p.x), math.Max(y1, p.y)
		}
		return pt{(x0 + x1) / 2, (y0 + y1) / 2}
	}
	a, b := s.strokes[0].pts[0], s.strokes[0].pts[1]
	return pt{(a.x + b.x) / 2, (a.y + b.y) / 2}
}

func near(t *testing.T, what string, got color.RGBA, want ...uint8) {
	t.Helper()
	if len(want) == 3 {
		want = append(want, 255)
	}
	for i, g := range []uint8{got.R, got.G, got.B, got.A} {
		if math.Abs(float64(g)-float64(want[i])) > 1 {
			t.Errorf("%s: got %v, want %v", what, got, want)
			return
		}
	}
}

func TestSize(t *testing.T) {
	for _, c := range []struct{ w, h int }{{1120, 690}, {440, 271}, {1, 1}} {
		if w, h := Size(c.w); w != c.w || h != c.h {
			t.Errorf("Size(%d) = %d x %d, want %d x %d", c.w, w, h, c.w, c.h)
		}
		if img := Render(sample(), c.w, DefaultTheme); img.Bounds().Dx() != c.w || img.Bounds().Dy() != c.h {
			t.Errorf("Render(%d): %v, want %d x %d", c.w, img.Bounds(), c.w, c.h)
		}
	}
	if w, h := Size(0); w != 0 || h != 0 || Render(sample(), 0, DefaultTheme) != nil {
		t.Error("width 0: Size and Render should give nothing")
	}
}

// TestLitSegment: every segment's probe point takes the lit colour when its
// bits are set, at full brightness, and the brightness's opacity otherwise.
func TestLitSegment(t *testing.T) {
	for i, seg := range Table {
		if raceOn && i%6 != 0 { // 132 full renders: every 6th under -race (~100 s otherwise)
			continue
		}
		f := Face{Brightness: 16, A: [6]int{0, 0, 0, 0}, B: [6]int{}}
		if seg.Chip == 'a' {
			f.A[seg.Grid] = seg.Mask
		} else {
			f.B[seg.Grid] = seg.Mask
		}
		p := probePoint(&shapes[i])
		img := Render(f, 1120, probe())
		near(t, seg.Name+" lit", at(img, p.x, p.y), 255, 0, 0)
		// dimmed: the page's opacity over black scales the colour
		f.Brightness = 8
		k := Opacity(8)
		near(t, seg.Name+" dim", at(Render(f, 1120, probe()), p.x, p.y), uint8(k*255+0.5), 0, 0)
		// and the neighbouring pixel just outside a digit segment is not lit
		if strings.HasSuffix(seg.Name, ".a") {
			if c := at(Render(f, 1120, probe()), p.x, p.y-20); c.R > 40 {
				t.Errorf("%s: 20 units above the segment is %v, want dark", seg.Name, c)
			}
		}
	}
}

func TestGhost(t *testing.T) {
	off := Face{Brightness: 16}
	p := probePoint(&shapes[byName["a0.a"]])
	// the default theme: the unlit segment is the lit colour at alpha 8 over
	// the background
	c := at(Render(off, 1120, DefaultTheme), p.x, p.y)
	for i, v := range []uint8{c.R, c.G, c.B} {
		bg := []uint8{DefaultTheme.Background.R, DefaultTheme.Background.G, DefaultTheme.Background.B}[i]
		lit := []uint8{DefaultTheme.Lit.R, DefaultTheme.Lit.G, DefaultTheme.Lit.B}[i]
		if want := float64(bg) + (float64(lit)-float64(bg))*8/255; math.Abs(float64(v)-want) > 1 {
			t.Errorf("ghost channel %d: got %d, want %.1f", i, v, want)
		}
	}
	if c.A != 255 {
		t.Errorf("ghost alpha: got %d, want 255", c.A)
	}
	// a theme with an opaque ghost: exactly that colour
	th := probe()
	th.Ghost = color.RGBA{0, 255, 0, 255}
	near(t, "opaque ghost", at(Render(off, 1120, th), p.x, p.y), 0, 255, 0)
	// the brightness dims the ghosts too (the page scales the whole group)
	off.Brightness = 1
	k := Opacity(1)
	c = at(Render(off, 1120, th), p.x, p.y)
	if math.Abs(float64(c.G)-255*k) > 1 || c.R != 0 {
		t.Errorf("ghost at brightness 1: got %v, want green at %.2f", c, k)
	}
}

func TestTransparent(t *testing.T) {
	th := DefaultTheme
	th.Transparent = true
	img := Render(Face{Brightness: 16}, 1120, th)
	for _, p := range [][2]float64{{-60, -70}, {500, 480}, {-30, 300}, {500, 5}} {
		if c := at(img, p[0], p[1]); c.A != 0 {
			t.Errorf("transparent at %v: %v, want alpha 0", p, c)
		}
	}
	// the body's outline is still drawn
	near(t, "outline", at(img, 500, 0.5), 0x33, 0x36, 0x3c)
	if c := at(img, 500, -2.5); c.A != 0 {
		t.Errorf("outside the outline: %v, want alpha 0", c)
	}
	// an unlit LED is a dark disc; a lit segment has alpha 255, a ghost 8
	near(t, "unlit LED", at(img, 440, 62), 0x1d, 0x1f, 0x23)
	on := Face{Brightness: 16, A: [6]int{0x40}} // a0.g
	p := probePoint(&shapes[byName["a0.g"]])
	near(t, "lit", at(Render(on, 1120, th), p.x, p.y), 0xf3, 0xf6, 0xfa)
	near(t, "ghost", at(Render(Face{Brightness: 16}, 1120, th), p.x, p.y), 8, 8, 8, 8)
}

func TestLED(t *testing.T) {
	f := sample()
	img := Render(f, 1120, DefaultTheme)
	for i := 0.0; i < 4; i++ {
		near(t, "LED", at(img, 440+40*i, 62), 0, 0, 255)
	}
	// the glow: blue only, fading with the distance (a blue halo dims the
	// other channels as it covers the background)
	bg := DefaultTheme.Background
	d1, d2 := at(img, 452, 62), at(img, 460, 62)
	if d1.B <= bg.B+5 || d1.B <= d2.B || d2.B < bg.B || d1.R != d1.G || d1.R > bg.R || d1.R < bg.R-2 {
		t.Errorf("glow: at +12 %v, at +20 %v, background %v", d1, d2, bg)
	}
	// over a transparent background the halo is blue at its own alpha
	clear := DefaultTheme
	clear.Transparent = true
	if c := at(Render(f, 1120, clear), 452, 62); c.R != 0 || c.G != 0 || c.B == 0 || c.B != c.A {
		t.Errorf("glow on transparent: %v, want pure blue at some alpha", c)
	}
	// unlit: a dark disc, no glow; a missing entry counts as off
	near(t, "unlit", at(Render(Face{Brightness: 16}, 1120, DefaultTheme), 480, 62), 0x1d, 0x1f, 0x23)
	f.LEDs = [][3]int{{0, 0, 255}}
	img = Render(f, 1120, DefaultTheme)
	near(t, "second LED", at(img, 480, 62), 0x1d, 0x1f, 0x23)
	near(t, "black LED", at(Render(Face{LEDs: [][3]int{{0, 0, 0}}}, 1120, DefaultTheme), 440, 62), 0x1d, 0x1f, 0x23)
}

func TestNightLight(t *testing.T) {
	th := DefaultTheme
	th.Transparent = true
	f := Face{Brightness: 16, NightLight: 255}
	img := Render(f, 1120, th)
	// the pixel at the ellipse's centre: its centre is half a unit off, so
	// the gradient is a touch below its 0.9 peak
	nd := math.Hypot(0.5/560, 0.5/70)
	a := 0.9 * (1 - nd)
	near(t, "glow centre", at(img, 500, 560), uint8(a*255+0.5), uint8(a*217+0.5), uint8(a*160+0.5), uint8(a*255+0.5))
	if c := at(img, 500, 530); c.A != 0 { // inside the body: covered
		t.Errorf("inside the body: %v, want alpha 0", c)
	}
	if c := at(img, 500, 700); c.A != 0 {
		t.Errorf("outside the ellipse: %v, want alpha 0", c)
	}
	// half level, half alpha
	a /= 2
	near(t, "half", at(Render(Face{Brightness: 16, NightLight: 128}, 1120, th), 500, 560), uint8(a*255+0.5), uint8(a*217+0.5), uint8(a*160+0.5), uint8(a*255+0.5))
}

func TestSegments(t *testing.T) {
	got := Segments(sample())
	want := []string{"a0.b", "a0.c", "a1.a", "a1.b", "a1.d", "a1.e", "a1.g", "a2.a", "a2.b", "a2.c", "a2.d", "a2.g",
		"a3.b", "a3.c", "a3.f", "a3.g", "colon"}
	if !slices.Equal(got, want) {
		t.Errorf("12:34: got %v, want %v", got, want)
	}
	if !On(sample(), "colon") || On(sample(), "alarm") || On(sample(), "nope") {
		t.Error("On: colon should be on, alarm and an unknown name off")
	}
	// the colon needs both bits, like the page draws it
	half := sample()
	half.B[2] = 0x04
	if On(half, "colon") || slices.Contains(Segments(half), "colon") {
		t.Error("colon with one bit: should be off")
	}
	// everything on: the whole table, in table order
	all := Face{A: [6]int{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, B: [6]int{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}}
	if got := Segments(all); len(got) != len(Table) || got[0] != "a0.a" || got[42] != "alarm" || got[len(got)-1] != "W7" {
		t.Errorf("all on: %d segments (%v ...), want %d", len(got), got[:3], len(Table))
	}
	if len(Table) != 66 || len(byName) != 66 {
		t.Errorf("table: %d segments, %d names, want 66", len(Table), len(byName))
	}
	for i, s := range Table {
		if byName[s.Name] != i {
			t.Errorf("byName[%s] = %d, want %d", s.Name, byName[s.Name], i)
		}
	}
}

func TestJSON(t *testing.T) {
	const j = `{"live":true,"a":[6,91,79,102,0,0],"b":[0,0,12,0,0,0],"brightness":12,"leds":[[0,0,255],[0,0,0],[0,0,0],[0,0,0]],"night_light":200,"ms":123,"moving":true}`
	var f Face
	if err := json.Unmarshal([]byte(j), &f); err != nil {
		t.Fatal(err)
	}
	want := Face{Live: true, A: [6]int{6, 91, 79, 102}, B: [6]int{0, 0, 12}, Brightness: 12, NightLight: 200, Moving: true,
		LEDs: [][3]int{{0, 0, 255}, {}, {}, {}}}
	if f.A != want.A || f.B != want.B || f.Brightness != want.Brightness || f.NightLight != want.NightLight ||
		f.Live != want.Live || f.Moving != want.Moving || !slices.Equal(f.LEDs, want.LEDs) {
		t.Errorf("decoded %+v, want %+v", f, want)
	}
	out, _ := json.Marshal(want)
	for _, k := range []string{`"live":true`, `"a":[6,91,79,102,0,0]`, `"b":[0,0,12,0,0,0]`, `"brightness":12`,
		`"leds":[[0,0,255],[0,0,0],[0,0,0],[0,0,0]]`, `"night_light":200`, `"moving":true`} {
		if !strings.Contains(string(out), k) {
			t.Errorf("marshalled face lacks %s: %s", k, out)
		}
	}
}

func TestOpacity(t *testing.T) {
	for _, c := range []struct {
		br int
		ok float64
	}{{16, 1}, {1, 0.45}, {0, 1}, {8, 0.45 + 0.55*7/15}, {-5, 0.45}, {20, 1}} {
		if o := Opacity(c.br); math.Abs(o-c.ok) > 1e-12 {
			t.Errorf("Opacity(%d) = %v, want %v", c.br, o, c.ok)
		}
	}
}

func TestDeterminism(t *testing.T) {
	a, b := Render(sample(), 440, DefaultTheme), Render(sample(), 440, DefaultTheme)
	if !bytes.Equal(a.Pix, b.Pix) {
		t.Error("two renders of the same face differ")
	}
	var pa, pb bytes.Buffer
	png.Encode(&pa, a)
	png.Encode(&pb, Render(sample(), 440, DefaultTheme))
	if !bytes.Equal(pa.Bytes(), pb.Bytes()) {
		t.Error("two PNGs of the same face differ")
	}
	// the brightness and the night light change the picture
	dim := sample()
	dim.Brightness = 1
	night := sample()
	night.NightLight = 255
	if bytes.Equal(a.Pix, Render(dim, 440, DefaultTheme).Pix) || bytes.Equal(a.Pix, Render(night, 440, DefaultTheme).Pix) {
		t.Error("brightness and night light should change the picture")
	}
}

// TestAllOn renders every segment at a few widths: no panic, the right size,
// and lit pixels at every probe point even at the smallest width.
func TestAllOn(t *testing.T) {
	all := Face{Brightness: 16, A: [6]int{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, B: [6]int{0xff, 0xff, 0xff, 0xff, 0xff, 0xff}, NightLight: 255}
	for _, w := range []int{1, 7, 240, 1120} {
		img := Render(all, w, DefaultTheme)
		if _, h := Size(w); img.Bounds().Dy() != h {
			t.Errorf("width %d: height %d, want %d", w, img.Bounds().Dy(), h)
		}
	}
	img := Render(all, 1120, probe())
	for i, seg := range Table {
		p := probePoint(&shapes[i])
		if c := at(img, p.x, p.y); c.R < 250 || c.G > 5 || c.B > 5 {
			t.Errorf("%s: probe %v, want red", seg.Name, c)
		}
	}
	// a moving, non-live face draws the same as a still live one
	still := all
	still.Live, still.Moving = false, false
	all.Live, all.Moving = false, true
	if !bytes.Equal(Render(all, 440, DefaultTheme).Pix, Render(still, 440, DefaultTheme).Pix) {
		t.Error("Live and Moving should not change the picture")
	}
}

// TestWritePNG writes the sample faces when asked (and nothing otherwise):
//
//	go test -run TestWritePNG -args -png /tmp/out.png [-pngw 440]
func TestWritePNG(t *testing.T) {
	if *pngPath == "" {
		t.Skip("set -png <file> to write sample faces")
	}
	all := Face{Brightness: 8, A: [6]int{0x7f, 0x7f, 0x7f, 0x7f, 0xff, 0xff}, B: [6]int{0x7f, 0x7f, 0xff, 0xff, 0xff, 0xff},
		LEDs: [][3]int{{0, 255, 0}, {255, 0, 0}, {0, 0, 255}, {255, 160, 0}}, NightLight: 160, Moving: true, Live: true}
	clear := DefaultTheme
	clear.Transparent = true
	base := strings.TrimSuffix(*pngPath, ".png")
	for _, s := range []struct {
		file, what string
		f          Face
		th         Theme
	}{
		{"12-34", "12:34, blue LEDs", sample(), DefaultTheme},
		{"all", "everything on, dim, night light", all, DefaultTheme},
		{"clear", "12:34 on the terminal's own background", sample(), clear},
	} {
		img := Render(s.f, *pngWidth, s.th)
		var buf bytes.Buffer
		if err := png.Encode(&buf, img); err != nil {
			t.Fatal(err)
		}
		path := base + "-" + s.file + ".png"
		if err := os.WriteFile(path, buf.Bytes(), 0o644); err != nil {
			t.Fatal(err)
		}
		t.Logf("wrote %s: %s (%dx%d)", path, s.what, img.Bounds().Dx(), img.Bounds().Dy())
	}
}

// Body: the margin stays transparent, the body is filled.
func TestTransparentBody(t *testing.T) {
	th := DefaultTheme
	th.Transparent, th.Body = true, true
	img := Render(Face{Live: true, Brightness: 16}, 440, th)
	w, h := Size(440)
	if c := img.RGBAAt(1, 1); c.A != 0 {
		t.Fatalf("corner %v", c)
	}
	if c := img.RGBAAt(w/2, h/2); c.A != 255 {
		t.Fatalf("body %v", c)
	}
}
