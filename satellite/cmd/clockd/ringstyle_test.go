package main

import (
	"bytes"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/hw"
)

// The Echo Dot 2's speaking styles ("steps", the default, "dots",
// "voicebox" and "column"), each segment fully on or off, on the frame the clock's four LEDs get (speakLevels). levelFrame
// is that frame for a voice level (0-1), as speechEnv gives it while the
// answer plays; the synthetic voice below goes through speechEnv itself, so
// the whole chain (loudness, the clock's automatic gain, the ring's own
// easing) is run.

// levelFrame is the speaking frame while the answer plays at the voice level
// x (0-1): the middle LEDs from the floor to the top of the range the ring
// reads (ringSpeakFloor, ringSpeakTop), the outer pair as speechEnv shapes
// them (weaker, only on the stronger parts).
func levelFrame(x float64) [4]float64 {
	mid := ringSpeakFloor + (ringSpeakTop-ringSpeakFloor)*x
	out := max(0, (x-0.45)/0.55)
	return [4]float64{0.06 + 0.5*out, mid, mid, 0.06 + 0.5*out}
}

// styleDaemon is the Dot with a ring in a style (Animate on) whose speaking
// frame is levels, frame by frame.
func styleDaemon(t *testing.T, style string, levels func(time.Duration) [4]float64) *daemon {
	t.Helper()
	d, _ := ringDaemon(t, &bytes.Buffer{})
	d.cfg.Update(func(c *config.Config) { c.LEDs.Animate, c.LEDs.SpeakStyle = true, style })
	d.ledRing.levels = levels
	return d
}

// held draws n frames of a held voice level and gives the last target.
func held(d *daemon, x float64, n int) [36]float64 {
	now := at(0)
	var f [36]float64
	for i := 0; i < n; i++ {
		f = d.ringTarget(ledSpeaking, now)
		now = now.Add(ringFast)
	}
	return f
}

// synthVoice is the synthetic voice, RMS (0-1) of the frame that starts at
// ms: silence, syllables at a moderate level (160 ms on, 160 ms off), a
// pause, loud syllables, silence again. 5.6 s.
func synthVoice(ms int) float32 {
	switch {
	case ms < 800:
		return 0
	case ms < 2400:
		if (ms/160)%2 == 0 {
			return 0.05
		}
		return 0.002
	case ms < 2800:
		return 0
	case ms < 4400:
		if (ms/160)%2 == 0 {
			return 0.5
		}
		return 0.005
	}
	return 0
}

// voiceRig is the Dot with a ring in a style, the synthetic voice through
// the shared speechEnv: the frame the clock's four LEDs would get.
type voiceRig struct {
	d *daemon
	e speechEnv
}

func newVoiceRig(t *testing.T, style string) *voiceRig {
	t.Helper()
	r := &voiceRig{}
	r.d = styleDaemon(t, style, func(now time.Duration) [4]float64 {
		ms := int(now/time.Millisecond) - int(at(0).UnixNano()/1e6)
		return r.e.frame(true, synthVoice(ms), [4]float64{})
	})
	return r
}

// previewRow is one frame as the ring shows it: the red channel of the
// twelve segments (the colour is one), and the voice level the ring read.
type previewRow struct {
	voice float64
	seg   [hw.RingSegments]uint8
}

// run draws n frames of the synthetic voice, as the loop does (the target,
// then the eased step), and gives what the ring shows, frame by frame.
func (r *voiceRig) run(n int) []previewRow {
	var out []previewRow
	now := at(0)
	for i := 0; i < n; i++ {
		r.d.ledRing.step(r.d.ringTarget(ledSpeaking, now), now, r.d.ringEaseFor(ledSpeaking))
		r.d.ledRing.mu.Lock()
		c, voice := ringColours(r.d.ledRing.cur), r.d.ledRing.voice
		r.d.ledRing.mu.Unlock()
		row := previewRow{voice: (voice[1] + voice[2]) / 2}
		for s := range row.seg {
			row.seg[s] = c[s].R
		}
		out = append(out, row)
		now = now.Add(ringFast)
	}
	return out
}

