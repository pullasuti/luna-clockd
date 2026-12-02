package termcaps

import (
	"bytes"
	"errors"
	"image/color"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"
	"time"
)

// fake is a terminal's input: its steps are handed out in order, at most
// step bytes per Read (1: every answer cut into single bytes), each after
// its delay; then Read blocks until closed (a terminal that says nothing).
type fake struct {
	steps  []fstep
	step   int
	closed chan struct{}
}

type fstep struct {
	after time.Duration
	data  []byte
}

func newFake(step int, steps ...fstep) *fake {
	return &fake{steps: steps, step: step, closed: make(chan struct{})}
}

// poll hands out what is ready without blocking: n == 0 means nothing.
func (f *fake) poll(p []byte) int {
	for len(f.steps) > 0 {
		s := &f.steps[0]
		if s.after > 0 {
			time.Sleep(s.after)
			s.after = 0
		}
		if len(s.data) == 0 {
			f.steps = f.steps[1:]
			continue
		}
		n := len(s.data)
		if f.step > 0 && f.step < n {
			n = f.step
		}
		copy(p, s.data[:n])
		s.data = s.data[n:]
		return n
	}
	return 0
}

// Read: the steps, then blocked until closed, like a tty nobody types on.
func (f *fake) Read(p []byte) (int, error) {
	if n := f.poll(p); n > 0 {
		return n, nil
	}
	<-f.closed
	return 0, io.EOF
}

func (f *fake) close() { close(f.closed) }

// dlFake is a reader with a working SetReadDeadline: with no data it
// answers os.ErrDeadlineExceeded at the deadline. nodl makes its
// SetReadDeadline fail like os.Stdin's.
type dlFake struct {
	fake     *fake
	deadline time.Time
	nodl     bool
}

func (d *dlFake) Read(p []byte) (int, error) {
	for {
		if n := d.fake.poll(p); n > 0 {
			return n, nil
		}
		if d.deadline.IsZero() {
			<-d.fake.closed
			return 0, io.EOF
		}
		if time.Now().After(d.deadline) {
			return 0, os.ErrDeadlineExceeded
		}
		time.Sleep(time.Millisecond)
	}
}

func (d *dlFake) SetReadDeadline(t time.Time) error {
	if d.nodl {
		return os.ErrNoDeadline
	}
	d.deadline = t
	return nil
}

// Recorder of what Probe wrote.
type recorder struct {
	writes int
	buf    bytes.Buffer
}

func (r *recorder) Write(p []byte) (int, error) {
	r.writes++
	return r.buf.Write(p)
}

type errWriter struct{}

func (errWriter) Write([]byte) (int, error) { return 0, errors.New("gone") }

func envOf(m map[string]string) func(string) string {
	return func(k string) string { return m[k] }
}

// The answers of a kitty-like terminal, in query order.
const (
	kittyOSC11  = "\x1b]11;rgb:1e1e/2e2e/4646\x07"
	kittyAPC    = "\x1b_Gi=31;OK\x1b\\"
	kittyDECRQM = "\x1b[?2026;2$y"
	kittyCell   = "\x1b[6;20;10t"
	kittyWin    = "\x1b[4;600;800t"
	kittyDA1    = "\x1b[?62;1;2;4;6;9;15;22c"
)

func kittyAnswers() []byte {
	return []byte(kittyOSC11 + kittyAPC + kittyDECRQM + kittyCell + kittyWin + kittyDA1)
}

