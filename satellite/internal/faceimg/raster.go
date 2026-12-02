package faceimg

import (
	"image"
	"image/color"
	"math"
	"sync"
)

// Rasterisation: shapes are covered with ss scanlines per pixel row, each
// with exact horizontal coverage, so a pixel's coverage is a fraction in
// [0, 1] with ss steps at horizontal edges and none lost at vertical ones.
// Everything is float32 in a fixed order, so a render is deterministic.

const ss = 8

type span struct{ xa, xb float64 }

// mask is the coverage of a drawing over a pixel box (x0, y0, w, h).
type mask struct {
	x0, y0, w, h int
	cov          []float32 // w*h, 0..1
}

// scan collects one scanline's spans at y; its buffers are reused.
type scan struct {
	y  float64
	sp []span
	xs []float64
}

func (s *scan) poly(poly []pt) {
	xs := s.xs[:0]
	for i, a := range poly {
		b := poly[(i+1)%len(poly)]
		if a.y == b.y {
			continue
		}
		if a.y > b.y {
			a, b = b, a
		}
		if s.y >= a.y && s.y < b.y {
			xs = append(xs, a.x+(s.y-a.y)*(b.x-a.x)/(b.y-a.y))
		}
	}
	s.xs = xs
	for i := 1; i < len(xs); i++ { // few intersections: an insertion sort
		for j := i; j > 0 && xs[j] < xs[j-1]; j-- {
			xs[j], xs[j-1] = xs[j-1], xs[j]
		}
	}
	for i := 0; i+1 < len(xs); i += 2 {
		s.sp = append(s.sp, span{xs[i], xs[i+1]})
	}
}

// capsule is a line segment with round caps: the rectangle between its offset
// lines plus a disc at each end, so joined strokes meet seamlessly.
func (s *scan) capsule(p, q pt, hw float64) {
	for _, c := range [2]pt{p, q} {
		if dy := s.y - c.y; dy*dy <= hw*hw {
			dx := math.Sqrt(hw*hw - dy*dy)
			s.sp = append(s.sp, span{c.x - dx, c.x + dx})
		}
	}
	dx, dy := q.x-p.x, q.y-p.y
	if l := math.Hypot(dx, dy); l > 1e-9 {
		nx, ny := -dy/l*hw, dx/l*hw
		s.poly([]pt{{p.x + nx, p.y + ny}, {q.x + nx, q.y + ny}, {q.x - nx, q.y - ny}, {p.x - nx, p.y - ny}})
	}
}

// rrect is a rounded rectangle in pixel coordinates.
type rrect struct {
	x0, y0, x1, y1, r float64
}

func (rc rrect) span(y float64) (span, bool) {
	if y < rc.y0 || y >= rc.y1 {
		return span{}, false
	}
	switch d := 0.0; {
	case y < rc.y0+rc.r:
		d = math.Sqrt(rc.r*rc.r - (y-rc.y0-rc.r)*(y-rc.y0-rc.r))
		return span{rc.x0 + rc.r - d, rc.x1 - rc.r + d}, true
	case y >= rc.y1-rc.r:
		d = math.Sqrt(rc.r*rc.r - (y-rc.y1+rc.r)*(y-rc.y1+rc.r))
		return span{rc.x0 + rc.r - d, rc.x1 - rc.r + d}, true
	}
	return span{rc.x0, rc.x1}, true
}

// rasterize returns what draw(s) covers over the pixel box: for every row
// ss scanlines, each merged into runs whose full columns take 1/ss and whose
// end columns their exact part.
func rasterize(x0, y0, w, h int, draw func(s *scan)) *mask {
	if w <= 0 || h <= 0 {
		return nil
	}
	m := &mask{x0: x0, y0: y0, w: w, h: h, cov: make([]float32, w*h)}
	s := &scan{sp: make([]span, 0, 16), xs: make([]float64, 0, 16)}
	for row := 0; row < h; row++ {
		acc := m.cov[row*w : row*w+w]
		for k := 0; k < ss; k++ {
			s.y = float64(y0+row) + (float64(k)+0.5)/ss
			s.sp = s.sp[:0]
			draw(s)
			sp := s.sp
			for i := 1; i < len(sp); i++ { // by x, then overlapping runs become one
				for j := i; j > 0 && sp[j].xa < sp[j-1].xa; j-- {
					sp[j], sp[j-1] = sp[j-1], sp[j]
				}
			}
			for i := 0; i < len(sp); {
				xa, xb, j := sp[i].xa, sp[i].xb, i+1
				for j < len(sp) && sp[j].xa <= xb {
					xb = math.Max(xb, sp[j].xb)
					j++
				}
				if l, r := int(math.Floor(xa)), int(math.Floor(xb)); r >= x0 && l < x0+w {
					if l++; l < r { // the full columns in between
						for c := max(l, x0); c < min(r, x0+w); c++ {
							acc[c-x0]++
						}
					}
					if l--; l >= x0 && l < x0+w && xa > float64(l) { // the partial ends
						acc[l-x0] += float32(float64(l+1) - xa)
					}
					if r >= x0 && r < x0+w && xb > float64(r) {
						acc[r-x0] += float32(xb - float64(r))
					}
				}
				i = j
			}
		}
	}
	for i := range m.cov {
		m.cov[i] /= ss
	}
	return m
}

