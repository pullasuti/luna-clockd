package termgfx

import (
	"image"
	"image/color"
	"testing"
)

var (
	red   = color.RGBA{255, 0, 0, 255}
	blue  = color.RGBA{0, 0, 255, 255}
	green = color.RGBA{0, 255, 0, 255}
	white = color.RGBA{255, 255, 255, 255}
)

func TestHalfBlocksTwoHalves(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))   // 2 cells wide, 1 tall
	img.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255}) // top-left red
	img.SetNRGBA(0, 1, color.NRGBA{B: 255, A: 255}) // bottom-left blue
	img.SetNRGBA(1, 1, color.NRGBA{G: 255, A: 255}) // bottom-right green, top right transparent
	got := HalfBlocks(img, 2, 1)
	want := [][]Cell{{
		{Ch: '▀', Fg: red, Bg: blue, HasBg: true},
		{Ch: '▄', Fg: green},
	}}
	if len(got) != 1 || len(got[0]) != 2 || got[0][0] != want[0][0] || got[0][1] != want[0][1] {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestHalfBlocksTransparency(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 4, 2))
	img.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255}) // top only: ▀ with Fg
	img.SetNRGBA(2, 0, color.NRGBA{R: 255, A: 255}) // both halves red: █
	img.SetNRGBA(2, 1, color.NRGBA{R: 255, A: 255}) //
	img.SetNRGBA(3, 1, color.NRGBA{R: 255, A: 200}) // bottom only, translucent: ▄ with pure Fg
	want := []Cell{{Ch: '▀', Fg: red}, {Ch: ' '}, {Ch: '█', Fg: red}, {Ch: '▄', Fg: red}}
	got := HalfBlocks(img, 4, 1)
	if len(got) != 1 {
		t.Fatalf("got %d rows, want 1", len(got))
	}
	for x := range want {
		if got[0][x] != want[x] {
			t.Errorf("cell %d: got %+v, want %+v", x, got[0][x], want[x])
		}
	}
}

func TestHalfBlocksSameColourNoBg(t *testing.T) {
	// a 1x1 image fills any box: every cell both halves of one colour
	got := HalfBlocks(image.NewUniform(color.NRGBA{G: 255, A: 255}), 3, 2)
	if len(got) != 2 {
		t.Fatalf("got %d rows, want 2", len(got))
	}
	for _, row := range got {
		if len(row) != 3 {
			t.Fatalf("got %d cells, want 3", len(row))
		}
		for _, c := range row {
			if c != (Cell{Ch: '█', Fg: green}) {
				t.Fatalf("got %+v, want █ green without background", c)
			}
		}
	}
}

func TestHalfBlocksScales(t *testing.T) {
	// 4x4, red and blue over green, into 2x2 cells (2x4 pixels): halved
	// horizontally, rows unchanged, so each cell row is one source band
	img := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	for y := 0; y < 4; y++ {
		for x := 0; x < 4; x++ {
			c := color.NRGBA{R: 255, A: 255}
			if x >= 2 {
				c = color.NRGBA{B: 255, A: 255}
			}
			if y >= 2 {
				c = color.NRGBA{G: 255, A: 255}
			}
			img.SetNRGBA(x, y, c)
		}
	}
	got := HalfBlocks(img, 2, 2)
	want := [][]Cell{
		{{Ch: '█', Fg: red}, {Ch: '█', Fg: blue}},
		{{Ch: '█', Fg: green}, {Ch: '█', Fg: green}},
	}
	if len(got) != 2 || len(got[0]) != 2 || len(got[1]) != 2 {
		t.Fatalf("shape %d x %d", len(got), len(got[0]))
	}
	for y := range want {
		for x := range want[y] {
			if got[y][x] != want[y][x] {
				t.Errorf("cell %d,%d: got %+v, want %+v", x, y, got[y][x], want[y][x])
			}
		}
	}
	// the same 4x4 into 2x1 cells: each cell is halved and halved again
	// vertically, top the red or blue half, bottom green
	got = HalfBlocks(img, 2, 1)
	want = [][]Cell{{
		{Ch: '▀', Fg: red, Bg: green, HasBg: true},
		{Ch: '▀', Fg: blue, Bg: green, HasBg: true},
	}}
	if len(got) != 1 || got[0][0] != want[0][0] || got[0][1] != want[0][1] {
		t.Fatalf("got %+v, want %+v", got, want)
	}
}

func TestHalfBlocksAverages(t *testing.T) {
	// red and blue side by side into one cell: both halves the mean colour,
	// so one █; the rows come back top first
	img := image.NewNRGBA(image.Rect(0, 0, 2, 1))
	img.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	img.SetNRGBA(1, 0, color.NRGBA{B: 255, A: 255})
	got := HalfBlocks(img, 1, 1)
	if len(got) != 1 || got[0][0] != (Cell{Ch: '█', Fg: color.RGBA{128, 0, 128, 255}}) {
		t.Fatalf("got %+v, want a purple █", got)
	}
}

func TestHalfBlocksEmpty(t *testing.T) {
	if HalfBlocks(image.NewUniform(white), 0, 3) != nil || HalfBlocks(image.NewUniform(white), 3, 0) != nil {
		t.Fatal("no cells must give nil")
	}
	if got := HalfBlocks(solid(2, 2, color.NRGBA{R: 255, A: 255}), 4, 1); len(got) != 1 || len(got[0]) != 4 {
		t.Fatalf("got %+v, want one row of 4 cells", got)
	}
}
