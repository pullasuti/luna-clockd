package faceimg

import (
	"image/color"
	"regexp"
	"strconv"
)

// The face's geometry, ported from the web page (internal/web/ui/index.html:
// the FACE table, buildFace and paintFace). Panel units, measured from a
// photo of the face with every segment lit: the face is 1000 x 534, the
// picture is the page's viewBox -60 -70 1120 690 around it. The table's
// entries are kept as the page writes them and parsed here, and
// face_table_test.go compares this file with the page, so a change there
// fails here until it is ported.

const (
	panelW, panelH = 1000.0, 534.0 // the face
	viewX, viewY   = -60.0, -70.0  // the picture's viewBox: -60 -70 1120 690
	viewW, viewH   = 1120.0, 690.0
)

// The page's drawing of the face around the segments (buildFace, CSS .face-svg).
const (
	bodyRadius    = 155.0 // the body's corners (rect rx)
	bodyLineWidth = 3.0   // its outline's stroke width
	ledR          = 7.0   // a status LED disc
	ledSigma      = 4.0   // its glow: drop-shadow 8px blur radius is a std deviation of 4
	segSigma      = 2.5   // the segments' glow: feGaussianBlur stdDeviation
	iconStroke    = 2.4   // .face-svg .ico { stroke-width } (symbol units)
	fogStroke     = 4.5   // .face-svg .ln.fog { stroke-width }
	labelTracking = 0.02  // their letter spacing in em
	labelWeight   = 0.12  // our single-stroke labels: stroke width in em, about the page's 600 weight
)

// labelSizes are the page's label font sizes (panel units): .face-svg text
// (the weekday names, class wd) and text.ft (AM PM).
var labelSizes = map[string]float64{"wd": 33, "ft": 31}

// Colours of the page's drawing.
var (
	bodyStroke = color.RGBA{0x33, 0x36, 0x3c, 0xff} // the body's outline
	ledOff     = color.RGBA{0x1d, 0x1f, 0x23, 0xff} // an unlit status LED
	nightColor = color.RGBA{0xff, 0xd9, 0xa0, 0xff} // the night light's glow (#ffd9a0)
	white      = color.RGBA{0xff, 0xff, 0xff, 0xff}
)

// shape is one LED group: filled polygons and stroked outlines, panel units.
type shape struct {
	polys   [][]pt
	strokes []stroke
}

// stroke is a polyline with round caps and joins.
type stroke struct {
	pts []pt
	w   float64 // full width, panel units
}

// Segment is one LED group of the face: the grid byte it lives in (chip 'a'
// or 'b') and the bits it needs. A group with two bits (the colon, the "1"
// of 1xx) is on only when both are set, as the page draws it.
type Segment struct {
	Name string
	Chip byte
	Grid int
	Mask int
}

var (
	// Table lists every segment in the page's FACE order: the four big digits
	// a0..a3 (grids of chip a, segments a..g = bit 0..6), the two small digits
	// b0, b1, then the icon groups of chip b, named as in internal/display.
	Table  []Segment
	shapes []shape        // parallel to Table
	byName map[string]int // Table index by name
)

func init() {
	for _, d := range digitRects {
		for i, poly := range segs(d.x0, d.y0, d.w, d.h, d.t) {
			add(Segment{Name: string(d.chip) + strconv.Itoa(d.grid) + "." + string(rune('a'+i)), Chip: d.chip, Grid: d.grid, Mask: 1 << i}, &shape{polys: [][]pt{poly}})
		}
	}
	for _, ic := range faceIcons {
		add(Segment{Name: ic.name, Chip: 'b', Grid: ic.grid, Mask: ic.mask}, parseIcon(ic.src))
	}
	for i, wd := range weekdays {
		add(Segment{Name: "W" + strconv.Itoa(i+1), Chip: 'b', Grid: 5, Mask: 1 << i}, text(wd.name, wd.x, weekdayY, labelSizes["wd"]))
	}
	byName = make(map[string]int, len(Table))
	for i, s := range Table {
		byName[s.Name] = i
	}
}

func add(seg Segment, sh *shape) {
	Table = append(Table, seg)
	shapes = append(shapes, *sh)
}

// ---- the page's segment shapes (FACE) ----

