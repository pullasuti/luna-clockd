package main

import (
	"bytes"
	"fmt"
	"hash/fnv"
	"log/slog"
	"math"
	"strings"
	"testing"
	"time"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/output"
)

// The web UI repeats noise(); these values come from its JavaScript version
// (Math.imul), so both sides animate alike.
func TestHash01Pinned(t *testing.T) {
	for i, want := range map[int64]float64{0: 0, 1: 0.363580, 12345: 0.224437, 8812345678: 0.286194} {
		if got := hash01(i); got < want-0.0001 || got > want+0.0001 {
			t.Errorf("hash01(%d) = %.4f, want %.4f", i, got, want)
		}
	}
}

func TestSpeak(t *testing.T) {
	var lo, hi = 1.0, 0.0
	paused := 0
	for ms := 0; ms < 60000; ms += 40 {
		l := speak(time.Duration(ms) * time.Millisecond)
		for i, v := range l {
			if v < 0 || v > 1 {
				t.Fatalf("level %d out of range: %v", i, v)
			}
		}
		if l[1] != l[2] || l[0] != l[3] {
			t.Fatalf("not symmetric: %v", l)
		}
		lo, hi = min(lo, l[1]), max(hi, l[1])
		if l[1] < 0.2 {
			paused++
		}
	}
	if lo > 0.2 || hi < 0.9 {
		t.Errorf("middle LEDs range %.2f..%.2f: too flat", lo, hi)
	}
	if f := float64(paused) / 1500; f < 0.15 || f > 0.6 {
		t.Errorf("quiet %.0f%% of the time", f*100)
	}
}

// A syllable pattern at two very different loudnesses gives the same LED
// movement (automatic gain), and silence between syllables dims the LEDs.
func TestSpeechEnvelope(t *testing.T) {
	run := func(amp float32) (lo, hi float64) {
		var e speechEnv
		lo, hi = 1, 0
		for i := 0; i < 200; i++ { // 8 s of 40 ms frames
			rms := amp * 0.02 // gap
			if (i/4)%2 == 0 {
				rms = amp // 160 ms syllable
			}
			l := e.frame(true, rms, [4]float64{})
			if i > 25 {
				lo, hi = min(lo, l[1]), max(hi, l[1])
			}
		}
		return lo, hi
	}
	for _, amp := range []float32{0.5, 0.02} {
		lo, hi := run(amp)
		if hi < 0.55 || lo > 0.3 {
			t.Errorf("amplitude %v: middle LEDs %.2f..%.2f, want a clear pulse", amp, lo, hi)
		}
	}
	var e speechEnv
	fb := [4]float64{0.1, 0.2, 0.3, 0.4}
	if l := e.frame(false, 0.5, fb); l != fb {
		t.Errorf("not playing: %v, want the fallback", l)
	}
}

// The outer LEDs stay well below the middle ones and only light on strong parts.
func TestSpeechEnvelopeSpreads(t *testing.T) {
	var e speechEnv
	both := 0
	for i := 0; i < 200; i++ {
		rms := float32(0.3 * (0.5 + 0.5*math.Sin(float64(i)*0.9)))
		l := e.frame(true, rms, [4]float64{})
		if l[0] > 0.45 && l[1] > 0.6 {
			both++
		}
		if l[0] > 0.56+1e-9 {
			t.Fatalf("outer LED at %.2f", l[0])
		}
	}
	if both > 40 {
		t.Errorf("all four near full in %d of 200 frames", both)
	}
}

