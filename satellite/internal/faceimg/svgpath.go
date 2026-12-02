package faceimg

import (
	"math"
	"regexp"
	"strconv"
)

// A small SVG reader for the geometry the page uses: path data (M L H V C
// A Z, absolute and relative) flattened to polylines, and the circle, line
// and path elements of a Lucide symbol. Curves are flattened at a fixed
// resolution: an arc in steps of 7.5 degrees, a cubic in 16.

// pt is a point in panel units (the face is 1000 x 534).
type pt struct{ x, y float64 }

// svgPath flattens path d into subpaths; a closed subpath ends with its start
// point, so stroking it closes the ring. tf maps the path's coordinates to
// panel units.
func svgPath(d string, tf func(x, y float64) (float64, float64)) [][]pt {
	r := pathReader{s: d}
	var subs [][]pt
	var cur []pt
	var x, y, sx, sy float64
	cmd := byte(0)
	flush := func() {
		if len(cur) > 0 {
			subs = append(subs, cur)
		}
		cur = nil
	}
	put := func(nx, ny float64) {
		px, py := tf(nx, ny)
		cur = append(cur, pt{px, py})
	}
	for r.more() {
		if isLetter(r.peek()) {
			cmd = r.next()
		}
		switch cmd {
		case 'M', 'm':
			nx, ny := r.num(), r.num()
			if cmd == 'm' {
				nx, ny = nx+x, ny+y
			}
			flush()
			x, y, sx, sy = nx, ny, nx, ny
			put(x, y)
			if cmd == 'M' {
				cmd = 'L'
			} else {
				cmd = 'l'
			}
		case 'L', 'l':
			nx, ny := r.num(), r.num()
			if cmd == 'l' {
				nx, ny = nx+x, ny+y
			}
			x, y = nx, ny
			put(x, y)
		case 'H', 'h':
			nx := r.num()
			if cmd == 'h' {
				nx += x
			}
			x = nx
			put(x, y)
		case 'V', 'v':
			ny := r.num()
			if cmd == 'v' {
				ny += y
			}
			y = ny
			put(x, y)
		case 'C', 'c':
			x1, y1, x2, y2, nx, ny := r.num(), r.num(), r.num(), r.num(), r.num(), r.num()
			if cmd == 'c' {
				x1, y1, x2, y2, nx, ny = x1+x, y1+y, x2+x, y2+y, nx+x, ny+y
			}
			for k := 1; k <= 16; k++ {
				t := float64(k) / 16
				u := 1 - t
				put(u*u*u*x+3*u*u*t*x1+3*u*t*t*x2+t*t*t*nx, u*u*u*y+3*u*u*t*y1+3*u*t*t*y2+t*t*t*ny)
			}
			x, y = nx, ny
		case 'A', 'a':
			rx, ry, phi := r.num(), r.num(), r.num()*math.Pi/180
			laf, sf := r.flag(), r.flag()
			nx, ny := r.num(), r.num()
			if cmd == 'a' {
				nx, ny = nx+x, ny+y
			}
			for _, p := range arcPoints(x, y, rx, ry, phi, laf, sf, nx, ny) {
				put(p.x, p.y)
			}
			x, y = nx, ny
		case 'Z', 'z':
			if len(cur) > 0 {
				cur = append(cur, cur[0])
			}
			x, y = sx, sy
			flush()
		default:
			panic("faceimg: svg path command " + string(cmd))
		}
	}
	flush()
	return subs
}

// arcPoints samples an SVG arc from (x0, y0) to (x1, y1): the endpoint to
// centre parameterisation of the SVG spec (F.6.5).
func arcPoints(x0, y0, rx, ry, phi, laf, sf, x1, y1 float64) []pt {
	if rx == 0 || ry == 0 {
		return []pt{{x1, y1}}
	}
	cos, sin := math.Cos(phi), math.Sin(phi)
	dx, dy := (x0-x1)/2, (y0-y1)/2
	xp := cos*dx + sin*dy // the start, from the midpoint
	yp := -sin*dx + cos*dy
	if l := xp*xp/(rx*rx) + yp*yp/(ry*ry); l > 1 { // too small for the chord: scale up
		s := math.Sqrt(l)
		rx, ry = rx*s, ry*s
	}
	num := rx*rx*ry*ry - rx*rx*yp*yp - ry*ry*xp*xp
	if num < 0 {
		num = 0
	}
	coef := 0.0
	if den := rx*rx*yp*yp + ry*ry*xp*xp; den > 0 {
		coef = math.Sqrt(num / den)
		if laf == sf {
			coef = -coef
		}
	}
	cxp, cyp := coef*rx*yp/ry, -coef*ry*xp/rx
	cx, cy := cos*cxp-sin*cyp+(x0+x1)/2, sin*cxp+cos*cyp+(y0+y1)/2
	ux, uy := (xp-cxp)/rx, (yp-cyp)/ry
	vx, vy := (-xp-cxp)/rx, (-yp-cyp)/ry
	t1 := math.Atan2(uy, ux)
	dt := math.Atan2(ux*vy-uy*vx, ux*vx+uy*vy)
	if sf == 0 && dt > 0 {
		dt -= 2 * math.Pi
	} else if sf == 1 && dt < 0 {
		dt += 2 * math.Pi
	}
	n := max(1, int(math.Ceil(math.Abs(dt)/(2*math.Pi/48))))
	pts := make([]pt, 0, n+1)
	for k := 1; k <= n; k++ {
		t := t1 + dt*float64(k)/float64(n)
		px, py := rx*math.Cos(t), ry*math.Sin(t)
		pts = append(pts, pt{cos*px - sin*py + cx, sin*px + cos*py + cy})
	}
	return pts
}