// hseg is a horizontal segment: a long hexagon with 45-degree ends.
func hseg(xa, xb, yc, t float64) []pt {
	return []pt{{xa, yc}, {xa + t/2, yc - t/2}, {xb - t/2, yc - t/2}, {xb, yc}, {xb - t/2, yc + t/2}, {xa + t/2, yc + t/2}}
}

// vseg is a vertical segment.
func vseg(xc, ya, yb, t float64) []pt {
	return []pt{{xc, ya}, {xc + t/2, ya + t/2}, {xc + t/2, yb - t/2}, {xc, yb}, {xc - t/2, yb - t/2}, {xc - t/2, ya + t/2}}
}

// segs are the seven segments a..g of the box (x0, y0, w, h) with stroke t
// and the gap g between neighbours (max(1.6, t*0.3) by default).
func segs(x0, y0, w, h, t float64) [7][]pt {
	g := max(1.6, t*0.3)
	L, R, T, B := x0+t/2, x0+w-t/2, y0+t/2, y0+h-t/2
	M := (T + B) / 2
	return [7][]pt{hseg(L+g, R-g, T, t), vseg(R, T+g, M-g, t), vseg(R, M+g, B-g, t), hseg(L+g, R-g, B, t),
		vseg(L, M+g, B-g, t), vseg(L, T+g, M-g, t), hseg(L+g, R-g, M, t)}
}

// digitRects are the FACE table's digit boxes: chip, grid, x0, y0, w, h, t.
var digitRects = []struct {
	chip         byte
	grid         int
	x0, y0, w, h float64
	t            float64
}{
	{'a', 0, 249.0, 169.0, 99.2, 164.0, 16},
	{'a', 1, 368.1, 169.0, 100.8, 164.0, 16},
	{'a', 2, 535.6, 169.0, 100.0, 164.0, 16},
	{'a', 3, 655.4, 169.0, 105.6, 164.0, 16},
	{'b', 0, 567.3, 343.3, 52.4, 96.7, 8},
	{'b', 1, 638.8, 343.3, 52.3, 96.7, 8},
}

// faceIcons is the page's icon(...) list as it is written there (grid, mask
// and the drawing), each with the LED group's name from internal/display.
var faceIcons = []struct {
	name       string
	grid, mask int
	src        string
}{
	{"alarm", 2, 0x01, "use('alarm-clock', 203.8, 197.5, 40)"},
	{"mute", 2, 0x02, "use('mic-off', 204.9, 308.0, 38)"},
	{"colon", 2, 0x0c, `<rect x="495" y="210.1" width="16" height="16"/><rect x="495" y="274.3" width="16" height="16"/>`},
	{"am", 2, 0x10, `<text x="805.5" y="207.8" text-anchor="middle" class="ft">AM</text>`},
	{"pm", 2, 0x20, `<text x="805.5" y="323.5" text-anchor="middle" class="ft">PM</text>`},
	{"minus", 3, 0x01, "hseg(485.6, 527.6, 390.5, 11)"},
	{"hundred", 3, 0x06, "vseg(550.6, 352.8, 389.2, 9) + vseg(550.6, 393.2, 429.6, 9)"},
	{"fahrenheit", 3, 0x08, "pick(segs(701, 344, 17, 34, 4.5), 'abfg') + pick(segs(724, 344, 28, 45, 7), 'afeg')"},
	{"celsius", 3, 0x10, "pick(segs(701, 397, 17, 34, 4.5), 'abfg') + pick(segs(724, 397, 28, 41, 7), 'afed')"},
	{"fog", 3, 0x20, `<path class="ln fog" d="M433.2 354.5H463.3M433.2 365.5H463.3M433.2 376.5H463.3"/>`},
	{"warning", 3, 0x40, "use('circle-alert', 449.5, 420.1, 38)"},
	{"sun", 4, 0x01, "use('sun', 270.4, 365.5, 38)"},
	{"cloudy", 4, 0x02, "use('cloud-sun', 270.4, 420.1, 38)"},
	{"wind", 4, 0x04, "use('wind', 330.4, 365.5, 38)"},
	{"snow", 4, 0x08, "use('cloud-snow', 330.0, 420.1, 38)"},
	{"rain", 4, 0x10, "use('cloud-rain', 389.1, 365.5, 38)"},
	{"thunder", 4, 0x20, "use('cloud-lightning', 389.1, 420.1, 38)"},
}