func TestKittyTerminal(t *testing.T) {
	f := newFake(0, fstep{data: kittyAnswers()})
	defer f.close()
	var w recorder
	c := Probe(f, &w, envOf(map[string]string{"TERM": "xterm-kitty", "TERM_PROGRAM": "kitty"}), time.Second)
	if !c.TrueColor || c.trueSrc != "TERM_PROGRAM=kitty" {
		t.Errorf("truecolour: %v %q", c.TrueColor, c.trueSrc)
	}
	want := color.RGBA{0x1e, 0x2e, 0x46, 0xff}
	if c.Background == nil || *c.Background != want || !c.Dark {
		t.Errorf("background: %+v dark=%v", c.Background, c.Dark)
	}
	if !c.Kitty || c.kittySrc != "query" || c.kittyRaw != "OK" {
		t.Errorf("kitty: %v %q %q", c.Kitty, c.kittySrc, c.kittyRaw)
	}
	if !c.Sixel || c.da1 != "62;1;2;4;6;9;15;22" {
		t.Errorf("sixel: %v %q", c.Sixel, c.da1)
	}
	if !c.SyncOutput || c.decrqm != 2 {
		t.Errorf("sync: %v %d", c.SyncOutput, c.decrqm)
	}
	if c.CellW != 10 || c.CellH != 20 || c.cellSrc != "CSI 16t" {
		t.Errorf("cell: %dx%d %q", c.CellW, c.CellH, c.cellSrc)
	}
	if c.Term != "xterm-kitty (kitty)" {
		t.Errorf("term: %q", c.Term)
	}
	if len(c.Leftover) != 0 {
		t.Errorf("leftover: %q", c.Leftover)
	}
	// every query went out in one write, DA1 last
	if w.writes != 1 || !strings.HasSuffix(w.buf.String(), "\x1b[c") {
		t.Errorf("writes: %d %q", w.writes, w.buf.String())
	}
	for _, q := range []string{"\x1b]11;?\x07", "\x1b_Gi=31,s=1,v=1,a=q,t=d,f=24;AAAA\x1b\\", "\x1b[?2026$p", "\x1b[16t", "\x1b[14t"} {
		if !strings.Contains(w.buf.String(), q) {
			t.Errorf("query missing: %q", q)
		}
	}
	// the report
	for _, line := range []string{
		"terminal: xterm-kitty (kitty)\n",
		"truecolour: yes (TERM_PROGRAM=kitty)\n",
		"background: #1e2e46, dark (OSC 11)\n",
		"kitty graphics: yes (query: Gi=31;OK)\n",
		"sixel: yes (DA1: ?62;1;2;4;6;9;15;22c)\n",
		"sync output: yes (DECRQM 2026: reset)\n",
		"cell size: 10x20 px (CSI 16t)\n",
	} {
		if !strings.Contains(c.String(), line) {
			t.Errorf("report lacks %q:\n%s", line, c.String())
		}
	}
	if n := strings.Count(c.String(), "\n"); n != 8 {
		t.Errorf("report has %d lines, want 8:\n%s", n, c.String())
	}
}

// xterm-like: Sixel and a light background (ST-terminated OSC 11), no
// Kitty answer, mode 2026 not recognised.
func TestXtermTerminal(t *testing.T) {
	answers := "\x1b[?2026;0$y" + "\x1b]11;rgb:ffff/fdfd/f6f6\x1b\\" + "\x1b[6;13;7t" + "\x1b[?64;1;2;4;6;8;9;15c"
	f := newFake(0, fstep{data: []byte(answers)})
	defer f.close()
	var w recorder
	c := Probe(f, &w, envOf(map[string]string{"TERM": "xterm-256color"}), time.Second)
	if c.TrueColor {
		t.Error("truecolour from nothing")
	}
	want := color.RGBA{0xff, 0xfd, 0xf6, 0xff}
	if c.Background == nil || *c.Background != want || c.Dark {
		t.Errorf("background: %+v dark=%v", c.Background, c.Dark)
	}
	if c.Kitty || c.kittySrc != "" {
		t.Errorf("kitty: %v %q (no answer: unknown)", c.Kitty, c.kittySrc)
	}
	if !c.Sixel || c.SyncOutput || c.decrqm != 0 {
		t.Errorf("sixel %v sync %v/%d", c.Sixel, c.SyncOutput, c.decrqm)
	}
	if c.CellW != 7 || c.CellH != 13 {
		t.Errorf("cell: %dx%d", c.CellW, c.CellH)
	}
	for _, line := range []string{"background: #fffdf6, light (OSC 11)\n", "kitty graphics: unknown (no answer)\n", "sync output: no (DECRQM 2026: not recognised)\n", "truecolour: no ("} {
		if !strings.Contains(c.String(), line) {
			t.Errorf("report lacks %q:\n%s", line, c.String())
		}
	}
}