// The styles' levels are the frame's four, each from the floor in silence
// (0: dark) to the top on the strongest syllables (1), the outer pair at
// its most under that; through the shared speechEnv a soft and a loud voice
// alike come near the top (the clock's automatic gain), and silence is the
// floor.
func TestRingLevels(t *testing.T) {
	for _, c := range []struct {
		mid, want float64
	}{{0, 0}, {0.06, 0}, {0.3, (0.3 - 0.06) / 0.59}, {0.355, 0.5}, {0.65, 1}, {1, 1}} {
		l := levelFrame(0)
		l[1], l[2] = c.mid, c.mid
		if got := ringLevels(l); math.Abs(got[1]-c.want) > 1e-9 || got[2] != got[1] {
			t.Errorf("middle %v: level %v, want %v", c.mid, got, c.want)
		}
	}
	// the outer pair tops out at 0.56 in the frame: 0.85 of the range, the middle at 1
	if l := ringLevels(levelFrame(1)); math.Abs(l[0]-0.5/(ringSpeakTop-ringSpeakFloor)) > 1e-9 || math.Abs(l[1]-1) > 1e-9 || l[0] != l[3] {
		t.Errorf("the top of the frame: %v", l)
	}
	for _, amp := range []float32{0.05, 0.5} {
		var e speechEnv
		hi := 0.0
		for i := 0; i < 200; i++ { // 8 s: syllables at 160 ms over a quiet bed, then silence
			rms := amp * 0.04
			if i < 150 && (i/4)%2 == 0 {
				rms = amp
			}
			if i >= 150 {
				rms = 0
			}
			x := ringLevels(e.frame(true, rms, [4]float64{}))[1]
			if i > 25 && i < 150 {
				hi = max(hi, x)
			} else if i >= 160 && x > 1e-3 {
				t.Errorf("amplitude %v: frame %d in silence: level %v, want the floor", amp, i, x)
			}
		}
		if hi < 0.8 {
			t.Errorf("amplitude %v: the syllables reach %v of the voice range, want 0.8", amp, hi)
		}
	}
}

// The styles' levels rise at once (a syllable shows in the frame it starts
// in, as on the clock's LEDs) and fall in ringSpeakFall: under 1 % about a
// second after the sound, dark within 1.5 s. A long gap between frames
// counts for two. Leaving the speaking state lets them go.
func TestRingVoiceEase(t *testing.T) {
	r := &ringDisplay{log: slog.New(slog.NewTextHandler(io.Discard, nil)), state: -1}
	fall := float64(ringFast) / float64(ringSpeakFall)
	on, off := levelFrame(1), levelFrame(0)
	now := at(0)
	if v := r.voiceLevel(on, now); v != ringLevels(on) {
		t.Fatalf("the first frame: %v, want the frame's levels at once", v)
	}
	silent := func(frames int) { // frames of silence, a call each, as the loop draws them
		for i := 0; i < frames; i++ {
			now = now.Add(ringFast)
			r.voiceLevel(off, now)
		}
	}
	silent(1)
	if math.Abs(r.voice[1]-math.Exp(-fall)) > 1e-9 || math.Abs(r.voice[0]-ringLevels(on)[0]*math.Exp(-fall)) > 1e-9 {
		t.Fatalf("40 ms of silence: %v, want the fall to %v and %v", r.voice, math.Exp(-fall), ringLevels(on)[0]*math.Exp(-fall))
	}
	silent(9) // 400 ms
	if math.Abs(r.voice[1]-math.Exp(-10*fall)) > 1e-9 {
		t.Fatalf("400 ms of silence: %v, want %v", r.voice, math.Exp(-10*fall))
	}
	silent(21) // 1.24 s in all
	if r.voice[1] > 0.01 {
		t.Fatalf("1.24 s of silence: %v, want under 1 %%", r.voice)
	}
	silent(14) // 1.8 s at the most
	if r.voice != ([4]float64{}) {
		t.Errorf("the levels never come to dark: %v", r.voice)
	}
	// a gap counts for two frames
	now = now.Add(ringFast)
	r.voiceLevel(on, now)
	now = now.Add(time.Second)
	if v := r.voiceLevel(off, now); math.Abs(v[1]-math.Exp(-2*fall)) > 1e-9 {
		t.Errorf("a second between frames: %v, want two frames of the fall (%v)", v, math.Exp(-2*fall))
	}
	// a rise at once, from anywhere: to the top from 0.67
	now = now.Add(ringFast)
	if v := r.voiceLevel(on, now); v != ringLevels(on) {
		t.Errorf("a rise: %v, want the frame's levels at once", v)
	}
	// leaving the speaking state: the levels go, the next turn starts from dark
	r.drawState(ledSpeaking)
	now = now.Add(ringFast)
	r.voiceLevel(on, now)
	r.drawState(ledIdle)
	if r.voice != ([4]float64{}) || !r.voiceAt.IsZero() {
		t.Errorf("after the speaking state: %v at %v, want dark, not yet moved", r.voice, r.voiceAt)
	}
	now = now.Add(time.Second)
	if v := r.voiceLevel(off, now); v != ([4]float64{}) {
		t.Errorf("the next turn: %v, want dark", v)
	}
	// a ring that is not there (the clock) gives the frame's levels as they are
	var none *ringDisplay
	if v := none.voiceLevel(on, at(0)); v != ringLevels(on) {
		t.Errorf("without a ring: %v", v)
	}
}