// weekdays are the W1..W7 labels at their x (the baseline is weekdayY); W1 is
// Sunday.
var weekdays = []struct {
	x    float64
	name string
}{
	{284.7, "Sun"}, {363.7, "Mon"}, {437.5, "Tue"}, {510.6, "Wed"}, {583.6, "Thu"}, {657.4, "Fri"}, {726.1, "Sat"},
}

const weekdayY = 160.3

// lucide holds the symbol outlines the icon groups use (use(...) above), as
// the page's sprite writes them: Lucide (https://lucide.dev, ISC licence, see
// internal/web/LICENSE-lucide.txt), a 24 x 24 box, stroke only.
var lucide = map[string]string{
	"alarm-clock":     `<circle cx="12" cy="13" r="8" /> <path d="M12 9v4l2 2" /> <path d="M5 3 2 6" /> <path d="m22 6-3-3" /> <path d="M6.38 18.7 4 21" /> <path d="M17.64 18.67 20 21" />`,
	"mic-off":         `<path d="M12 19v3" /> <path d="M15 9.34V5a3 3 0 0 0-5.68-1.33" /> <path d="M16.95 16.95A7 7 0 0 1 5 12v-2" /> <path d="M18.89 13.23A7 7 0 0 0 19 12v-2" /> <path d="m2 2 20 20" /> <path d="M9 9v3a3 3 0 0 0 5.12 2.12" />`,
	"circle-alert":    `<circle cx="12" cy="12" r="10" /> <line x1="12" x2="12" y1="8" y2="12" /> <line x1="12" x2="12.01" y1="16" y2="16" />`,
	"sun":             `<circle cx="12" cy="12" r="4" /> <path d="M12 2v2" /> <path d="M12 20v2" /> <path d="m4.93 4.93 1.41 1.41" /> <path d="m17.66 17.66 1.41 1.41" /> <path d="M2 12h2" /> <path d="M20 12h2" /> <path d="m6.34 17.66-1.41 1.41" /> <path d="m19.07 4.93-1.41 1.41" />`,
	"cloud-sun":       `<path d="M12 2v2" /> <path d="m4.93 4.93 1.41 1.41" /> <path d="M20 12h2" /> <path d="m19.07 4.93-1.41 1.41" /> <path d="M15.947 12.65a4 4 0 0 0-5.925-4.128" /> <path d="M13 22H7a5 5 0 1 1 4.9-6H13a3 3 0 0 1 0 6Z" />`,
	"wind":            `<path d="M12.8 19.6A2 2 0 1 0 14 16H2" /> <path d="M17.5 8a2.5 2.5 0 1 1 2 4H2" /> <path d="M9.8 4.4A2 2 0 1 1 11 8H2" />`,
	"cloud-snow":      `<path d="M4 14.899A7 7 0 1 1 15.71 8h1.79a4.5 4.5 0 0 1 2.5 8.242" /> <path d="M8 15h.01" /> <path d="M8 19h.01" /> <path d="M12 17h.01" /> <path d="M12 21h.01" /> <path d="M16 15h.01" /> <path d="M16 19h.01" />`,
	"cloud-rain":      `<path d="M4 14.899A7 7 0 1 1 15.71 8h1.79a4.5 4.5 0 0 1 2.5 8.242" /> <path d="M16 14v6" /> <path d="M8 14v6" /> <path d="M12 16v6" />`,
	"cloud-lightning": `<path d="M6 16.326A7 7 0 1 1 15.71 8h1.79a4.5 4.5 0 0 1 .5 8.973" /> <path d="m13 12-3 5h4l-3 5" />`,
}

