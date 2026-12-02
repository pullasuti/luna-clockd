// Package termgfx turns images and number series into what a text
// terminal can show: braille graphs, block sparklines, half-block cells and
// pixel images for the Kitty and Sixel graphics protocols. It is pure
// output: nothing here writes to a terminal, and it does not know the tui
// package; the TUI paints what it gets with its own cells and renderer.
//
// The graphs and the half-block cells are ordinary text cells and work
// everywhere the TUI works. The pixel images (kitty.go, sixel.go) are
// experimental: they step outside the text grid and a terminal without the
// protocol shows nothing for them, so a view needs a text face as well.
package termgfx

import (
	"image"
	"image/color"
	"image/draw"
	"math"
)

// Default cell size in pixels when the terminal's is not known: the usual
// monospace ratio of a 10 x 20 font.
const (
	DefaultCellW = 10
	DefaultCellH = 20
)

// Fit scales img down to fit a box of cols x rows cells, keeping its aspect
// ratio. A cell is cellW x cellH pixels; 0 means DefaultCellW or
// DefaultCellH. The result fills the box in one direction and is never
// enlarged: an image that already fits is returned as it is. Shrinking
// averages the source pixels under every destination pixel, which keeps
// text and thin lines readable. A box without cells gives an empty image.
func Fit(img image.Image, cols, rows, cellW, cellH int) image.Image {
	if cols <= 0 || rows <= 0 {
		return image.NewRGBA(image.Rect(0, 0, 0, 0))
	}
	cellW, cellH = cellSize(cellW, cellH)
	b := img.Bounds()
	boxW, boxH := cols*cellW, rows*cellH
	if b.Dx() <= boxW && b.Dy() <= boxH {
		return img
	}
	scale := math.Min(float64(boxW)/float64(b.Dx()), float64(boxH)/float64(b.Dy()))
	w := max(1, min(boxW, int(math.Round(float64(b.Dx())*scale))))
	h := max(1, min(boxH, int(math.Round(float64(b.Dy())*scale))))
	return resize(img, w, h)
}

func cellSize(w, h int) (int, int) {
	if w <= 0 {
		w = DefaultCellW
	}
	if h <= 0 {
		h = DefaultCellH
	}
	return w, h
}

// resize scales img to exactly w x h pixels by averaging the source pixels
// under every destination pixel (area average, so it also enlarges). The
// average is taken over premultiplied colours, so a transparent pixel never
// darkens the edge it touches. The same size copies the pixels unchanged.
func resize(img image.Image, w, h int) *image.RGBA {
	dst := image.NewRGBA(image.Rect(0, 0, max(0, w), max(0, h)))
	b := img.Bounds()
	if u, ok := img.(*image.Uniform); ok {
		// unbounded: every pixel is the same colour
		draw.Draw(dst, dst.Bounds(), u, image.Point{}, draw.Src)
		return dst
	}
	if w <= 0 || h <= 0 || b.Empty() {
		return dst
	}
	if w == b.Dx() && h == b.Dy() {
		draw.Draw(dst, dst.Bounds(), img, b.Min, draw.Src)
		return dst
	}
	xstep := float64(b.Dx()) / float64(w)
	ystep := float64(b.Dy()) / float64(h)
	for dy := 0; dy < h; dy++ {
		fy0 := float64(b.Min.Y) + float64(dy)*ystep
		fy1 := fy0 + ystep
		y0 := max(b.Min.Y, int(math.Floor(fy0)))
		y1 := min(b.Max.Y, int(math.Ceil(fy1)))
		for dx := 0; dx < w; dx++ {
			fx0 := float64(b.Min.X) + float64(dx)*xstep
			fx1 := fx0 + xstep
			x0 := max(b.Min.X, int(math.Floor(fx0)))
			x1 := min(b.Max.X, int(math.Ceil(fx1)))
			var sum, sr, sg, sb, sa float64
			for sy := y0; sy < y1; sy++ {
				wy := overlap(float64(sy), float64(sy+1), fy0, fy1)
				for sx := x0; sx < x1; sx++ {
					wt := wy * overlap(float64(sx), float64(sx+1), fx0, fx1)
					r, g, bl, a := img.At(sx, sy).RGBA()
					sr += float64(r) * wt
					sg += float64(g) * wt
					sb += float64(bl) * wt
					sa += float64(a) * wt
					sum += wt
				}
			}
			// the sums are 16-bit premultiplied; 257 is 0xffff / 255
			dst.SetRGBA(dx, dy, color.RGBA{
				R: uint8(math.Round(sr / sum / 257)),
				G: uint8(math.Round(sg / sum / 257)),
				B: uint8(math.Round(sb / sum / 257)),
				A: uint8(math.Round(sa / sum / 257)),
			})
		}
	}
	return dst
}

// overlap is how much of [a0, a1) lies inside [b0, b1).
func overlap(a0, a1, b0, b1 float64) float64 {
	return math.Max(0, math.Min(a1, b1)-math.Max(a0, b0))
}