// allSpeakStyles are the speaking styles, the default first.
var allSpeakStyles = []string{config.SpeakStyleSteps, config.SpeakStyleDots, config.SpeakStyleVoicebox, config.SpeakStyleColumn}

// lit is the segments of a frame that are on, as a string of 12 (# on, . off).
func lit(f [hw.RingSegments]float64) string {
	var b strings.Builder
	for _, v := range f {
		if v == 1 {
			b.WriteByte('#')
		} else {
			b.WriteByte('.')
		}
	}
	return b.String()
}

// The shapes, step by step, for a voice level (the middle LEDs; voicebox's
// bottom column the outer pair): every segment 0 or 1; silence dark; the
// lit count never falls as the voice grows; the top step only near the top
// of the range (the margin). Segment 0 is the top (12 o'clock).
func TestRingStyleShapes(t *testing.T) {
	mid := func(x float64) [4]float64 { return [4]float64{0, x, x, 0} }
	both := func(x float64) [4]float64 { return [4]float64{x * ringOuterTop, x, x, x * ringOuterTop} }
	for _, c := range []struct {
		style string
		v     [4]float64
		want  string
	}{
		{config.SpeakStyleSteps, mid(0), "............"},
		{config.SpeakStyleSteps, mid(0.2), "............"},
		{config.SpeakStyleSteps, mid(0.3), "#.....#....."},
		{config.SpeakStyleSteps, mid(0.6), "##...###...#"},
		{config.SpeakStyleSteps, mid(0.9), "###.#####.##"},
		{config.SpeakStyleDots, mid(0.3), "#..#..#..#.."},
		{config.SpeakStyleDots, mid(0.6), "#.#.#.#.#.#."},
		{config.SpeakStyleDots, mid(0.9), "############"},
		{config.SpeakStyleVoicebox, mid(0.3), "#..........."},
		{config.SpeakStyleVoicebox, mid(0.9), "###.......##"},
		{config.SpeakStyleVoicebox, both(0.6), "##...###...#"},
		{config.SpeakStyleVoicebox, both(1), "###.#####.##"},
		{config.SpeakStyleColumn, mid(0.1), "............"},
		{config.SpeakStyleColumn, mid(0.15), "#..........."},
		{config.SpeakStyleColumn, mid(0.3), "##.........#"},
		{config.SpeakStyleColumn, mid(0.75), "#####...####"},
		{config.SpeakStyleColumn, mid(0.85), "######.#####"},
		{config.SpeakStyleColumn, mid(0.95), "############"},
		{"disco", mid(0.6), "##...###...#"}, // unknown: steps
	} {
		if got := lit(ringSpeakStyle(c.style, c.v)); got != c.want {
			t.Errorf("%s at %v: %s, want %s", c.style, c.v, got, c.want)
		}
	}
	for _, style := range allSpeakStyles {
		prev := -1
		for i := 0; i <= 100; i++ {
			f := ringSpeakStyle(style, both(float64(i)/100))
			n := 0
			for _, v := range f {
				if v != 0 && v != 1 {
					t.Fatalf("%s at %d %%: a segment at %v, want on or off", style, i, v)
				}
				n += int(v)
			}
			if n < prev {
				t.Errorf("%s at %d %%: %d lit, fewer than the %d before", style, i, n, prev)
			}
			prev = n
		}
		if prev < 10 {
			t.Errorf("%s at the top: %d lit", style, prev)
		}
	}
}

