package termgfx

import (
	"image"
	"image/color"
)

// Cell is one half-block cell for the TUI to paint: the rune, its
// foreground and, when HasBg is set, the background to paint under it.
type Cell struct {
	Ch    rune
	Fg    color.RGBA
	Bg    color.RGBA
	HasBg bool
}

// HalfBlocks draws img as cols x rows cells of two vertical pixels each:
// '▀' shows the top pixel as Fg and the bottom one as Bg. A transparent
// half (alpha below 128) is left to the terminal's own background: '▀' with
// only Fg when the bottom half is transparent, '▄' with only Fg when the
// top one is, ' ' when both are. Two opaque halves of one colour are '█'
// with only Fg, so a cell needs a background only where its two halves
// differ. An opaque half is shown fully opaque with its own colour (the
// alpha is dropped). The image is stretched to the cells, so fit it first
// (Fit) to keep its aspect ratio. Rows come back top first; cols or rows
// <= 0 gives nil.
func HalfBlocks(img image.Image, cols, rows int) [][]Cell {
	if cols <= 0 || rows <= 0 {
		return nil
	}
	small := resize(img, cols, rows*2)
	out := make([][]Cell, rows)
	for y := range out {
		row := make([]Cell, cols)
		for x := range row {
			row[x] = halfCell(small.RGBAAt(x, 2*y), small.RGBAAt(x, 2*y+1))
		}
		out[y] = row
	}
	return out
}

// halfCell is the cell for a top and a bottom pixel.
func halfCell(top, bottom color.RGBA) Cell {
	t, b := top.A >= 128, bottom.A >= 128
	switch {
	case t && b:
		ft, fb := opaque(top), opaque(bottom)
		if ft == fb {
			return Cell{Ch: '█', Fg: ft}
		}
		return Cell{Ch: '▀', Fg: ft, Bg: fb, HasBg: true}
	case t:
		return Cell{Ch: '▀', Fg: opaque(top)}
	case b:
		return Cell{Ch: '▄', Fg: opaque(bottom)}
	}
	return Cell{Ch: ' '}
}

// opaque returns c un-premultiplied and fully opaque.
func opaque(c color.RGBA) color.RGBA {
	n := color.NRGBAModel.Convert(c).(color.NRGBA)
	return color.RGBA{R: n.R, G: n.G, B: n.B, A: 255}
}