// The clock's speaking output, pinned against the ring's speaking styles
// (LEDs.SpeakStyle): whatever the setting is, the four status LEDs and the
// night light get the same frame from speakLevels. The frames are what
// updateLEDs writes for ledSpeaking (the responding colour scaled by the four
// levels; the night light follows the middle two), here the imitation at
// fixed times and the envelope of a playing answer; updateLEDs itself runs
// on the clock in the speaking state under every style.
func TestClockSpeakFramePinned(t *testing.T) {
	frames := func(style string) string {
		d := statusDaemon(t, board.Luna)
		d.out = output.New(d.log)
		d.cfg.Update(func(c *config.Config) { c.LEDs.Animate, c.LEDs.SpeakNightLight, c.LEDs.SpeakStyle = true, true, style })
		var s string
		for ms := 0; ms <= 1200; ms += 40 {
			l := d.speakLevels(time.Duration(at(ms).UnixNano())) // nothing plays: the imitation
			c := ledColours(d.cfg.Get().LEDs.Responding)
			for i := range c {
				c[i] = c[i].Scale(l[i])
			}
			s += fmt.Sprintf("%d %v %v %.3f\n", ms, c, [4]float64{math.Round(l[0]*1000) / 1000, math.Round(l[1]*1000) / 1000, math.Round(l[2]*1000) / 1000, math.Round(l[3]*1000) / 1000}, (l[1]+l[2])/2)
		}
		var e speechEnv
		for i := 0; i < 100; i++ { // 4 s of a playing answer
			for _, v := range e.frame(true, float32(0.3*(0.5+0.5*math.Sin(float64(i)*0.9))), [4]float64{}) {
				s += fmt.Sprintf("%.4f ", v) // rounded: the last bits of the math may differ between builds
			}
			s += "\n"
		}
		return s
	}
	ref := frames("")
	for _, style := range []string{config.SpeakStyleSteps, config.SpeakStyleDots, config.SpeakStyleVoicebox, config.SpeakStyleColumn} {
		if got := frames(style); got != ref {
			t.Errorf("style %q: the clock's speaking frames differ from the default's", style)
		}
	}
	h := fnv.New32a()
	h.Write([]byte(ref))
	if got := h.Sum32(); got != 0x7f27adaa {
		t.Errorf("the clock's speaking frames changed: fnv %08x, want 7f27adaa", got)
	}
	// what the pin holds, in numbers: the imitation at 0 and 1 s (the four
	// LEDs #333333 scaled), and a silent answer at the LEDs' floor
	d := statusDaemon(t, board.Luna)
	d.out = output.New(d.log)
	for ms, want := range map[int]string{
		0:    "[{25 25 25} {3 3 3} {3 3 3} {25 25 25}]",
		1000: "[{24 24 24} {30 30 30} {30 30 30} {24 24 24}]",
	} {
		l := d.speakLevels(time.Duration(at(ms).UnixNano()))
		c := ledColours(d.cfg.Get().LEDs.Responding)
		for i := range c {
			c[i] = c[i].Scale(l[i])
		}
		if got := fmt.Sprint(c); got != want {
			t.Errorf("the imitation at %d ms: %s, want %s", ms, got, want)
		}
	}
	v := d.out.Play(output.NewSamples(make([]float32, 4800), 1), 1, "voice")
	var l [4]float64
	for i := 0; i < 20; i++ {
		l = d.speakLevels(time.Duration(at(0).UnixNano()))
	}
	if got := fmt.Sprint(ledColours(d.cfg.Get().LEDs.Responding)[1].Scale(l[1])); got != "{3 3 3}" {
		t.Errorf("a silent answer: the middle LED %s, want #333333 at the floor 0.06 ({3 3 3})", got)
	}
	d.out.Stop(v)
	// updateLEDs on the clock, in the speaking state, under every style: the
	// write is attempted (it fails here: no sysfs) and nothing else happens
	for _, style := range []string{config.SpeakStyleSteps, config.SpeakStyleDots, config.SpeakStyleVoicebox, config.SpeakStyleColumn} {
		var buf bytes.Buffer
		d := statusDaemon(t, board.Luna)
		d.out = output.New(d.log)
		d.log = slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
		d.cfg.Update(func(c *config.Config) { c.LEDs.Animate, c.LEDs.SpeakNightLight, c.LEDs.SpeakStyle = true, true, style })
		d.mu.Lock()
		d.st, d.speaking = stResponding, true
		d.mu.Unlock()
		if s := d.ledState(); s != ledSpeaking {
			t.Fatalf("style %q: the clock's state is %s, want speaking", style, ledStateName(s))
		}
		for i := 0; i < 10; i++ {
			d.updateLEDs()
		}
		if lines := logLines(&buf); len(lines) == 0 || !strings.Contains(lines[0], `msg="status LEDs"`) {
			t.Errorf("style %q: updateLEDs logged %q, want the write attempt", style, lines)
		}
		d.mu.Lock()
		d.st, d.speaking = stIdle, false
		d.mu.Unlock()
	}
}