// The scanner: two neighbouring segments of the top arc (9 to 3 o'clock),
// one place every 150 ms, there and back in 1.5 s, the rest dark.
func TestRingScanner(t *testing.T) {
	var got []string
	for k := 0; k < 11; k++ {
		got = append(got, lit(ringScanner(time.Duration(k)*ringScanStep+time.Millisecond)))
	}
	want := []string{
		".........##.", "..........##", "#..........#", "##..........", ".##.........", "..##........",
		".##.........", "##..........", "#..........#", "..........##", ".........##.",
	}
	for k := range want {
		if got[k] != want[k] {
			t.Errorf("step %d: %s, want %s", k, got[k], want[k])
		}
	}
	// the wall clock as the ring gives it (UnixNano: the step count is past
	// a 32-bit int, the Dot's), and a time before the epoch: always two lit
	for _, tt := range []time.Duration{time.Duration(time.Date(2026, 12, 7, 13, 41, 0, 0, time.UTC).UnixNano()), -7 * ringScanStep, 1 << 62} {
		if n := strings.Count(lit(ringScanner(tt)), "#"); n != 2 {
			t.Errorf("at %d: %d lit", tt, n)
		}
	}
	// the thinking state in the setting's style; the comet by default
	d, _ := ringDaemon(t, &bytes.Buffer{})
	d.cfg.Update(func(c *config.Config) { c.LEDs.Animate = true })
	if f := d.ringTarget(ledThinking, at(0)); seg(f, 6)[0] == 0 {
		t.Error("the comet's faint outline is gone: the default is not the comet")
	}
	d.cfg.Update(func(c *config.Config) { c.LEDs.ThinkStyle = config.ThinkStyleScanner })
	if f := d.ringTarget(ledThinking, at(0)); seg(f, 6)[0] != 0 || seg(f, 0) == ([3]float64{}) && seg(f, 9) == ([3]float64{}) && seg(f, 10) == ([3]float64{}) && seg(f, 11) == ([3]float64{}) {
		t.Errorf("the scanner: %v", f)
	}
	if got := d.ringStatus()["thinking"]; got != config.ThinkStyleScanner {
		t.Errorf("status: thinking %v", got)
	}
}

// Every style through the whole chain (the synthetic voice, speechEnv, the
// styles' easing, the ring's approach), as the loop draws them: silence is
// dark; the targets are only dark or the peak; the loud syllables light at
// least the style's main shape and the light falls back between them;
// after the sound it only falls, to dark within 1.6 s.
func TestRingStyleVoice(t *testing.T) {
	top := 51 * ringSpeakPeak * config.DefaultSpeakPeak / 100
	for _, style := range allSpeakStyles {
		rig := newVoiceRig(t, style)
		rows := rig.run(150) // 6 s, frames of 40 ms
		count := func(i int) int {
			n := 0
			for _, v := range rows[i].seg {
				if float64(v) > top/2 {
					n++
				}
			}
			return n
		}
		for i := 10; i < 20; i++ {
			if count(i) != 0 {
				t.Fatalf("%s: silence (frame %d) lit %v", style, i, rows[i].seg)
			}
		}
		hi, lo := 0, 12
		for i := 78; i < 110; i++ {
			hi, lo = max(hi, count(i)), min(lo, count(i))
		}
		if hi < 5 || lo >= hi {
			t.Errorf("%s: the loud syllables light %d..%d segments, want at least 5 and falling back between them", style, lo, hi)
		}
		for s := range rows[0].seg {
			for i := 116; i < len(rows); i++ {
				if rows[i].seg[s] > rows[i-1].seg[s] {
					t.Errorf("%s: after the sound segment %d rises again at frame %d", style, s, i)
					break
				}
			}
			if rows[149].seg[s] != 0 {
				t.Errorf("%s: 1.6 s after the sound segment %d shows %v, want dark", style, s, rows[149].seg[s])
			}
		}
		// the targets: dark or the peak, nothing between
		now := at(0)
		for i := 0; i < 150; i++ {
			f := rig.d.ringTarget(ledSpeaking, now)
			for _, v := range f {
				if v != 0 && math.Abs(v-top) > 1e-9 {
					t.Fatalf("%s: frame %d targets %v, want 0 or %v", style, i, v, top)
				}
			}
			now = now.Add(ringFast)
		}
	}
}

