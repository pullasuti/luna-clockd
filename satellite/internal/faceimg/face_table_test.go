package faceimg

import (
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
)

// TestFaceTable compares the ported geometry with the web page's FACE table,
// its Lucide symbols and the CSS and buildFace values the port took from it,
// so a change to the page fails here until it is ported. Skipped when the
// page is not where it is in the repository.
func TestFaceTable(t *testing.T) {
	raw, err := os.ReadFile("../web/ui/index.html")
	if err != nil {
		t.Skip("index.html not found:", err)
	}
	html := string(raw)
	i0, i1 := strings.Index(html, "const FACE = (() => {"), strings.Index(html, "let faceTimer")
	if i0 < 0 || i1 < 0 {
		t.Fatal("FACE table not found in index.html")
	}
	face := html[i0:i1]

	// the digit boxes
	reDigit := regexp.MustCompile(`digit\('(a|b)', (\d+), ([\d.]+), ([\d.]+), ([\d.]+), ([\d.]+), ([\d.]+)\)`)
	digits := reDigit.FindAllStringSubmatch(face, -1)
	if len(digits) != len(digitRects) {
		t.Fatalf("%d digit boxes in the page, %d here", len(digits), len(digitRects))
	}
	for k, m := range digits {
		d := digitRects[k]
		if m[1] != string(d.chip) || m[2] != strconv.Itoa(d.grid) {
			t.Errorf("digit %d: page %s grid %s, here %c grid %d", k, m[1], m[2], d.chip, d.grid)
		}
		for j, v := range []float64{d.x0, d.y0, d.w, d.h, d.t} {
			if p, _ := strconv.ParseFloat(m[3+j], 64); p != v {
				t.Errorf("digit %d, arg %d: page %v, here %v", k, j, m[3+j], v)
			}
		}
	}

	// the icon groups, entry by entry as written
	reIcon := regexp.MustCompile(`(?m)^\s*icon\((\d+), (0x[0-9a-f]+), (.*?)\);`)
	icons := reIcon.FindAllStringSubmatch(face, -1)
	if len(icons) != len(faceIcons) {
		t.Fatalf("%d icon entries in the page, %d here", len(icons), len(faceIcons))
	}
	for k, m := range icons {
		ic := faceIcons[k]
		mask, _ := strconv.ParseInt(m[2], 0, 32)
		if m[1] != strconv.Itoa(ic.grid) || int(mask) != ic.mask || strings.Trim(strings.TrimSpace(m[3]), "`") != ic.src {
			t.Errorf("icon %d (%s): page grid %s mask %s %q, here grid %d mask %#x %q", k, ic.name, m[1], m[2], m[3], ic.grid, ic.mask, ic.src)
		}
	}

	// the weekday labels
	reDays := regexp.MustCompile(`icon\(5, 1 << i, .<text x="\$\{x\}" y="([\d.]+)" text-anchor="middle" class="(\w+)">\$\{d\}</text>.\)`)
	reDaysList := regexp.MustCompile(`\[\[(.*?)\]\]\.forEach\(\(\[x, d\], i\) =>\s*icon\(5, 1 << i,`)
	m := reDays.FindStringSubmatch(face)
	lm := reDaysList.FindStringSubmatch(face)
	if m == nil || lm == nil {
		t.Fatal("weekday line not found")
	}
	pairs := regexp.MustCompile(`\b([\d.]+), '(\w+)'`).FindAllStringSubmatch(lm[1], -1)
	if len(pairs) != len(weekdays) {
		t.Fatalf("%d weekday labels in the page, %d here", len(pairs), len(weekdays))
	}
	for k, p := range pairs {
		if x, _ := strconv.ParseFloat(p[1], 64); x != weekdays[k].x || p[2] != weekdays[k].name {
			t.Errorf("weekday %d: page %s %q, here %v %q", k, p[1], p[2], weekdays[k].x, weekdays[k].name)
		}
	}
	if y, _ := strconv.ParseFloat(m[1], 64); y != weekdayY || labelSizes[m[2]] != 33 {
		t.Errorf("weekday text: page y %s class %s, here y %v size %v", m[1], m[2], weekdayY, labelSizes[m[2]])
	}

	// the Lucide symbols, as the page's sprite writes them
	for name, svg := range lucide {
		re := regexp.MustCompile(`<symbol id="i-` + regexp.QuoteMeta(name) + `" viewBox="0 0 24 24">(.*?)</symbol>`)
		m := re.FindStringSubmatch(html)
		if m == nil {
			t.Errorf("symbol i-%s not in the page's sprite", name)
			continue
		}
		if norm(m[1]) != norm(svg) {
			t.Errorf("symbol i-%s differs from the page:\n page %s\n here  %s", name, norm(m[1]), norm(svg))
		}
	}

	// the CSS and buildFace values the port relies on
	for _, s := range []string{
		`.face-svg .sg { fill:#f3f6fa; stroke:#f3f6fa; opacity:.03;`,
		`.face-svg text { stroke:none; font:600 33px`,
		`.face-svg text.ft { font-size:31px; }`,
		`.face-svg .ico, .face-svg .ln { fill:none !important; stroke-width:2.4;`,
		`.face-svg .ln.fog { stroke-width:4.5; }`,
		`el.querySelector('.f-segs').style.opacity = (0.45 + 0.55 * Math.max(0, (f.brightness || 16) - 1) / 15)`,
		`viewBox="-60 -70 1120 690"`,
		`<ellipse class="f-night" cx="500" cy="560" rx="560" ry="70"`,
		`<stop offset="0" stop-color="#ffd9a0" stop-opacity=".9"/>`,
		`width="1000" height="534" rx="155"`,
		`stroke="#33363c" stroke-width="3"/>`,
		`<path d="M150 14h700" stroke="#ffffff" stroke-opacity=".10" stroke-width="5"`,
		`<circle cx="${440 + i * 40}" cy="62" r="7"/>`,
		`<feGaussianBlur stdDeviation="2.5"`,
		"lit ? `rgb(${r},${g},${b})` : '#1d1f23'",
		"c.style.filter = lit ? `drop-shadow(0 0 8px rgb(${r},${g},${b}))` : '';",
		`classList.toggle('on', (v & mask) === mask)`,
	} {
		if !strings.Contains(html, s) {
			t.Errorf("index.html no longer has %q", s)
		}
	}
}

