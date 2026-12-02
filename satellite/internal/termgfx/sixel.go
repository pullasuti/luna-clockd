package termgfx

import (
	"image"
	"image/color"
	"strconv"
)

// Sixel, DEC's pixel pictures from 1987, experimental: xterm (with the
// sixel feature), mintty, foot, kitty, wezterm and Windows Terminal show
// them; the Linux console does not. The same rules as for Kitty apply: not
// part of the text grid, send once per change, nothing to delete (the
// cells under it are simply redrawn), and the cursor ends up below the
// picture.

// SixelDefaultColors is the palette size Sixel uses for maxColors <= 0.
const SixelDefaultColors = 64

// SixelMaxColors caps maxColors: a terminal has 256 colour registers.
const SixelMaxColors = 256

// Sixel returns img as a sixel picture, or nil for an empty image. The
// envelope is DCS "0;1;0q" (P2 = 1: pixels not painted stay transparent,
// the background shows), raster attributes "1;1;width;height" (square
// pixels), then a colour map of the palette entries the picture uses, the
// pixels as sixel characters in bands of six rows, "$" between the colours
// of a band and "-" between bands, and ST. A run of four or more equal
// columns is written as "!n", and the empty columns at the right end of a
// colour's line are dropped. Pixels with alpha below 128 are not painted.
//
// The palette is fixed, not chosen from the picture: a cube of n levels
// per channel (n the largest with n^3 <= maxColors: 4 for the default 64,
// 6 from 240 up) plus the spare slots as a grey ramp; every pixel takes
// the nearest entry. That is fine for icons and diagrams and bands on
// photos. maxColors is at least 2 and at most SixelMaxColors.
func Sixel(img image.Image, maxColors int) []byte {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return nil
	}
	pal := sixelPalette(maxColors)
	idx := make([]int16, w*h) // palette index per pixel, -1: not painted
	used := make([]bool, len(pal))
	near := make(map[uint32]int16)
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			c := color.NRGBAModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
			if c.A < 128 {
				idx[y*w+x] = -1
				continue
			}
			key := uint32(c.R)<<16 | uint32(c.G)<<8 | uint32(c.B)
			k, ok := near[key]
			if !ok {
				k = nearest(pal, c)
				near[key] = k
			}
			idx[y*w+x] = k
			used[k] = true
		}
	}
	out := make([]byte, 0, w*h+64)
	out = append(out, "\x1bP0;1;0q\"1;1;"...)
	out = strconv.AppendInt(out, int64(w), 10)
	out = append(out, ';')
	out = strconv.AppendInt(out, int64(h), 10)
	for k := range pal {
		if used[k] {
			out = appendColor(out, int16(k), pal[k])
		}
	}
	var line []byte // one colour's sixel bytes (dot bits) across a band
	for y0 := 0; y0 < h; y0 += 6 {
		var band []int16 // the palette indices this band paints, in order
		for k := range pal {
			if used[k] && bandHas(idx, w, h, y0, int16(k)) {
				band = append(band, int16(k))
			}
		}
		for i, k := range band {
			line = sixelLine(line[:0], idx, w, h, y0, k)
			out = append(out, '#')
			out = strconv.AppendInt(out, int64(k), 10)
			out = sixelRuns(out, line)
			if i < len(band)-1 {
				out = append(out, '$')
			}
		}
		if y0+6 < h {
			out = append(out, '-')
		}
	}
	return append(out, "\x1b\\"...)
}

// appendColor writes a colour map entry: "#n;2;r;g;b" with 0-100 intensities.
func appendColor(out []byte, n int16, c color.NRGBA) []byte {
	out = append(out, '#')
	out = strconv.AppendInt(out, int64(n), 10)
	out = append(out, ";2;"...)
	for _, v := range []uint8{c.R, c.G, c.B} {
		out = strconv.AppendInt(out, int64((int(v)*100+127)/255), 10)
		out = append(out, ';')
	}
	return out[:len(out)-1]
}

// bandHas says whether band y0 (six rows) paints colour k.
func bandHas(idx []int16, w, h, y0 int, k int16) bool {
	for y := y0; y < min(y0+6, h); y++ {
		for x := 0; x < w; x++ {
			if idx[y*w+x] == k {
				return true
			}
		}
	}
	return false
}

// sixelLine fills line (grown as needed) with one byte per column: the
// bits of the six rows of band y0 that paint colour k (bit 0 is the top
// row).
func sixelLine(line []byte, idx []int16, w, h, y0 int, k int16) []byte {
	for x := 0; x < w; x++ {
		var bits byte
		for dy := 0; dy < 6 && y0+dy < h; dy++ {
			if idx[(y0+dy)*w+x] == k {
				bits |= 1 << dy
			}
		}
		line = append(line, bits)
	}
	return line
}

// sixelRuns appends line as sixel characters (the byte value plus '?'),
// runs of four or more equal columns as "!n", without the empty columns at
// its right end.
func sixelRuns(out, line []byte) []byte {
	end := len(line)
	for end > 0 && line[end-1] == 0 {
		end--
	}
	for x := 0; x < end; {
		x2 := x
		for x2 < end && line[x2] == line[x] {
			x2++
		}
		if n := x2 - x; n >= 4 {
			out = append(out, '!')
			out = strconv.AppendInt(out, int64(n), 10)
			out = append(out, line[x]+'?')
		} else {
			for i := 0; i < n; i++ {
				out = append(out, line[x]+'?')
			}
		}
		x = x2
	}
	return out
}

// nearest is the palette index closest to c in RGB.
func nearest(pal []color.NRGBA, c color.NRGBA) int16 {
	best, bestD := int16(0), int(1<<30)
	for i, p := range pal {
		dr, dg, db := int(p.R)-int(c.R), int(p.G)-int(c.G), int(p.B)-int(c.B)
		if d := dr*dr + dg*dg + db*db; d < bestD {
			best, bestD = int16(i), d
		}
	}
	return best
}

// sixelPalette is the fixed palette for maxColors: a cube of n levels per
// channel, then a grey ramp in the spare slots (offset by half a step, so
// it fills the gaps between the cube's greys).
func sixelPalette(maxColors int) []color.NRGBA {
	if maxColors <= 0 {
		maxColors = SixelDefaultColors
	}
	maxColors = min(SixelMaxColors, max(2, maxColors))
	n := 1
	for (n+1)*(n+1)*(n+1) <= maxColors {
		n++
	}
	level := func(i int) uint8 { return uint8(i * 255 / max(1, n-1)) }
	var pal []color.NRGBA
	for r := 0; r < n; r++ {
		for g := 0; g < n; g++ {
			for b := 0; b < n; b++ {
				pal = append(pal, color.NRGBA{R: level(r), G: level(g), B: level(b), A: 255})
			}
		}
	}
	for i, greys := 0, maxColors-n*n*n; i < greys; i++ {
		v := uint8((2*i + 1) * 255 / (2 * greys))
		pal = append(pal, color.NRGBA{R: v, G: v, B: v, A: 255})
	}
	return pal
}