// The settings: "steps" is the default; an old file's missing or unknown
// style loads as it and the styles before 1.9 as their nearest; the web API
// takes "" as the default, maps the old names and refuses what is not a
// style; the peak (60 % by default, 10-100) and the thinking style the
// same; the status tells the styles; every style honours the peak,
// Brightness, the night schedule and Animate (off: the colour, steady).
func TestRingStyleSetting(t *testing.T) {
	if l := config.DefaultLEDs(); l.SpeakStyle != config.SpeakStyleSteps || l.SpeakPeak != 60 || l.ThinkStyle != config.ThinkStyleComet || config.Defaults().LEDs.SpeakStyle != config.SpeakStyleSteps {
		t.Errorf("the defaults: %+v", l)
	}
	for _, c := range []struct {
		file, style, think string
		peak               int
	}{
		{`{"leds":{"brightness":40}}`, config.SpeakStyleSteps, config.ThinkStyleComet, 60},
		{`{"leds":{"speak_style":"column","speak_peak":35,"think_style":"scanner"}}`, config.SpeakStyleColumn, config.ThinkStyleScanner, 35},
		{`{"leds":{"speak_style":"pulse"}}`, config.SpeakStyleDots, config.ThinkStyleComet, 60},
		{`{"leds":{"speak_style":"mirror"}}`, config.SpeakStyleSteps, config.ThinkStyleComet, 60},
		{`{"leds":{"speak_style":"arcs","speak_peak":5}}`, config.SpeakStyleVoicebox, config.ThinkStyleComet, 60},
		{`{"leds":{"speak_style":"disco","speak_peak":101,"think_style":"lava"}}`, config.SpeakStyleSteps, config.ThinkStyleComet, 60},
	} {
		p := filepath.Join(t.TempDir(), "config.json")
		os.WriteFile(p, []byte(c.file), 0o600)
		s, err := config.Load(p)
		if err != nil {
			t.Fatal(err)
		}
		if l := s.Get().LEDs; l.SpeakStyle != c.style || l.ThinkStyle != c.think || l.SpeakPeak != c.peak {
			t.Errorf("%s: %q %q %d, want %q %q %d", c.file, l.SpeakStyle, l.ThinkStyle, l.SpeakPeak, c.style, c.think, c.peak)
		}
		data, _ := os.ReadFile(p)
		if want := `"speak_style": "` + c.style + `"`; !strings.Contains(string(data), want) {
			t.Errorf("the file does not tell the style: want %s in %s", want, data)
		}
	}
	// the web API
	r := newProfileRig(t)
	for _, c := range []struct{ in, want string }{{"", config.SpeakStyleSteps}, {config.SpeakStyleDots, config.SpeakStyleDots}, {"arcs", config.SpeakStyleVoicebox}, {config.SpeakStyleColumn, config.SpeakStyleColumn}} {
		cf := r.d.cfg.Get()
		cf.LEDs.SpeakStyle, cf.LEDs.SpeakPeak, cf.LEDs.ThinkStyle = c.in, 0, ""
		if err := r.b.ApplyConfig(cf); err != nil {
			t.Fatalf("style %q: %v", c.in, err)
		}
		if l := r.d.cfg.Get().LEDs; l.SpeakStyle != c.want || l.SpeakPeak != 60 || l.ThinkStyle != config.ThinkStyleComet {
			t.Errorf("style %q saved as %q (peak %d, thinking %q)", c.in, l.SpeakStyle, l.SpeakPeak, l.ThinkStyle)
		}
	}
	for _, bad := range []func(c *config.Config){
		func(c *config.Config) { c.LEDs.SpeakStyle = "disco" },
		func(c *config.Config) { c.LEDs.SpeakPeak = 5 },
		func(c *config.Config) { c.LEDs.SpeakPeak = 101 },
		func(c *config.Config) { c.LEDs.ThinkStyle = "lava" },
	} {
		c := r.d.cfg.Get()
		bad(&c)
		if err := r.b.ApplyConfig(c); err == nil {
			t.Errorf("%+v: saved, want refused", c.LEDs)
		}
	}
	if got := r.d.cfg.Get().LEDs.SpeakStyle; got != config.SpeakStyleColumn {
		t.Errorf("a refused save changed the style to %q", got)
	}
	// the status tells the ring's style
	var buf bytes.Buffer
	d, _ := ringDaemon(t, &buf)
	for _, style := range allSpeakStyles {
		d.cfg.Update(func(c *config.Config) { c.LEDs.SpeakStyle = style })
		if got := d.ringStatus()["speaking"]; got != style {
			t.Errorf("status: the ring speaks in %v, want %q", got, style)
		}
	}
	// at the top of the voice, on the colour, Brightness 50 by day: the
	// style's lit segments at the peak; the peak and the night schedule scale it
	d.ledRing.levels = func(time.Duration) [4]float64 { return levelFrame(1) }
	for _, style := range allSpeakStyles {
		for _, peak := range []int{60, 100, 20} {
			d.cfg.Update(func(c *config.Config) {
				c.LEDs.SpeakStyle, c.LEDs.SpeakPeak, c.LEDs.Brightness, c.LEDs.Animate = style, peak, 50, false
			})
			if got := seg(d.ringTarget(ledSpeaking, at(0)), 4); got != ([3]float64{25.5, 25.5, 25.5}) {
				t.Errorf("%s without Animate: %v, want the colour at Brightness 50", style, got)
			}
			d.cfg.Update(func(c *config.Config) { c.LEDs.Animate = true })
			want := ringSpeakStyle(style, ringLevels(levelFrame(1)))
			on := 51 * ringSpeakPeak * float64(peak) / 100 * 0.5
			f := held(d, 1, 40)
			for s, w := range want {
				if got := seg(f, s); !near(got, [3]float64{on * w, on * w, on * w}) {
					t.Fatalf("%s at peak %d, Brightness 50: segment %d %v, want %v", style, peak, s, got, on*w)
				}
			}
			d.night.mu.Lock()
			d.night.active = true
			d.night.mu.Unlock()
			f = held(d, 1, 40)
			for s, w := range want {
				if got := seg(f, s)[0]; math.Abs(got-on*w*ringNight) > 1e-6 {
					t.Fatalf("%s at night: segment %d %v, want %v", style, s, got, on*w*ringNight)
				}
			}
			d.night.mu.Lock()
			d.night.active = false
			d.night.mu.Unlock()
		}
	}
	// a bright responding colour never wraps past full
	d.cfg.Update(func(c *config.Config) { c.LEDs = config.DefaultLEDs() })
	d.cfg.Update(func(c *config.Config) { c.LEDs.Responding, c.LEDs.SpeakPeak = "#ffffff", 100 })
	if got := seg(held(d, 1, 40), 0); !near(got, [3]float64{255, 255, 255}) {
		t.Errorf("white at the top: %v, want full", got)
	}
}

// The offline preview: the frames the ring shows for the synthetic voice,
// one row per frame of 40 ms (the voice level, then the twelve segments 0-11
// as written), for every style:
//
//	go test -run TestRingStylePreview -v ./cmd/clockd
func TestRingStylePreview(t *testing.T) {
	t.Log("synthetic voice: silence 0.8 s | moderate syllables 1.6 s (160 ms on / 160 ms off) | pause 0.4 s | loud syllables 1.6 s | silence 1.6 s")
	for _, style := range allSpeakStyles {
		rows := newVoiceRig(t, style).run(150)
		var b strings.Builder
		fmt.Fprintf(&b, "%s (leds.speak_style=%q): frame | voice %% | segments 0-11 as written (0-255; the default colour #333333, peak 60 %%, Brightness 100, day):\n", style, style)
		for i, row := range rows {
			fmt.Fprintf(&b, "%4d ms | %3d |", i*40, int(math.Round(row.voice*100)))
			for _, v := range row.seg {
				fmt.Fprintf(&b, " %3d", v)
			}
			b.WriteByte('\n')
		}
		t.Log(b.String())
	}
}