// maxInto keeps the greater of the coverage and dst's at every pixel.
func (m *mask) maxInto(dst []float32, w int) {
	if m == nil {
		return
	}
	for i, c := range m.cov {
		if c > 0 {
			j := (m.y0+i/m.w)*w + m.x0 + i%m.w
			if c > dst[j] {
				dst[j] = c
			}
		}
	}
}

// ---- shapes in pixel space ----

type pstroke struct {
	pts []pt
	w   float64 // full width, pixels
}

type pshape struct {
	polys   [][]pt
	strokes []pstroke
}

// pixels scales a shape from panel units to the picture (sx, sy pixels per unit).
func (s *shape) pixels(sx, sy float64) *pshape {
	p := &pshape{}
	for _, poly := range s.polys {
		q := make([]pt, len(poly))
		for i, v := range poly {
			q[i] = pt{(v.x - viewX) * sx, (v.y - viewY) * sy}
		}
		p.polys = append(p.polys, q)
	}
	for _, st := range s.strokes {
		q := make([]pt, len(st.pts))
		for i, v := range st.pts {
			q[i] = pt{(v.x - viewX) * sx, (v.y - viewY) * sy}
		}
		p.strokes = append(p.strokes, pstroke{q, st.w * sx})
	}
	return p
}

// shapeMask covers a pixel-space shape over its box in a w x h picture (nil
// when it falls outside).
func shapeMask(p *pshape, w, h int) *mask {
	x0, y0, x1, y1 := math.Inf(1), math.Inf(1), math.Inf(-1), math.Inf(-1)
	grow := func(x, y, m float64) {
		x0, y0 = math.Min(x0, x-m), math.Min(y0, y-m)
		x1, y1 = math.Max(x1, x+m), math.Max(y1, y+m)
	}
	for _, poly := range p.polys {
		for _, v := range poly {
			grow(v.x, v.y, 0)
		}
	}
	for _, st := range p.strokes {
		for _, v := range st.pts {
			grow(v.x, v.y, st.w/2)
		}
	}
	if math.IsInf(x1, -1) {
		return nil
	}
	bx0, by0 := int(math.Floor(x0))-1, int(math.Floor(y0))-1
	bx1, by1 := int(math.Ceil(x1))+1, int(math.Ceil(y1))+1
	bx0, by0 = max(bx0, 0), max(by0, 0)
	bx1, by1 = min(bx1, w), min(by1, h)
	if bx1 <= bx0 || by1 <= by0 {
		return nil
	}
	return rasterize(bx0, by0, bx1-bx0, by1-by0, func(s *scan) {
		for _, poly := range p.polys {
			s.poly(poly)
		}
		for _, st := range p.strokes {
			for i := 0; i+1 < len(st.pts); i++ {
				s.capsule(st.pts[i], st.pts[i+1], st.w/2)
			}
		}
	})
}

// ---- compositing ----

// layer is a premultiplied RGBA picture in floats 0..1.
type layer struct {
	w, h int
	px   []float32
}

func newLayer(w, h int) *layer {
	return &layer{w, h, make([]float32, w*h*4)}
}

func unit(c color.RGBA) (r, g, b, a float32) {
	return float32(c.R) / 255, float32(c.G) / 255, float32(c.B) / 255, float32(c.A) / 255
}

func (l *layer) clear(c color.RGBA) {
	r, g, b, a := unit(c)
	for i := 0; i < len(l.px); i += 4 {
		l.px[i], l.px[i+1], l.px[i+2], l.px[i+3] = r*a, g*a, b*a, a
	}
}