// DA1 parameter 4 means Sixel; 14 or 24 do not.
func TestDA1Params(t *testing.T) {
	for _, tc := range []struct {
		da1   string
		sixel bool
	}{
		{"\x1b[?1;2c", false},
		{"\x1b[?6c", false},
		{"\x1b[?64;1;2;4;6;8;9;15c", true},
		{"\x1b[?62;1;2;14;24c", false},
		{"\x1b[?62;4:1;22c", true}, // a sub-parameter carries the flag too
	} {
		f := newFake(0, fstep{data: []byte(tc.da1)})
		c := Probe(f, &recorder{}, nil, time.Second)
		f.close()
		if !c.sawDA1 || c.Sixel != tc.sixel {
			t.Errorf("%q: saw %v sixel %v", tc.da1, c.sawDA1, c.Sixel)
		}
	}
}

// A terminal that answers nothing: the probe ends at the timeout with the
// environment's caps, over a Source and over a blocking deadline reader.
func TestDumbTerminal(t *testing.T) {
	for _, tc := range []struct {
		name string
		r    func(f *fake) io.Reader
	}{
		{"source", func(f *fake) io.Reader { return f }},
		{"deadline", func(f *fake) io.Reader { return &dlFake{fake: f} }},
		{"no deadline", func(f *fake) io.Reader { return &dlFake{fake: f, nodl: true} }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newFake(0)
			defer f.close()
			const timeout = 40 * time.Millisecond
			t0 := time.Now()
			c := Probe(tc.r(f), &recorder{}, envOf(map[string]string{"TERM": "dumb", "COLORTERM": "truecolor"}), timeout)
			el := time.Since(t0)
			if el < timeout || el > timeout+500*time.Millisecond {
				t.Errorf("returned after %v, want %v..%v", el, timeout, timeout+500*time.Millisecond)
			}
			if !c.TrueColor || c.Background != nil || c.Kitty || c.Sixel || c.SyncOutput || c.CellW != 0 {
				t.Errorf("caps from a silent terminal: %+v", c)
			}
			for _, line := range []string{"background: unknown", "kitty graphics: unknown", "sixel: unknown", "sync output: unknown", "cell size: unknown"} {
				if !strings.Contains(c.String(), line) {
					t.Errorf("report lacks %q", line)
				}
			}
		})
	}
}

// The same answers, cut into single bytes over many reads.
func TestAnswersSplitByteByByte(t *testing.T) {
	f := newFake(1, fstep{data: kittyAnswers()})
	defer f.close()
	env := envOf(map[string]string{"TERM": "xterm-kitty"})
	split := Probe(f, &recorder{}, env, time.Second)
	whole := Probe(newFake(0, fstep{data: kittyAnswers()}), &recorder{}, env, time.Second)
	if !reflect.DeepEqual(split, whole) {
		t.Errorf("split answers differ:\n%+v\n%+v", split, whole)
	}
	if !split.Kitty || split.Background == nil || !split.Sixel {
		t.Errorf("split answers lost: %+v", split)
	}
}

// Keys typed during the probe come back in order, after the answers and
// between them; control strings that are not ours are dropped.
func TestKeystrokesKept(t *testing.T) {
	keys := "a\x1b[D\x1bOA\r\x7f\xc3\xa4" // a, left, up (SS3), Enter, Backspace, ä
	mouse := "\x1b[<0;5;3M"
	modkey := "\x1b[27;5;99~"                                                         // Ctrl-C with modifyOtherKeys: not a reply
	dropped := "\x1b]0;title\x07\x1bP>|xterm(370)\x1b\\\x1b_Gi=7;ENOTSUPPORTED\x1b\\" // OSC 0, XTVERSION, another APC
	answers := kittyOSC11 + keys + kittyAPC + kittyDECRQM + dropped + mouse + modkey + kittyCell + kittyDA1 + "\x1b[xy"
	f := newFake(0, fstep{data: []byte(answers)})
	defer f.close()
	c := Probe(f, &recorder{}, envOf(map[string]string{"TERM": "xterm-kitty"}), time.Second)
	want := keys + mouse + modkey + "\x1b[xy" // what followed DA1 in the same read, a half arrow included
	if string(c.Leftover) != want {
		t.Errorf("leftover %q, want %q", c.Leftover, want)
	}
	if !c.Kitty || c.kittyRaw != "OK" || !c.SyncOutput || c.CellW != 10 || !c.sawDA1 {
		t.Errorf("answers lost among the keys: %+v", c)
	}
}