func norm(s string) string { return strings.Join(strings.Fields(s), " ") }

func TestSVGPath(t *testing.T) {
	id := func(x, y float64) (float64, float64) { return x, y }
	last := func(d string) pt {
		subs := svgPath(d, id)
		return subs[len(subs)-1][len(subs[len(subs)-1])-1]
	}
	if p := last("M5 3 2 6"); p != (pt{2, 6}) {
		t.Errorf("implicit lineto: %v", p)
	}
	if p := last("m22 6-3-3"); p != (pt{19, 3}) {
		t.Errorf("relative, signs without separators: %v", p)
	}
	if p := last("M8 15h.01"); p != (pt{8.01, 15}) {
		t.Errorf("fraction without leading zero: %v", p)
	}
	if p := last("M1 2V3v-1"); p != (pt{1, 2}) {
		t.Errorf("vertical: %v", p)
	}
	// a semicircle: sweep 1 turns clockwise on screen, over the top (y down)
	subs := svgPath("M0 0A5 5 0 0 1 10 0", id)
	mid := subs[0][len(subs[0])/2]
	if mathAbs(mid.x-5) > 0.01 || mathAbs(mid.y+5) > 0.01 {
		t.Errorf("arc midpoint: %v, want (5, -5)", mid)
	}
	// sweep 0 turns the other way, under the bottom
	subs = svgPath("M0 0A5 5 0 0 0 10 0", id)
	if mid = subs[0][len(subs[0])/2]; mathAbs(mid.y-5) > 0.01 {
		t.Errorf("arc midpoint: %v, want (5, 5)", mid)
	}
	// the P bowl: from the top down to the right of the stem
	subs = svgPath("M.38 -.72A.17 .15 0 0 1 .38 -.42", id)
	if mid = subs[0][len(subs[0])/2]; mathAbs(mid.x-0.55) > 0.01 {
		t.Errorf("P bowl midpoint: %v, want x .55", mid)
	}
	// relative arc as the icons write it (flag and number glued)
	subs = svgPath("m22 6-3-3", id)
	if len(subs[0]) != 2 {
		t.Errorf("relative move: %v", subs)
	}
	// closing: the ring ends where it started
	subs = svgPath("M0 0L10 0L10 10Z", id)
	if n := len(subs[0]); subs[0][0] != subs[0][n-1] || n != 4 {
		t.Errorf("closed subpath: %v", subs[0])
	}
	// a cubic ends at its last control point
	if p := last("M0 0C1 1 2 2 3 3"); p != (pt{3, 3}) {
		t.Errorf("cubic: %v", p)
	}
}

func mathAbs(v float64) float64 {
	if v < 0 {
		return -v
	}
	return v
}
