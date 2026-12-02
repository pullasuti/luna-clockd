package termgfx

import (
	"image"
	"image/color"
	"testing"
)

// Palette indices of the default 64-colour cube (4 levels per channel,
// 0, 85, 170, 255; index r*16 + g*4 + b): red is 48, blue 3, green 12,
// yellow 60, (170, 0, 0) 32, (170, 170, 170) 42.

func fill(img *image.NRGBA, c color.NRGBA) {
	for y := 0; y < img.Bounds().Dy(); y++ {
		for x := 0; x < img.Bounds().Dx(); x++ {
			img.SetNRGBA(x, y, c)
		}
	}
}

func TestSixelTwoColours(t *testing.T) {
	// 4x6: red left, blue right, one band; blue is palette index 3, so it
	// goes first; its two empty columns are literal "??", the rest runs of
	// two (below the ! threshold)
	img := image.NewNRGBA(image.Rect(0, 0, 4, 6))
	fill(img, color.NRGBA{R: 255, A: 255})
	for y := 0; y < 6; y++ {
		img.SetNRGBA(2, y, color.NRGBA{B: 255, A: 255})
		img.SetNRGBA(3, y, color.NRGBA{B: 255, A: 255})
	}
	got := string(Sixel(img, 0))
	want := "\x1bP0;1;0q\"1;1;4;6#3;2;0;0;100#48;2;100;0;0#3??~~$#48~~\x1b\\"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestSixelRuns(t *testing.T) {
	// one row of 8: a single dot per column is '@', eight in a row are !8@
	img := image.NewNRGBA(image.Rect(0, 0, 8, 1))
	fill(img, color.NRGBA{R: 255, A: 255})
	got := string(Sixel(img, 0))
	want := "\x1bP0;1;0q\"1;1;8;1#48;2;100;0;0#48!8@\x1b\\"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	// three do not make a run
	img = image.NewNRGBA(image.Rect(0, 0, 3, 1))
	fill(img, color.NRGBA{R: 255, A: 255})
	if got := string(Sixel(img, 0)); got != "\x1bP0;1;0q\"1;1;3;1#48;2;100;0;0#48@@@\x1b\\" {
		t.Fatalf("got %q", got)
	}
}

func TestSixelBands(t *testing.T) {
	// 3x7 red: six full rows (~), then a seventh alone (@), "-" between;
	// three equal columns are still written out
	img := image.NewNRGBA(image.Rect(0, 0, 3, 7))
	fill(img, color.NRGBA{R: 255, A: 255})
	got := string(Sixel(img, 0))
	want := "\x1bP0;1;0q\"1;1;3;7#48;2;100;0;0#48~~~-#48@@@\x1b\\"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	// 2x12: green over yellow, one colour per band
	img = image.NewNRGBA(image.Rect(0, 0, 2, 12))
	fill(img, color.NRGBA{G: 255, A: 255})
	for y := 6; y < 12; y++ {
		img.SetNRGBA(0, y, color.NRGBA{R: 255, G: 255, A: 255})
		img.SetNRGBA(1, y, color.NRGBA{R: 255, G: 255, A: 255})
	}
	got = string(Sixel(img, 0))
	want = "\x1bP0;1;0q\"1;1;2;12#12;2;0;100;0#60;2;100;100;0#12~~-#60~~\x1b\\"
	if got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestSixelTransparency(t *testing.T) {
	// one row: its dot is bit 0, '@'. A transparent column at the right is
	// dropped, not painted.
	img := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	img.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	got := string(Sixel(img, 0))
	if want := "\x1bP0;1;0q\"1;1;2;1#48;2;100;0;0#48@\x1b\\"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
	// fully transparent: the envelope and raster, nothing else
	img.SetNRGBA(0, 0, color.NRGBA{A: 127})
	if got := string(Sixel(img, 0)); got != "\x1bP0;1;0q\"1;1;2;1\x1b\\" {
		t.Fatalf("got %q", got)
	}
	// alpha 128 is painted, with its own colour (0, 0, 128 -> 0, 0, 170)
	img.SetNRGBA(0, 0, color.NRGBA{B: 128, A: 128})
	if got := string(Sixel(img, 0)); got != "\x1bP0;1;0q\"1;1;2;1#2;2;0;0;67#2@\x1b\\" {
		t.Fatalf("got %q", got)
	}
	// an empty image gives nil
	if Sixel(image.NewNRGBA(image.Rect(0, 0, 0, 3)), 0) != nil {
		t.Fatal("an empty image must give nil")
	}
}

func TestSixelEmptyBand(t *testing.T) {
	// one lit pixel, then bands with nothing in them: just the "-"s
	img := image.NewNRGBA(image.Rect(0, 0, 1, 13))
	img.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	got := string(Sixel(img, 0))
	if want := "\x1bP0;1;0q\"1;1;1;13#48;2;100;0;0#48@--\x1b\\"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestSixelNearest(t *testing.T) {
	// a fixed palette: the nearest entry, intensity in percent (one row, so
	// every pixel is '@')
	img := image.NewNRGBA(image.Rect(0, 0, 1, 1))
	img.SetNRGBA(0, 0, color.NRGBA{R: 200, G: 30, B: 30, A: 255})
	if got := string(Sixel(img, 0)); got != "\x1bP0;1;0q\"1;1;1;1#32;2;67;0;0#32@\x1b\\" {
		t.Fatalf("got %q", got)
	}
	img.SetNRGBA(0, 0, color.NRGBA{R: 128, G: 128, B: 128, A: 255})
	if got := string(Sixel(img, 0)); got != "\x1bP0;1;0q\"1;1;1;1#42;2;67;67;67#42@\x1b\\" {
		t.Fatalf("got %q", got)
	}
	// with 16 colours the grey ramp lands closer: entry 12 is grey 143
	if got := string(Sixel(img, 16)); got != "\x1bP0;1;0q\"1;1;1;1#12;2;56;56;56#12@\x1b\\" {
		t.Fatalf("got %q", got)
	}
}

func TestSixelPalette(t *testing.T) {
	black := color.NRGBA{A: 255}
	white := color.NRGBA{R: 255, G: 255, B: 255, A: 255}
	grey := color.NRGBA{R: 127, G: 127, B: 127, A: 255}
	for _, c := range []struct {
		max, n, cube int // maxColors, colours, cube entries in it
		last         color.NRGBA
	}{
		{0, 64, 64, white}, // the default: a 4x4x4 cube, no ramp
		{8, 8, 8, white},   // 2x2x2
		{2, 2, 1, grey},    // one cube colour and one grey
		{1, 2, 1, grey},    // clamped up to 2
		{1000, 256, 216, color.NRGBA{R: 251, G: 251, B: 251, A: 255}}, // clamped down: 6x6x6 and 40 greys, the ramp a half step short of white
	} {
		pal := sixelPalette(c.max)
		if len(pal) != c.n {
			t.Errorf("sixelPalette(%d): %d colours, want %d", c.max, len(pal), c.n)
			continue
		}
		// the cube starts at black and, with two or more levels, ends at white
		if pal[0] != black || (c.cube > 1 && pal[c.cube-1] != white) {
			t.Errorf("sixelPalette(%d): first %v, cube end %v", c.max, pal[0], pal[c.cube-1])
		}
		if pal[len(pal)-1] != c.last {
			t.Errorf("sixelPalette(%d): last %v, want %v", c.max, pal[len(pal)-1], c.last)
		}
	}
	if p := sixelPalette(0); p[42] != (color.NRGBA{R: 170, G: 170, B: 170, A: 255}) {
		t.Errorf("entry 42 of the default palette is %v, want grey 170", p[42])
	}
}