type pathReader struct {
	s string
	i int
}

func isLetter(c byte) bool { return c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' }
func isDigit(c byte) bool  { return c >= '0' && c <= '9' }

func (r *pathReader) skip() {
	for r.i < len(r.s) && (r.s[r.i] == ' ' || r.s[r.i] == ',' || r.s[r.i] == '\t' || r.s[r.i] == '\n' || r.s[r.i] == '\r') {
		r.i++
	}
}

func (r *pathReader) peek() byte {
	r.skip()
	if r.i >= len(r.s) {
		return 0
	}
	return r.s[r.i]
}

func (r *pathReader) next() byte {
	c := r.peek()
	r.i++
	return c
}

func (r *pathReader) more() bool {
	r.skip()
	return r.i < len(r.s)
}

// num reads the next number ("3", "-5.68", ".01", "1e-3"; a sign after a
// digit starts a new one).
func (r *pathReader) num() float64 {
	r.skip()
	start := r.i
	if r.i < len(r.s) && (r.s[r.i] == '+' || r.s[r.i] == '-') {
		r.i++
	}
	for r.i < len(r.s) && isDigit(r.s[r.i]) {
		r.i++
	}
	if r.i < len(r.s) && r.s[r.i] == '.' {
		r.i++
		for r.i < len(r.s) && isDigit(r.s[r.i]) {
			r.i++
		}
	}
	if r.i < len(r.s) && (r.s[r.i] == 'e' || r.s[r.i] == 'E') {
		j := r.i + 1
		if j < len(r.s) && (r.s[j] == '+' || r.s[j] == '-') {
			j++
		}
		if j < len(r.s) && isDigit(r.s[j]) {
			for r.i = j; r.i < len(r.s) && isDigit(r.s[r.i]); r.i++ {
			}
		}
	}
	f, err := strconv.ParseFloat(r.s[start:r.i], 64)
	if err != nil {
		panic("faceimg: bad number in path " + r.s)
	}
	return f
}

// flag reads an arc flag (one digit, no separator needed).
func (r *pathReader) flag() float64 {
	c := r.next()
	if c == '1' {
		return 1
	}
	return 0
}

// ---- elements ----

var (
	reElement   = regexp.MustCompile(`<(\w+)\s([^>]*?)\s*/>`)
	reAttribute = regexp.MustCompile(`([\w-]+)="([^"]*)"`)
)

// symbol outlines an SVG symbol's elements (circle, line, path) as stroked
// polylines in its own coordinates, each with the element's name (so a
// caller knows the stroke it gets); rect and polygon are filled outlines.
func symbol(elemHTML string) [][]pt {
	var out [][]pt
	for _, m := range reElement.FindAllStringSubmatch(elemHTML, -1) {
		attr := map[string]string{}
		for _, a := range reAttribute.FindAllStringSubmatch(m[2], -1) {
			attr[a[1]] = a[2]
		}
		get := func(names ...string) []float64 {
			v := make([]float64, len(names))
			for i, n := range names {
				v[i], _ = strconv.ParseFloat(attr[n], 64)
			}
			return v
		}
		switch m[1] {
		case "circle":
			v := get("cx", "cy", "r")
			out = append(out, ring(v[0], v[1], v[2], v[2], 48))
		case "line":
			v := get("x1", "y1", "x2", "y2")
			out = append(out, []pt{{v[0], v[1]}, {v[2], v[3]}})
		case "path":
			out = append(out, svgPath(attr["d"], func(x, y float64) (float64, float64) { return x, y })...)
		case "rect":
			v := get("x", "y", "width", "height")
			out = append(out, []pt{{v[0], v[1]}, {v[0] + v[2], v[1]}, {v[0] + v[2], v[1] + v[3]}, {v[0], v[1] + v[3]}})
		}
	}
	return out
}

// ring is a closed ellipse outline with n steps.
func ring(cx, cy, rx, ry float64, n int) []pt {
	pts := make([]pt, 0, n+1)
	for i := 0; i <= n; i++ {
		t := 2 * math.Pi * float64(i) / float64(n)
		pts = append(pts, pt{cx + rx*math.Cos(t), cy + ry*math.Sin(t)})
	}
	return pts
}