var (
	reUse  = regexp.MustCompile(`^use\('([\w-]+)', ([\d.]+), ([\d.]+), ([\d.]+)\)$`)
	reRect = regexp.MustCompile(`<rect x="([\d.]+)" y="([\d.]+)" width="([\d.]+)" height="([\d.]+)"/>`)
	reText = regexp.MustCompile(`^<text x="([\d.]+)" y="([\d.]+)" text-anchor="middle" class="(\w+)">([A-Za-z]+)</text>$`)
	reHseg = regexp.MustCompile(`^hseg\(([\d.]+), ([\d.]+), ([\d.]+), ([\d.]+)\)$`)
	reVseg = regexp.MustCompile(`^vseg\(([\d.]+), ([\d.]+), ([\d.]+), ([\d.]+)\)(?: \+ vseg\(([\d.]+), ([\d.]+), ([\d.]+), ([\d.]+)\))?$`)
	rePick = regexp.MustCompile(`pick\(segs\(([\d.]+), ([\d.]+), ([\d.]+), ([\d.]+), ([\d.]+)\), '(\w+)'\)`)
	reFog  = regexp.MustCompile(`^<path class="ln fog" d="([^"]+)"/>$`)
)

// parseIcon draws one icon(...) entry of the FACE table: the page writes a
// Lucide symbol (use), rects, a label, hexagon segments or the fog lines.
func parseIcon(src string) *shape {
	s := &shape{}
	nums := func(m []string) []float64 {
		v := make([]float64, len(m))
		for i, t := range m {
			v[i], _ = strconv.ParseFloat(t, 64)
		}
		return v
	}
	if m := reUse.FindStringSubmatch(src); m != nil {
		v := nums(m[2:5])
		return use(m[1], v[0], v[1], v[2])
	}
	if m := reRect.FindAllStringSubmatch(src, -1); len(m) > 0 {
		for _, r := range m {
			v := nums(r[1:5])
			s.polys = append(s.polys, []pt{{v[0], v[1]}, {v[0] + v[2], v[1]}, {v[0] + v[2], v[1] + v[3]}, {v[0], v[1] + v[3]}})
		}
		return s
	}
	if m := reText.FindStringSubmatch(src); m != nil {
		v := nums(m[1:3])
		return text(m[4], v[0], v[1], labelSizes[m[3]])
	}
	if m := reHseg.FindStringSubmatch(src); m != nil {
		v := nums(m[1:5])
		s.polys = append(s.polys, hseg(v[0], v[1], v[2], v[3]))
		return s
	}
	if m := reVseg.FindStringSubmatch(src); m != nil {
		v := nums(m[1:5])
		s.polys = append(s.polys, vseg(v[0], v[1], v[2], v[3]))
		if m[5] != "" {
			v = nums(m[5:9])
			s.polys = append(s.polys, vseg(v[0], v[1], v[2], v[3]))
		}
		return s
	}
	if m := rePick.FindAllStringSubmatch(src, -1); len(m) > 0 {
		for _, p := range m {
			v := nums(p[1:6])
			sg := segs(v[0], v[1], v[2], v[3], v[4])
			for _, k := range p[6] {
				s.polys = append(s.polys, sg[k-'a'])
			}
		}
		return s
	}
	if m := reFog.FindStringSubmatch(src); m != nil {
		for _, sub := range svgPath(m[1], func(x, y float64) (float64, float64) { return x, y }) {
			s.strokes = append(s.strokes, stroke{sub, fogStroke})
		}
		return s
	}
	panic("faceimg: icon drawing not understood: " + src)
}

// use places a Lucide symbol centred in a size x size box at (x, y), stroked
// with the page's .ico width (2.4 symbol units, so it scales with the box).
func use(name string, x, y, size float64) *shape {
	s := &shape{}
	k := size / 24
	for _, sub := range symbol(lucide[name]) {
		pts := make([]pt, len(sub))
		for i, p := range sub {
			pts[i] = pt{x - size/2 + p.x*k, y - size/2 + p.y*k}
		}
		s.strokes = append(s.strokes, stroke{pts, iconStroke * k})
	}
	return s
}

// text draws a label centred at x with its baseline at y, in the package's
// single-stroke font at the font size (em) size.
func text(str string, x, y, size float64) *shape {
	s := &shape{}
	total := 0.0
	for _, c := range []byte(str) {
		total += (glyphs[c].adv + labelTracking) * size
	}
	pen := x - total/2
	for _, c := range []byte(str) {
		gl := glyphs[c]
		for _, sub := range svgPath(gl.d, func(gx, gy float64) (float64, float64) { return pen + gx*size, y + gy*size }) {
			s.strokes = append(s.strokes, stroke{sub, labelWeight * size})
		}
		pen += (gl.adv + labelTracking) * size
	}
	return s
}