// Keys that a read cut in half, and a lone ESC at the end: what shares
// the read with the DA1 answer is Leftover; what comes later stays in the
// Source for the TUI (TestStopsAtDA1's "late").
func TestPartialSequenceAtEnd(t *testing.T) {
	for _, tail := range []string{"\x1b[D", "\x1b", "\x1b[<0;1;1", "\x1bO"} {
		f := newFake(0, fstep{data: []byte(kittyDA1 + tail)})
		c := Probe(f, &recorder{}, nil, time.Second)
		f.close()
		if string(c.Leftover) != tail {
			t.Errorf("tail %q: leftover %q", tail, c.Leftover)
		}
	}
	// byte by byte: the arrow before DA1 is whole again in the leftover
	f := newFake(1, fstep{data: []byte("\x1b[D" + kittyDA1)})
	c := Probe(f, &recorder{}, nil, time.Second)
	f.close()
	if string(c.Leftover) != "\x1b[D" {
		t.Errorf("leftover %q", c.Leftover)
	}
}

// OSC 11: BEL or ST, 1 to 4 hex digits per channel, upper or lower case.
func TestBackgroundFormats(t *testing.T) {
	for _, tc := range []struct {
		body string
		rgb  color.RGBA
	}{
		{"11;rgb:ffff/ffff/ffff", color.RGBA{0xff, 0xff, 0xff, 0xff}},
		{"11;rgb:f/f/f", color.RGBA{0xff, 0xff, 0xff, 0xff}},
		{"11;rgb:80/80/80", color.RGBA{0x80, 0x80, 0x80, 0xff}},
		{"11;rgb:800/800/800", color.RGBA{0x80, 0x80, 0x80, 0xff}},
		{"11;rgb:8000/8000/8000", color.RGBA{0x80, 0x80, 0x80, 0xff}},
		{"11;rgb:1/2/3", color.RGBA{0x11, 0x22, 0x33, 0xff}},
		{"11;rgb:0/0/0", color.RGBA{0, 0, 0, 0xff}},
		{"11;rgb:FF/Ab/c0", color.RGBA{0xff, 0xab, 0xc0, 0xff}},
	} {
		got, ok := parseBackground(tc.body)
		if !ok || got != tc.rgb {
			t.Errorf("%s: %+v %v, want %+v", tc.body, got, ok, tc.rgb)
		}
	}
	for _, body := range []string{"4;rgb:1/2/3", "11;rgb:1/2", "11;rgb:1/2/3/4", "11;rgb:/2/3", "11;rgb:12345/2/3", "11;rgb:gg/2/3", "11;#ffffff", "11;", "11"} {
		if got, ok := parseBackground(body); ok {
			t.Errorf("%s: accepted as %+v", body, got)
		}
	}
	// through the probe: BEL and ST, and Dark derived
	for _, tc := range []struct {
		reply string
		dark  bool
	}{
		{"\x1b]11;rgb:1e1e/2e2e/4646\x07", true},
		{"\x1b]11;rgb:1e1e/2e2e/4646\x1b\\", true},
		{"\x1b]11;rgb:ffff/fdfd/f6f6\x07", false},
		{"\x1b]11;rgb:0/0/0\x1b\\", true},
	} {
		f := newFake(0, fstep{data: []byte(tc.reply + "\x1b[?1;2c")})
		c := Probe(f, &recorder{}, nil, time.Second)
		f.close()
		if c.Background == nil || c.Dark != tc.dark || c.Dark != IsDark(*c.Background) {
			t.Errorf("%q: background %+v dark %v", tc.reply, c.Background, c.Dark)
		}
	}
}

func TestIsDark(t *testing.T) {
	for _, tc := range []struct {
		rgb  color.RGBA
		dark bool
	}{
		{color.RGBA{0, 0, 0, 0}, true},
		{color.RGBA{255, 255, 255, 0}, false},
		{color.RGBA{0x80, 0x80, 0x80, 0}, false}, // 128: just over one half
		{color.RGBA{0x1e, 0x1e, 0x2e, 0}, true},  // catppuccin mocha
		{color.RGBA{0xfd, 0xf6, 0xe3, 0}, false}, // solarized light
		{color.RGBA{0x00, 0x2b, 0x36, 0}, true},  // solarized dark
		{color.RGBA{0x00, 0xff, 0x00, 0}, false}, // pure green is bright to the eye
		{color.RGBA{0, 0, 0xff, 0}, true},        // pure blue is not
	} {
		if IsDark(tc.rgb) != tc.dark {
			t.Errorf("%+v: dark %v", tc.rgb, !tc.dark)
		}
	}
}

