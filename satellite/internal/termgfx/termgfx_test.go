package termgfx

import (
	"image"
	"image/color"
	"testing"
)

func solid(w, h int, c color.NRGBA) *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, w, h))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			img.SetNRGBA(x, y, c)
		}
	}
	return img
}

func TestFitKeepsAspect(t *testing.T) {
	// 400x100 into a 20x20 cell box of 10x20 pixels (200x400): the width
	// limits, so 200x50, still 4:1 and exactly as wide as the box.
	got := Fit(solid(400, 100, color.NRGBA{R: 255, A: 255}), 20, 20, 10, 20)
	b := got.Bounds()
	if b.Dx() != 200 || b.Dy() != 50 {
		t.Fatalf("got %dx%d, want 200x50", b.Dx(), b.Dy())
	}
	if b.Min != image.Pt(0, 0) {
		t.Fatalf("origin %v, want 0,0", b.Min)
	}
	// the height limits: 100x800 into the same box (200x400)
	b = Fit(solid(100, 800, color.NRGBA{A: 255}), 20, 20, 10, 20).Bounds()
	if b.Dx() != 50 || b.Dy() != 400 {
		t.Fatalf("got %dx%d, want 50x400", b.Dx(), b.Dy())
	}
}

func TestFitCellSize(t *testing.T) {
	img := solid(400, 100, color.NRGBA{A: 255})
	// 0 is the default 10x20
	b := Fit(img, 20, 20, 0, 0).Bounds()
	if b.Dx() != 200 || b.Dy() != 50 {
		t.Fatalf("default cells: got %dx%d, want 200x50", b.Dx(), b.Dy())
	}
	// square cells make a 20x20 box
	b = Fit(img, 20, 20, 1, 1).Bounds()
	if b.Dx() != 20 || b.Dy() != 5 {
		t.Fatalf("1x1 cells: got %dx%d, want 20x5", b.Dx(), b.Dy())
	}
	// a sliver keeps one pixel
	b = Fit(solid(1000, 1, color.NRGBA{A: 255}), 20, 20, 10, 20).Bounds()
	if b.Dx() != 200 || b.Dy() != 1 {
		t.Fatalf("got %dx%d, want 200x1", b.Dx(), b.Dy())
	}
}

func TestFitNoUpscale(t *testing.T) {
	img := solid(50, 50, color.NRGBA{A: 255})
	if Fit(img, 20, 20, 10, 20) != img {
		t.Fatal("an image that fits must come back as it is")
	}
	if b := Fit(img, 0, 5, 10, 20).Bounds(); !b.Empty() {
		t.Fatalf("an empty box gave %v", b)
	}
}

func TestFitAverages(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	img.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	img.SetNRGBA(1, 0, color.NRGBA{G: 255, A: 255})
	img.SetNRGBA(0, 1, color.NRGBA{B: 255, A: 255})
	img.SetNRGBA(1, 1, color.NRGBA{R: 255, G: 255, B: 255, A: 255})
	// four colours into one pixel: their mean, 127.5 rounded up
	got := Fit(img, 1, 1, 1, 1).(*image.RGBA)
	if c := got.RGBAAt(0, 0); c != (color.RGBA{128, 128, 128, 255}) {
		t.Fatalf("got %v, want {128 128 128 255}", c)
	}
	// a transparent pixel does not darken its neighbour: a quarter of the
	// alpha, the colour untouched (64 is 255/4 rounded)
	img.SetNRGBA(1, 0, color.NRGBA{})
	img.SetNRGBA(0, 1, color.NRGBA{})
	img.SetNRGBA(1, 1, color.NRGBA{})
	got = Fit(img, 1, 1, 1, 1).(*image.RGBA)
	if c := got.RGBAAt(0, 0); c != (color.RGBA{64, 0, 0, 64}) {
		t.Fatalf("got %v, want {64 0 0 64}", c)
	}
}

func TestFitKeepsContent(t *testing.T) {
	red := color.NRGBA{R: 200, G: 30, B: 30, A: 255}
	got := Fit(solid(40, 40, red), 2, 2, 1, 1).(*image.RGBA)
	for y := 0; y < 2; y++ {
		for x := 0; x < 2; x++ {
			if c := got.RGBAAt(x, y); c != (color.RGBA{200, 30, 30, 255}) {
				t.Fatalf("pixel %d,%d is %v, want {200 30 30 255}", x, y, c)
			}
		}
	}
}

func TestResizeNonZeroOrigin(t *testing.T) {
	// a sub-image's pixels are its own, whatever its bounds say
	img := solid(4, 4, color.NRGBA{R: 255, A: 255})
	img.SetNRGBA(1, 1, color.NRGBA{B: 255, A: 255})
	sub := img.SubImage(image.Rect(1, 1, 2, 2)).(*image.NRGBA)
	got := resize(sub, 1, 1)
	if c := got.RGBAAt(0, 0); c != (color.RGBA{0, 0, 255, 255}) {
		t.Fatalf("got %v, want blue", c)
	}
	got = resize(sub, 0, 3)
	if !got.Bounds().Empty() {
		t.Fatal("width 0 must give an empty image")
	}
}

func TestResizeSameSizeCopies(t *testing.T) {
	img := solid(3, 7, color.NRGBA{R: 1, G: 2, B: 3, A: 4})
	got := resize(img, 3, 7)
	if c := got.RGBAAt(2, 6); c != (color.RGBA{0, 0, 0, 4}) {
		t.Fatalf("got %v, want the premultiplied pixel", c)
	}
}