// glyphs is a single-stroke font for the face's labels (AM PM, the weekday
// names): em units, y down, the baseline at 0, cap height .72, x-height .52,
// ascenders to .74. Stroked at labelWeight em it stands in for the page's
// 600 weight system-ui.
var glyphs = map[byte]struct {
	adv float64
	d   string
}{
	'A': {0.70, "M0 0 L.35 -.72 L.7 0 M.13 -.25 H.57"},
	'M': {0.88, "M0 0 V-.72 L.44 -.16 L.88 -.72 V0"},
	'P': {0.58, "M0 0 V-.72 H.38 A.17 .15 0 0 1 .38 -.42 H0"},
	'S': {0.60, "M.55 -.63 C.5 -.7 .42 -.73 .3 -.73 C.16 -.73 .07 -.66 .07 -.56 C.07 -.46 .15 -.41 .3 -.37 C.45 -.33 .55 -.28 .55 -.17 C.55 -.06 .45 .01 .3 .01 C.17 .01 .07 -.03 .02 -.1"},
	'T': {0.60, "M0 -.72 H.6 M.3 -.72 V0"},
	'W': {0.95, "M0 -.72 L.22 0 L.47 -.6 L.72 0 L.95 -.72"},
	'F': {0.52, "M0 0 V-.72 H.52 M0 -.38 H.42"},
	'a': {0.56, "M.5 -.52 V0 M.5 -.3 C.5 -.46 .42 -.54 .28 -.54 C.12 -.54 .03 -.44 .03 -.27 C.03 -.1 .12 .01 .28 .01 C.42 .01 .5 -.08 .5 -.2"},
	'd': {0.58, "M.5 0 V-.74 M.5 -.3 C.5 -.46 .42 -.54 .28 -.54 C.12 -.54 .03 -.44 .03 -.27 C.03 -.1 .12 .01 .28 .01 C.42 .01 .5 -.08 .5 -.2"},
	'e': {0.56, "M.04 -.28 H.5 C.5 -.45 .42 -.54 .27 -.54 C.1 -.54 .03 -.42 .03 -.27 C.03 -.1 .13 .01 .28 .01 C.38 .01 .45 -.02 .5 -.08"},
	'h': {0.56, "M0 0 V-.74 M0 -.4 C.04 -.5 .14 -.54 .26 -.54 C.42 -.54 .5 -.46 .5 -.32 V0"},
	'i': {0.12, "M.06 0 V-.52 M.06 -.7 V-.71"},
	'n': {0.56, "M0 0 V-.52 M0 -.36 C.04 -.48 .14 -.54 .26 -.54 C.42 -.54 .5 -.46 .5 -.32 V0"},
	'o': {0.58, "M.29 -.54 A.29 .26 0 1 0 .29 -.02 A.29 .26 0 1 0 .29 -.54"},
	'r': {0.40, "M0 0 V-.52 M0 -.36 C.06 -.5 .18 -.55 .38 -.52"},
	't': {0.40, "M.2 -.72 V-.1 C.2 -.02 .26 .01 .36 .01 M.02 -.52 H.38"},
	'u': {0.56, "M0 -.52 V-.2 A.2 .2 0 0 0 .4 -.2 V0 M.4 -.52 V0"},
}

// The rest of the page's drawing: the night light's glow (an ellipse under
// the clock), the highlight along the body's top edge, and the status LEDs.
const (
	nightCX, nightCY, nightRX, nightRY = 500.0, 560.0, 560.0, 70.0
	nightPeak                          = 0.9 // its gradient's centre opacity
	ledX0, ledDY, ledY                 = 440.0, 40.0, 62.0
)

var highlight = &shape{strokes: []stroke{{pts: []pt{{150, 14}, {850, 14}}, w: 5}}}

// ledDiscs are the four status LEDs (x 440 + i*40, y 62, radius 7).
var ledDiscs = func() [4]shape {
	var d [4]shape
	for i := range d {
		d[i] = shape{polys: [][]pt{ring(ledX0+ledDY*float64(i), ledY, ledR, ledR, 64)}}
	}
	return d
}()