// Truecolour from the environment only.
func TestEnvTrueColor(t *testing.T) {
	for _, tc := range []struct {
		env  map[string]string
		want bool
		src  string
	}{
		{map[string]string{"COLORTERM": "truecolor", "TERM": "xterm-256color"}, true, "COLORTERM=truecolor"},
		{map[string]string{"COLORTERM": "24bit"}, true, "COLORTERM=24bit"},
		{map[string]string{"COLORTERM": "yes"}, false, ""},
		{map[string]string{"TERM": "xterm-256color", "TERM_PROGRAM": "WezTerm"}, true, "TERM_PROGRAM=WezTerm"},
		{map[string]string{"TERM_PROGRAM": "iTerm.app"}, true, "TERM_PROGRAM=iTerm.app"},
		{map[string]string{"TERM_PROGRAM": "ghostty"}, true, "TERM_PROGRAM=ghostty"},
		{map[string]string{"TERM": "xterm-ghostty"}, true, "TERM=xterm-ghostty"},
		{map[string]string{"TERM": "xterm-kitty"}, true, "TERM=xterm-kitty"},
		{map[string]string{"TERM": "xterm-256color", "TERM_PROGRAM": "Apple_Terminal"}, false, ""},
		{map[string]string{"TERM": "screen-256color"}, false, ""},
		{nil, false, ""},
	} {
		c := envCaps(envOf(tc.env))
		if c.TrueColor != tc.want || c.trueSrc != tc.src {
			t.Errorf("%v: truecolour %v %q, want %v %q", tc.env, c.TrueColor, c.trueSrc, tc.want, tc.src)
		}
		// and the same through a probe that gets no answer
		c = Probe(nil, nil, envOf(tc.env), 0)
		if c.TrueColor != tc.want {
			t.Errorf("%v: probe truecolour %v", tc.env, c.TrueColor)
		}
	}
}

// Term names TERM and TERM_PROGRAM.
func TestDescribeTerm(t *testing.T) {
	for _, tc := range []struct{ t, prog, want string }{
		{"xterm-kitty", "", "xterm-kitty"},
		{"xterm-kitty", "kitty", "xterm-kitty (kitty)"},
		{"xterm-256color", "WezTerm", "xterm-256color (WezTerm)"},
		{"xterm-256color", "xterm-256color", "xterm-256color"},
		{"", "iTerm.app", "iTerm.app"},
		{"", "", ""},
	} {
		if got := describeTerm(tc.t, tc.prog); got != tc.want {
			t.Errorf("%q %q: %q", tc.t, tc.prog, got)
		}
	}
	c := Probe(nil, nil, nil, 0)
	if !strings.HasPrefix(c.String(), "terminal: unknown (no TERM)\n") {
		t.Errorf("report of nothing:\n%s", c.String())
	}
}

// Kitty: TERM=xterm-kitty is a hint when there is no answer; the answer
// wins over the hint; an ENOTSUPPORTED answer is a no.
func TestKittyHintAndAnswer(t *testing.T) {
	env := envOf(map[string]string{"TERM": "xterm-kitty"})
	f := newFake(0, fstep{data: []byte("\x1b[?1;2c")})
	c := Probe(f, &recorder{}, env, time.Second)
	f.close()
	if !c.Kitty || c.kittySrc != "TERM=xterm-kitty" || !strings.Contains(c.String(), "kitty graphics: yes (TERM=xterm-kitty, no answer)") {
		t.Errorf("hint: %+v\n%s", c, c.String())
	}
	f = newFake(0, fstep{data: []byte("\x1b_Gi=31;ENOTSUPPORTED: no display\x1b\\\x1b[?1;2c")})
	c = Probe(f, &recorder{}, env, time.Second)
	f.close()
	if c.Kitty || c.kittySrc != "query" || !strings.Contains(c.String(), "kitty graphics: no (query: Gi=31;ENOTSUPPORTED: no display)") {
		t.Errorf("answer: %+v\n%s", c, c.String())
	}
}