func (l *layer) blend(i int, r, g, b, a float32) {
	j := i * 4
	d := 1 - a
	l.px[j] = r*a + l.px[j]*d
	l.px[j+1] = g*a + l.px[j+1]*d
	l.px[j+2] = b*a + l.px[j+2]*d
	l.px[j+3] = a + l.px[j+3]*d
}

// over draws a colour at alpha a*coverage over the mask's box (source-over).
func (l *layer) over(m *mask, c color.RGBA, a float32) {
	if m == nil || a <= 0 {
		return
	}
	r, g, b, ca := unit(c)
	for i, cov := range m.cov {
		if cov != 0 {
			l.blend((m.y0+i/m.w)*l.w+m.x0+i%m.w, r, g, b, ca*a*cov)
		}
	}
}

// erase multiplies the mask's box by (1 - coverage): the background shows
// through again where the shape is.
func (l *layer) erase(m *mask) {
	if m == nil {
		return
	}
	for i, cov := range m.cov {
		if cov != 0 {
			j := ((m.y0+i/m.w)*l.w + m.x0 + i%m.w) * 4
			d := 1 - cov
			l.px[j] *= d
			l.px[j+1] *= d
			l.px[j+2] *= d
			l.px[j+3] *= d
		}
	}
}

// image converts the layer to an 8-bit premultiplied RGBA picture.
func (l *layer) image() *image.RGBA {
	img := image.NewRGBA(image.Rect(0, 0, l.w, l.h))
	for i, v := range l.px {
		img.Pix[i] = uint8(min(max(v, 0), 1)*255 + 0.5)
	}
	return img
}

// gaussian blurs a w x h plane with the given standard deviation in pixels
// (separable, edges clamped); nil when the blur would be invisible.
func gaussian(src []float32, w, h int, sigma float32) []float32 {
	rad := int(math.Ceil(float64(sigma) * 2.5))
	if rad < 1 {
		return nil
	}
	k := make([]float32, 2*rad+1)
	sum := 0.0
	for i := range k {
		d := float64(i - rad)
		k[i] = float32(math.Exp(-d * d / (2 * float64(sigma) * float64(sigma))))
		sum += float64(k[i])
	}
	for i := range k {
		k[i] = float32(float64(k[i]) / sum)
	}
	idx := make([]int, w+2*rad) // column x + d, clamped to the picture
	for i := range idx {
		idx[i] = min(max(i-rad, 0), w-1)
	}
	tmp := make([]float32, len(src))
	dst := make([]float32, len(src))
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			s := float32(0)
			for d := 0; d <= 2*rad; d++ {
				s += k[d] * src[y*w+idx[x+d]]
			}
			tmp[y*w+x] = s
		}
	}
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			s := float32(0)
			for d := 0; d <= 2*rad; d++ {
				s += k[d] * tmp[min(max(y+d-rad, 0), h-1)*w+x]
			}
			dst[y*w+x] = s
		}
	}
	return dst
}

// ledHalo is the glow of a lit status LED: its disc blurred by the CSS
// drop-shadow (8 px blur radius = standard deviation 4), tabulated by the
// distance from the LED's centre in panel units (step 0.1).
var ledHalo = sync.OnceValue(func() []float32 {
	const step = 0.1
	t := make([]float32, int((ledR+4*ledSigma)/step)+2)
	for i := range t {
		t[i] = float32(blurredDisc(float64(i)*step, ledR, ledSigma))
	}
	return t
})

func halo(d float64) float32 {
	t := ledHalo()
	x := d / 0.1
	i := int(x)
	if i >= len(t)-1 {
		return 0
	}
	return t[i] + (t[i+1]-t[i])*float32(x-float64(i))
}

// blurredDisc is the Gaussian blur (standard deviation sig) of a disc of
// radius r, evaluated at distance d from its centre: the integral of the
// unit Gaussian over the disc, 24 x 48 midpoint samples.
func blurredDisc(d, r, sig float64) float64 {
	const nr, nt = 24, 48
	s := 0.0
	for i := 0; i < nr; i++ {
		rho := (float64(i) + 0.5) / nr * r
		for j := 0; j < nt; j++ {
			th := (float64(j) + 0.5) / nt * 2 * math.Pi
			dx, dy := rho*math.Cos(th)-d, rho*math.Sin(th)
			s += math.Exp(-(dx*dx+dy*dy)/(2*sig*sig)) * rho
		}
	}
	s *= r / nr * 2 * math.Pi / nt
	return s / (2 * math.Pi * sig * sig)
}
