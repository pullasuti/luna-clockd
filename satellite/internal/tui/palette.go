package tui

// Palettes: the web UI's themes (THEMES in index.html) as foreground
// colours. A TUI paints no backgrounds (the terminal's own stays, which
// also keeps adb's pty and the clock's console safe): the card colours
// are not needed, the rest is here.

type Palette struct {
	Name string
	Fg   [3]uint8
	Dim  [3]uint8
	Acc  [3]uint8 // the accent: frames in focus, the current tab, values
	Acc2 [3]uint8 // the second accent (links, titles)
	Ok   [3]uint8
	Warn [3]uint8
	Bad  [3]uint8
	Line [3]uint8
	// Ghost: the unlit segments of the big digits, just above the
	// background (the LCD's faint segments)
	Ghost [3]uint8
}

var paletteDark = Palette{"dark", [3]uint8{0xe6, 0xe8, 0xeb}, [3]uint8{0x8b, 0x91, 0x9c}, [3]uint8{0x4f, 0x9d, 0xff},
	[3]uint8{0x9d, 0xb8, 0xff}, [3]uint8{0x3e, 0xcf, 0x8e}, [3]uint8{0xff, 0xc8, 0x57}, [3]uint8{0xff, 0x6b, 0x6b}, [3]uint8{0x2c, 0x30, 0x38},
	[3]uint8{0x23, 0x28, 0x31}}

var palettePurple = Palette{"purple", [3]uint8{0xf8, 0xf8, 0xf2}, [3]uint8{0xa9, 0xad, 0xc8}, [3]uint8{0xbd, 0x93, 0xf9},
	[3]uint8{0x8b, 0xbe, 0xf2}, [3]uint8{0x50, 0xfa, 0x7b}, [3]uint8{0xf1, 0xfa, 0x8c}, [3]uint8{0xff, 0x55, 0x55}, [3]uint8{0x44, 0x47, 0x5a},
	[3]uint8{0x34, 0x37, 0x46}}

var paletteLight = Palette{"light", [3]uint8{0x1d, 0x20, 0x26}, [3]uint8{0x5f, 0x66, 0x70}, [3]uint8{0x1f, 0x6f, 0xeb},
	[3]uint8{0x5b, 0x53, 0xc6}, [3]uint8{0x1a, 0x7f, 0x37}, [3]uint8{0x9a, 0x67, 0x00}, [3]uint8{0xcf, 0x22, 0x2e}, [3]uint8{0xdd, 0xe1, 0xe6},
	[3]uint8{0xe8, 0xeb, 0xef}}

var palettes = []Palette{paletteDark, palettePurple, paletteLight}

// Theme returns the named palette ("" and unknown: the dark one).
func Theme(name string) Palette { return paletteByName(name) }

// paletteByName finds a palette ("" and unknown: the dark one).
func paletteByName(name string) Palette {
	for _, p := range palettes {
		if p.Name == name {
			return p
		}
	}
	return paletteDark
}

// rgb of a colour index (0: the terminal's own foreground).
func (p Palette) rgb(idx int) [3]uint8 {
	switch idx {
	case CBad:
		return p.Bad
	case COk:
		return p.Ok
	case CWarn:
		return p.Warn
	case CAcc:
		return p.Acc
	case CAcc2:
		return p.Acc2
	case CDim:
		return p.Dim
	case CLine:
		return p.Line
	case CGhost:
		return p.Ghost
	}
	return p.Fg
}

// xterm256 is the nearest of the 256-colour palette's colours: the 6x6x6
// cube for colours with life in them, the 24 greys for the rest.
func xterm256(c [3]uint8) int {
	r, g, b := int(c[0]), int(c[1]), int(c[2])
	if r == g && g == b {
		if r < 8 {
			return 16
		}
		if r > 248 {
			return 231
		}
		return 232 + (r-8)/10
	}
	q := func(v int) int {
		if v < 48 {
			return 0
		}
		if v < 115 {
			return 1
		}
		return (v - 35) / 40
	}
	return 16 + 36*q(r) + 6*q(g) + q(b)
}