// Synchronised output: set, reset and the permanent forms mean yes.
func TestDECRQM(t *testing.T) {
	for _, tc := range []struct {
		reply string
		want  bool
		st    int
	}{
		{"\x1b[?2026;1$y", true, 1},
		{"\x1b[?2026;2$y", true, 2},
		{"\x1b[?2026;3$y", true, 3},
		{"\x1b[?2026;4$y", true, 4},
		{"\x1b[?2026;0$y", false, 0},
		{"\x1b[?2026$y", false, -1}, // no status: not an answer
		{"\x1b[?1;1$y", false, -1},  // another mode
		{"\x1b[2026;1$y", false, -1},
	} {
		f := newFake(0, fstep{data: []byte(tc.reply + "\x1b[?1;2c")})
		c := Probe(f, &recorder{}, nil, time.Second)
		f.close()
		if c.SyncOutput != tc.want || c.decrqm != tc.st {
			t.Errorf("%q: sync %v status %d, want %v %d", tc.reply, c.SyncOutput, c.decrqm, tc.want, tc.st)
		}
	}
}

// The cell size: CSI 16t wins; without it the window (CSI 14t) over the
// size in cells from LINES and COLUMNS.
func TestCellSize(t *testing.T) {
	env := envOf(map[string]string{"COLUMNS": "80", "LINES": "30"})
	f := newFake(0, fstep{data: []byte("\x1b[4;300;400t\x1b[6;20;10t\x1b[?1;2c")})
	c := Probe(f, &recorder{}, env, time.Second)
	f.close()
	if c.CellW != 10 || c.CellH != 20 || c.cellSrc != "CSI 16t" {
		t.Errorf("16t: %dx%d %q", c.CellW, c.CellH, c.cellSrc)
	}
	f = newFake(0, fstep{data: []byte("\x1b[4;600;800t\x1b[?1;2c")})
	c = Probe(f, &recorder{}, env, time.Second)
	f.close()
	if c.CellW != 10 || c.CellH != 20 || c.cellSrc != "CSI 14t" || !strings.Contains(c.String(), "cell size: 10x20 px (CSI 14t)") {
		t.Errorf("14t: %dx%d %q", c.CellW, c.CellH, c.cellSrc)
	}
	// a window without the size in cells (or one too small to divide): unknown
	f = newFake(0, fstep{data: []byte("\x1b[4;600;800t\x1b[?1;2c")})
	c = Probe(f, &recorder{}, envOf(nil), time.Second)
	f.close()
	if c.CellW != 0 || c.CellH != 0 || !strings.Contains(c.String(), "cell size: unknown") {
		t.Errorf("14t without cells: %dx%d", c.CellW, c.CellH)
	}
	f = newFake(0, fstep{data: []byte("\x1b[4;600;800t\x1b[?1;2c")})
	c = Probe(f, &recorder{}, envOf(map[string]string{"COLUMNS": "1000", "LINES": "1000"}), time.Second)
	f.close()
	if c.CellW != 0 || c.CellH != 0 {
		t.Errorf("14t too small: %dx%d", c.CellW, c.CellH)
	}
	// junk is not a reply
	for _, reply := range []string{"\x1b[6;0;0t", "\x1b[6;x;y t", "\x1b[6;99999;1t", "\x1b[6t"} {
		f = newFake(0, fstep{data: []byte(reply + "\x1b[?1;2c")})
		c = Probe(f, &recorder{}, nil, time.Second)
		f.close()
		if c.CellW != 0 || string(c.Leftover) != reply {
			t.Errorf("%q: cell %dx%d leftover %q", reply, c.CellW, c.CellH, c.Leftover)
		}
	}
}

// DA1 is the sentinel: the probe returns as soon as it arrives, and a
// Source keeps delivering what comes after it.
func TestStopsAtDA1(t *testing.T) {
	f := newFake(0, fstep{data: kittyAnswers()}, fstep{after: 2 * time.Second, data: []byte("late")})
	defer f.close()
	src := NewSource(f)
	t0 := time.Now()
	c := Probe(src, &recorder{}, nil, 5*time.Second)
	if el := time.Since(t0); el > time.Second {
		t.Errorf("waited %v for the timeout after DA1", el)
	}
	if !c.Kitty || !c.Sixel || c.CellW != 10 {
		t.Errorf("answers before DA1 lost: %+v", c)
	}
	select {
	case ch := <-src.Chunks():
		if string(ch.Data) != "late" {
			t.Errorf("after the probe: %q", ch.Data)
		}
	case <-time.After(5 * time.Second):
		t.Error("the source stopped reading after the probe")
	}
	// through the deadline reader too
	d := &dlFake{fake: newFake(0, fstep{data: kittyAnswers()}, fstep{after: 2 * time.Second, data: []byte("late")})}
	defer d.fake.close()
	t0 = time.Now()
	Probe(d, &recorder{}, nil, 5*time.Second)
	if el := time.Since(t0); el > time.Second {
		t.Errorf("deadline reader waited %v", el)
	}
	if !d.deadline.IsZero() {
		t.Error("the read deadline was not cleared after the probe")
	}
}

// A reader that fails (EOF) ends the probe at once.
func TestReaderEnd(t *testing.T) {
	f := newFake(0, fstep{data: []byte(kittyOSC11)})
	src := NewSource(f)
	f.close()
	t0 := time.Now()
	c := Probe(src, &recorder{}, nil, 5*time.Second)
	if el := time.Since(t0); el > time.Second {
		t.Errorf("waited %v after EOF", el)
	}
	if c.Background == nil || c.sawDA1 {
		t.Errorf("answers before EOF lost: %+v", c)
	}
}

// A writer that fails: nothing to wait for.
func TestWriteError(t *testing.T) {
	f := newFake(0)
	defer f.close()
	t0 := time.Now()
	c := Probe(f, errWriter{}, envOf(map[string]string{"TERM": "xterm-kitty"}), 5*time.Second)
	if el := time.Since(t0); el > 500*time.Millisecond {
		t.Errorf("waited %v after a failed write", el)
	}
	if !c.TrueColor || c.sawDA1 {
		t.Errorf("caps: %+v", c)
	}
}

// Source as a plain reader, and Close.
func TestSource(t *testing.T) {
	f := newFake(3, fstep{data: []byte("hello")})
	src := NewSource(f)
	go func() {
		time.Sleep(10 * time.Millisecond)
		f.close()
	}()
	got, err := io.ReadAll(src)
	if err != nil || string(got) != "hello" {
		t.Errorf("ReadAll: %q %v", got, err)
	}
	if _, err := src.Read(make([]byte, 8)); err != io.EOF {
		t.Errorf("read after the end: %v", err)
	}
	src.Close()
	src.Close()

	src = NewSource(newFake(0))
	src.Close()
	if _, err := io.ReadAll(src); err != nil {
		t.Errorf("closed source: %v", err)
	}
	// chunks: data, then the error, then closed
	f = newFake(0, fstep{data: []byte("ab")})
	src = NewSource(f)
	f.close()
	var got2 []byte
	var last error
	for ch := range src.Chunks() {
		got2 = append(got2, ch.Data...)
		last = ch.Err
	}
	if string(got2) != "ab" || last != io.EOF {
		t.Errorf("chunks: %q %v", got2, last)
	}
}

// CSI 18t: the text area in cells (adb shells without a window size).
func TestTextAreaSize(t *testing.T) {
	c := Probe(strings.NewReader("\x1b[8;30;100t\x1b[?62;22c"), io.Discard, func(string) string { return "" }, time.Second)
	if c.Cols != 100 || c.Rows != 30 || len(c.Leftover) != 0 {
		t.Fatalf("cols %d rows %d leftover %q", c.Cols, c.Rows, c.Leftover)
	}
}

func TestAnswered(t *testing.T) {
	env := func(string) string { return "" }
	if !Probe(strings.NewReader("\x1b[?62;22c"), io.Discard, env, time.Second).Answered() {
		t.Fatal("a DA1 answer is a terminal")
	}
	if Probe(strings.NewReader(""), io.Discard, env, 50*time.Millisecond).Answered() {
		t.Fatal("silence is not")
	}
}
