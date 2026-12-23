package main

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/hw"
	"lenovo-satellite/internal/output"
)

// fakeRing records the frames the renderer writes; like hw.Ring, a frame
// that is already on the ring is not written (not counted) again.
type fakeRing struct {
	mu     sync.Mutex
	frames [][hw.RingSegments]hw.RGB
}

func (f *fakeRing) Set(c [hw.RingSegments]hw.RGB) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	if n := len(f.frames); n > 0 && f.frames[n-1] == c {
		return nil
	}
	f.frames = append(f.frames, c)
	return nil
}

func (f *fakeRing) Frames() uint64 {
	f.mu.Lock()
	defer f.mu.Unlock()
	return uint64(len(f.frames))
}

func (f *fakeRing) last() [hw.RingSegments]hw.RGB {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.frames) == 0 {
		return [hw.RingSegments]hw.RGB{}
	}
	return f.frames[len(f.frames)-1]
}

func (f *fakeRing) all() [][hw.RingSegments]hw.RGB {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([][hw.RingSegments]hw.RGB(nil), f.frames...)
}

// ringDaemon is the Dot with a (fake) ring, logging into buf.
func ringDaemon(t *testing.T, buf *bytes.Buffer) (*daemon, *fakeRing) {
	t.Helper()
	d := statusDaemon(t, board.Biscuit)
	d.log = slog.New(slog.NewTextHandler(buf, &slog.HandlerOptions{Level: slog.LevelDebug}))
	d.out = output.New(d.log)
	f := &fakeRing{}
	d.ledRing = &ringDisplay{dev: f, log: d.log, kick: make(chan struct{}, 1), state: -1}
	return d, f
}

func at(ms int) time.Time { return time.UnixMilli(1_700_000_000_000 + int64(ms)) }

// near: three channels equal to within floating-point noise.
func near(a, b [3]float64) bool {
	for i := range a {
		if math.Abs(a[i]-b[i]) > 1e-9 {
			return false
		}
	}
	return true
}

func mul(c [3]float64, f float64) [3]float64 { return [3]float64{c[0] * f, c[1] * f, c[2] * f} }

func seg(frame [36]float64, i int) [3]float64 {
	return [3]float64{frame[i*3], frame[i*3+1], frame[i*3+2]}
}

func TestRingShapes(t *testing.T) {
	// the comet: the head goes clockwise (segment 0 at 0, 6 after a second,
	// round again at 2 s), the levels stay between the outline and 1
	for ms, head := range map[int]int{0: 0, 1000: 6, 1500: 9, 2000: 0} {
		l := ringComet(time.Duration(ms) * time.Millisecond)
		best := 0
		for i, v := range l {
			if v < 0.06 || v > 1 {
				t.Fatalf("%d ms: segment %d level %v out of range", ms, i, v)
			}
			if l[best] < v {
				best = i
			}
		}
		if best != head || l[head] < 0.99 {
			t.Errorf("%d ms: head at %d (level %v), want %d", ms, best, l[best], head)
		}
	}
	// the tail is behind the head (11, 10, 9 after a head at 0), falling off
	if tail := ringComet(0); !(tail[11] > tail[10] && tail[10] > tail[9] && tail[9] > tail[8]) {
		t.Errorf("tail %v", tail)
	}
	// the error: two pulses in the flash's second, soft, nothing outside it
	for ms, want := range map[int]float64{0: 0, 175: 1, 262: 0.71, 400: 0, 725: 1, 999: 0.03, 1200: 0, -20: 0} {
		if got := ringErrorPulse(time.Duration(ms) * time.Millisecond); got < want-0.05 || got > want+0.05 {
			t.Errorf("error pulse at %d ms: %v, want %v", ms, got, want)
		}
	}
	// the lost swell: one a second long every 5 s
	for ms, want := range map[int]float64{0: 0, 600: 1, 1200: 0, 3000: 0, 5000: 0, 5600: 1} {
		if got := ringLostPulse(time.Duration(ms) * time.Millisecond); got < want-0.05 || got > want+0.05 {
			t.Errorf("lost pulse at %d ms: %v, want %v", ms, got, want)
		}
	}
	// the breathe is the clock's pulse
	if l := ringOneLevel(pulse(0)); l[3] != 0.03 || l[11] != 0.03 || ringOneLevel(pulse(time.Second))[0] != 1 {
		t.Errorf("breathe: %v %v", l, ringOneLevel(pulse(time.Second))[0])
	}
}

// What each state puts on the ring with the default settings: the colour
// from the LEDs settings, the state's share of the ring.
func TestRingTarget(t *testing.T) {
	d, _ := ringDaemon(t, &bytes.Buffer{})
	white := [3]float64{255, 255, 255}
	d.cfg.Update(func(c *config.Config) { c.LEDs.Animate = false }) // still shapes first
	for _, c := range []struct {
		state string
		ms    int
		want  [3]float64 // one segment's channels (all are alike here)
	}{
		{"idle", 0, [3]float64{}},
		{"listening", 0, mul(white, ringTurn)},
		{"thinking", 0, mul(white, ringThink)},
		{"speaking", 0, [3]float64{51, 51, 51}},
		{"muted", 0, [3]float64{255 * ringMuted, 0, 0}},
		{"ringing", 0, mul(white, ringAlarm)},
		{"ringing", 500, [3]float64{}},
		{"ringing", 1400, mul(white, ringAlarm)},
		{"setup", 1000, [3]float64{0, 0, 255 * ringSetup}},
		{"lost", 600, mul(white, ringLost)},
	} {
		s := ringNamed(c.state)
		if got := seg(d.ringTarget(s, at(c.ms)), 7); !near(got, c.want) {
			t.Errorf("%s at %d ms: segment %v, want %v", c.state, c.ms, got, c.want)
		}
	}
	// the error at the top of its first pulse (the flash began at at(0))
	d.mu.Lock()
	d.hw.errorUntil = at(0).Add(time.Second)
	d.mu.Unlock()
	if got := seg(d.ringTarget(ledError, at(175)), 0); !near(got, [3]float64{255 * ringError, 0, 0}) {
		t.Errorf("error: %v", got)
	}
	if got := seg(d.ringTarget(ledError, at(450)), 0); got != [3]float64{} {
		t.Errorf("error between the pulses: %v", got)
	}
	d.mu.Lock()
	d.hw.errorUntil = time.Time{}
	d.mu.Unlock()
	// a notification: the clock's frame on four arcs
	d.notifyLEDs("red", 5, "solid")
	if got := seg(d.ringTarget(ledNotify, at(0)), 11); got != [3]float64{255, 0, 0} {
		t.Errorf("notify solid: %v", got)
	}
	d.notifyLEDs("red", 5, "blink")
	if got := seg(d.ringTarget(ledNotify, at(600)), 11); got != [3]float64{} {
		t.Errorf("notify blink off: %v", got)
	}
	d.clearLEDNotify()
	// the stock hold (not reachable on the Dot): amber, one arc more every 3 s
	d.mu.Lock()
	d.stockAt = at(0).Add(-4 * time.Second)
	d.mu.Unlock()
	f := d.ringTarget(ledStock, at(0))
	if seg(f, 5) != ([3]float64{255, 128, 0}) || seg(f, 6) != [3]float64{} {
		t.Errorf("stock hold after 4 s (two arcs): %v %v", seg(f, 5), seg(f, 6))
	}
	d.mu.Lock()
	d.stockAt, d.hw.idleColour = time.Time{}, [4]hw.RGB{{R: 10, G: 20, B: 30}, {}, {}, {}}
	d.mu.Unlock()
	// Home Assistant's status LED colour shows while idle
	if got := seg(d.ringTarget(ledIdle, at(0)), 9); got != [3]float64{10, 20, 30} {
		t.Errorf("idle colour: %v", got)
	}
	d.mu.Lock()
	d.hw.idleColour = [4]hw.RGB{}
	d.mu.Unlock()
}

// ringNamed is the state constant of the name ledStateName gives it.
func ringNamed(name string) int {
	for s := ledListening; s <= ledVolume; s++ {
		if ledStateName(s) == name {
			return s
		}
	}
	panic("no state " + name)
}

// With Animate the turns move: the listening breathe is the clock's pulse.
func TestRingAnimated(t *testing.T) {
	d, _ := ringDaemon(t, &bytes.Buffer{})
	white := [3]float64{255, 255, 255}
	for ms, f := range map[int]float64{0: 0.03, 1000: 1} {
		if got := seg(d.ringTarget(ledListening, at(ms)), 4); !near(got, mul(white, ringTurn*f)) {
			t.Errorf("listening at %d ms: %v, want %v", ms, got, mul(white, ringTurn*f))
		}
	}
	// the thinking comet turns: the head is at segment 0 at a whole second
	// (multiples of 2 s) and at 6 one second later
	if got := seg(d.ringTarget(ledThinking, at(2000)), 0); !near(got, mul(white, ringThink)) {
		t.Errorf("thinking head: %v", got)
	}
	if got := seg(d.ringTarget(ledThinking, at(3000)), 6); !near(got, mul(white, ringThink)) {
		t.Errorf("thinking head after a second: %v", got)
	}
	// the start-up sweep is the same comet at the listening level
	if got := seg(d.ringTarget(ledSweep, at(2000)), 0); !near(got, mul(white, ringTurn)) {
		t.Errorf("sweep head: %v", got)
	}
}

// Brightness scales every state but the alarm, and so does the night
// schedule; the LEDs' colours are the ring's.
func TestRingBrightnessAndNight(t *testing.T) {
	d, _ := ringDaemon(t, &bytes.Buffer{})
	d.cfg.Update(func(c *config.Config) {
		c.LEDs = config.LEDs{Brightness: 50, Listening: "#0000ff", Ringing: "#ff0000", Muted: "#00ff00"}
	})
	if got := seg(d.ringTarget(ledListening, at(1000)), 0); !near(got, [3]float64{0, 0, 255 * ringTurn * 0.5}) {
		t.Errorf("listening at 50 %%: %v", got)
	}
	if got := seg(d.ringTarget(ledMuted, at(0)), 0); got != [3]float64{0, 127.5, 0} {
		t.Errorf("a muted colour of the settings is shown as it is: %v", got)
	}
	if got := seg(d.ringTarget(ledRinging, at(0)), 0); !near(got, [3]float64{255 * ringAlarm, 0, 0}) {
		t.Errorf("ringing ignores Brightness, as on the clock: %v", got)
	}
	d.night.mu.Lock()
	d.night.active = true
	d.night.mu.Unlock()
	if got := seg(d.ringTarget(ledListening, at(1000)), 0); !near(got, [3]float64{0, 0, 255 * 0.5 * ringTurn * ringNight}) {
		t.Errorf("listening at night: %v", got)
	}
	if got := seg(d.ringTarget(ledLost, at(600)), 0); !near(got, [3]float64{255 * ringLost * 0.5 * ringNight, 255 * ringLost * 0.5 * ringNight, 255 * ringLost * 0.5 * ringNight}) {
		t.Errorf("lost at night: %v", got)
	}
	if got := seg(d.ringTarget(ledRinging, at(0)), 0); !near(got, [3]float64{255 * ringAlarm, 0, 0}) {
		t.Errorf("ringing ignores the night, as it has to be noticed: %v", got)
	}
	d.night.mu.Lock()
	d.night.active = false
	d.night.mu.Unlock()
	// Brightness 0 is the ring off (the alarm still blinks, as on the clock)
	d.cfg.Update(func(c *config.Config) { c.LEDs.Brightness = 0 })
	if got := seg(d.ringTarget(ledListening, at(1000)), 0); got != [3]float64{} {
		t.Errorf("brightness 0: %v", got)
	}
	if got := seg(d.ringTarget(ledRinging, at(0)), 0); !near(got, [3]float64{255 * ringAlarm, 0, 0}) {
		t.Errorf("brightness 0, ringing: %v", got)
	}
}

// Speaking follows the answer's loudness with the frame the clock's four
// LEDs get (speakLevels): in the "voicebox" style, two columns: the top one
// follows the middle LEDs, the bottom one the outer pair a moment later;
// every segment dark or at the peak. With nothing playing that frame is the
// imitation (speak), as on the clock. The other styles: ringstyle_test.go.
func TestRingSpeaking(t *testing.T) {
	d, _ := ringDaemon(t, &bytes.Buffer{})
	d.cfg.Update(func(c *config.Config) { c.LEDs.Animate, c.LEDs.SpeakStyle = true, config.SpeakStyleVoicebox })
	if got := config.DefaultLEDs().SpeakStyle; got != config.SpeakStyleSteps {
		t.Errorf("the default style is %q, want steps", got)
	}
	now := at(1234)
	l, l2 := d.speakLevels(time.Duration(now.UnixNano())), [4]float64{}
	if l != speak(time.Duration(now.UnixNano())) {
		t.Errorf("speakLevels with nothing playing: %v, want the imitation %v", l, speak(time.Duration(now.UnixNano())))
	}
	f := d.ringTarget(ledSpeaking, now)
	for i := 0; i < 12; i++ {
		want := 51 * ringSpeakPeak * 0.6 * ringSpeakStyle(config.SpeakStyleVoicebox, ringLevels(l))[i]
		if got := seg(f, i); !near(got, [3]float64{want, want, want}) {
			t.Fatalf("segment %d: %v, want %v", i, got, want)
		}
	}
	// the clock's four LEDs take the frame as it is, floor included: the
	// ring's mapping (dark at the floor) is the ring's own
	c := ledColours(d.cfg.Get().LEDs.Responding)
	for i := range c {
		c[i] = c[i].Scale(l[i])
	}
	if c[1].R != uint8(float64(51)*l[1]) { // Scale truncates
		t.Errorf("the clock's middle LED: %v", c[1])
	}
	// the top of the frame: both columns of five at the peak (60 % of the
	// default colour at full), 3 and 9 between them dark; the ring follows
	// with the short approach; the other states keep the ring's own
	d.ledRing.levels = func(time.Duration) [4]float64 { return levelFrame(1) }
	f = held(d, 1, 40)
	for i := 0; i < 12; i++ {
		want := 153.0
		if i == 3 || i == 9 {
			want = 0
		}
		if got := seg(f, i); !near(got, [3]float64{want, want, want}) {
			t.Errorf("the top of the frame: segment %d %v, want %v", i, got, want)
		}
	}
	if d.ringEaseFor(ledSpeaking) != ringSpeakEase || d.ringEaseFor(ledListening) != ringEase {
		t.Error("the approach: short while speaking, the ring's own otherwise")
	}
	d.cfg.Update(func(c *config.Config) { c.LEDs.Animate = false })
	if d.ringEaseFor(ledSpeaking) != ringEase {
		t.Error("without Animate the speaking state keeps the ring's own approach")
	}
	d.ledRing.levels = nil
	d.cfg.Update(func(c *config.Config) { c.LEDs.Animate = true })
	// a turn that plays: the answer's envelope is used, not the imitation. A
	// voice in the mixer that is silent takes the middle LEDs to their floor.
	v := d.out.Play(output.NewSamples(make([]float32, 4800), 1), 1, "voice")
	if !d.out.Busy("voice") {
		t.Fatal("the voice is not in the mixer")
	}
	for i := 0; i < 20; i++ {
		l2 = d.speakLevels(time.Duration(now.UnixNano()))
	}
	if math.Abs(l2[1]-0.06) > 1e-3 {
		t.Errorf("a silent answer: middle level %v, want the floor 0.06", l2[1])
	}
	f = held(d, 0, 40)
	if got := seg(f, 4); got != ([3]float64{}) {
		t.Errorf("a silent answer: the ring's middle arc %v, want dark (the floor maps to 0)", got)
	}
	d.out.Stop(v)
}

// The ring's states: the LEDs' order, with the Dot's own under the mute.
// The clock's ledState does not know them.
func TestRingState(t *testing.T) {
	d, _ := ringDaemon(t, &bytes.Buffer{})
	d.sat = &esphome.VoiceSatellite{}
	lost := func(on bool) {
		d.mu.Lock()
		d.haSeen = time.Time{}
		if on {
			d.haSeen = time.Now().Add(-40 * time.Second)
		}
		d.mu.Unlock()
	}
	muted := func(on bool) {
		d.mu.Lock()
		d.muted = on
		d.mu.Unlock()
	}
	// idle, then lost, then muted: lost wins over muted
	lost(false)
	if s, _ := d.ringStateAt(time.Now()); s != ledIdle {
		t.Errorf("idle: %s", ledStateName(s))
	}
	lost(true)
	muted(true)
	if s, _ := d.ringStateAt(time.Now()); s != ledLost {
		t.Errorf("lost over muted: %s", ledStateName(s))
	}
	// the clock's state is still muted: its face shows the hint, its LEDs do not
	if s := d.ledState(); s != ledMuted {
		t.Errorf("the clock's LEDs on HA lost: %s, want muted", ledStateName(s))
	}
	// the hint off in the settings: no cue
	d.cfg.Update(func(c *config.Config) { c.Display.HALostHint = "off" })
	if s, _ := d.ringStateAt(time.Now()); s != ledMuted {
		t.Errorf("hint off: %s, want muted", ledStateName(s))
	}
	d.cfg.Update(func(c *config.Config) { c.Display.HALostHint = "icon" })
	// the setup hotspot over lost, a notification over the hotspot, a turn over all
	d.setup = &setupMode{active: true}
	if s, _ := d.ringStateAt(time.Now()); s != ledSetup {
		t.Errorf("setup over lost: %s", ledStateName(s))
	}
	d.notifyLEDs("blue", 5, "solid")
	if s, until := d.ringStateAt(time.Now()); s != ledNotify || time.Until(until) < 4*time.Second {
		t.Errorf("notify over setup: %s, %v", ledStateName(s), until)
	}
	d.mu.Lock()
	d.st = stListening
	d.mu.Unlock()
	if s, _ := d.ringStateAt(time.Now()); s != ledListening {
		t.Errorf("a turn over all: %s", ledStateName(s))
	}
	d.mu.Lock()
	d.st = stIdle
	d.mu.Unlock()
	// an error flash ends by itself: its end is the state's deadline
	d.mu.Lock()
	d.hw.errorUntil = time.Now().Add(time.Second)
	d.mu.Unlock()
	if s, until := d.ringStateAt(time.Now()); s != ledError || time.Until(until) > time.Second {
		t.Errorf("error: %s, %v", ledStateName(s), until)
	}
	d.mu.Lock()
	d.hw.errorUntil = time.Time{}
	d.mu.Unlock()
	// the start-up sweep: under everything the clock shows, over lost and muted
	d.clearLEDNotify()
	d.ledRing.sweepUntil = time.Now().Add(time.Second)
	if s, until := d.ringStateAt(time.Now()); s != ledSweep || time.Until(until) > time.Second {
		t.Errorf("sweep: %s, %v", ledStateName(s), until)
	}
	d.previewLEDs(ledMuted)
	if s, _ := d.ringStateAt(time.Now()); s != ledMuted {
		t.Errorf("a preview over the sweep: %s", ledStateName(s))
	}
	d.ledRing.sweepUntil = time.Time{}
	// which states move by themselves
	for s, want := range map[int]bool{ledRinging: true, ledError: true, ledLost: true, ledSetup: true, ledSweep: true,
		ledListening: true, ledThinking: true, ledSpeaking: true, ledNotify: false, ledMuted: false, ledIdle: false, ledStock: false} {
		if got := d.ringMoves(s); got != want {
			t.Errorf("%s moves = %v", ledStateName(s), got)
		}
	}
	d.notifyLEDs("blue", 5, "pulse")
	if !d.ringMoves(ledNotify) || ringEvery(ledListening) != ringSlow || ringEvery(ledSpeaking) != ringFast {
		t.Error("a pulsing notification moves; speaking is fast, listening slow")
	}
	d.cfg.Update(func(c *config.Config) { c.LEDs.Animate = false })
	if d.ringMoves(ledListening) || d.ringMoves(ledThinking) || d.ringMoves(ledSpeaking) {
		t.Error("without Animate the turns are still")
	}
}

// The eased step: a change approaches its target without a hard step or an
// overshoot, is within half a unit after a few frames, and is written as
// whole bytes. A target that changed after a long rest still eases in.
func TestRingEase(t *testing.T) {
	r := &ringDisplay{dev: &fakeRing{}, log: slog.New(slog.NewTextHandler(io.Discard, nil)), state: -1}
	now := at(0)
	white := [36]float64{}
	for i := range white {
		white[i] = 255
	}
	var frames []float64
	settledAt := -1
	for i := 0; i < 18; i++ {
		if i > 0 {
			now = now.Add(ringFast)
		}
		settled := r.step(white, now, ringEase)
		v := r.cur[0]
		if i > 0 && (v < frames[i-1] || v > 255) {
			t.Fatalf("frame %d: %v after %v: not monotonic within range", i, v, frames[i-1])
		}
		if i == 4 && v < 229 { // 90 % after 160 ms of steps
			t.Errorf("after 160 ms: %v, want 90 %% of the way", v)
		}
		if settled && settledAt < 0 {
			settledAt = i
		}
		if !settled && settledAt >= 0 {
			t.Errorf("settled at frame %d, then not", settledAt)
		}
		frames = append(frames, v)
	}
	if settledAt < 0 || settledAt > 14 { // within half a unit: 255 * 0.565^11 < 0.5
		t.Errorf("not settled after %d frames", settledAt)
	}
	// the first frame (nothing before it) and the first step (255 * (1 - e^(-40/70)))
	if frames[0] != 0 || frames[1] != 255*(1-math.Exp(-40.0/70.0)) {
		t.Errorf("frames %v %v", frames[0], frames[1])
	}
	if ringColours(r.cur)[0] != (hw.RGB{R: 255, G: 255, B: 255}) {
		t.Errorf("settled on %v", ringColours(r.cur)[0])
	}
	// back to dark: the same way down
	now = now.Add(ringFast)
	if settled := r.step([36]float64{}, now, ringEase); settled || r.cur[0] >= frames[len(frames)-1] {
		t.Errorf("step down: settled %v, %v", settled, r.cur[0])
	}
	for i := 0; i < 12; i++ {
		now = now.Add(ringFast)
		r.step([36]float64{}, now, ringEase)
	}
	if r.cur[0] != 0 {
		t.Errorf("back to dark: %v", r.cur[0])
	}
	// after a long rest (the loop slept), a new target does not jump to it
	now = now.Add(2 * time.Second)
	r.step(white, now, ringEase)
	if r.cur[0] > 120 {
		t.Errorf("a jump after a rest: %v", r.cur[0])
	}
	// blank: out at once
	r.blank()
	if r.cur[0] != 0 || r.dev.Frames() < 1 {
		t.Errorf("blank: %v, %d frames", r.cur[0], r.dev.Frames())
	}
}

// The loop: idle writes one blank frame and then nothing; a turn wakes it
// and frames flow; back to idle the frames stop; a static state writes
// until it is settled, then nothing; on the way out the ring is blanked.
// Each state is logged once.
func TestRingLoop(t *testing.T) {
	var buf bytes.Buffer
	d, f := ringDaemon(t, &buf)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { d.runLEDs(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	time.Sleep(300 * time.Millisecond)
	if n := f.Frames(); n != 1 || f.last() != ([hw.RingSegments]hw.RGB{}) {
		t.Fatalf("idle: %d frames, last %v; want one blank", n, f.last())
	}
	// listening: frames flow, all segments one white level, breathing. A
	// whole period of the breathe: at its bottom consecutive frames round
	// to the same bytes and are not written, so a short window counts 5-10
	// by where in the breathe it falls.
	d.cfg.Update(func(c *config.Config) { c.LEDs.Animate = true })
	d.mu.Lock()
	d.st = stListening
	d.mu.Unlock()
	d.updateLEDs() // what a turn's start does
	time.Sleep(2200 * time.Millisecond)
	frames := f.all()
	if n := len(frames); n < 15 {
		t.Fatalf("listening: %d frames in 2.2 s, want the breathe (every %v, some frames alike at its bottom)", n, ringSlow)
	}
	levels := map[uint8]bool{}
	for _, fr := range frames[1:] {
		for _, c := range fr {
			if c.R != c.G || c.G != c.B || c != fr[0] || c.R > 90 {
				t.Fatalf("a frame is not one white level within the listening share: %v", fr)
			}
			levels[c.R] = true
		}
	}
	if len(levels) < 3 {
		t.Errorf("the breathe moved through %d levels in 2.2 s", len(levels))
	}
	// the ring stays on the turn: no state change, no log line
	before := len(logLines(&buf))
	time.Sleep(300 * time.Millisecond)
	if lines := logLines(&buf); len(lines) != before {
		t.Errorf("while the state holds: logged %q", lines[before:])
	}
	// back to idle: the frames stop and stay stopped
	d.mu.Lock()
	d.st = stIdle
	d.mu.Unlock()
	d.updateLEDs()
	time.Sleep(1200 * time.Millisecond)
	n := int(f.Frames())
	time.Sleep(2500 * time.Millisecond)
	if m := int(f.Frames()); m != n {
		t.Errorf("idle keeps writing: %d frames, then %d", n, m)
	}
	if f.last() != ([hw.RingSegments]hw.RGB{}) {
		t.Errorf("idle: the ring shows %v", f.last()[0])
	}
	// muted: dim red, then still
	d.mu.Lock()
	d.muted = true
	d.mu.Unlock()
	d.updateLEDs()
	time.Sleep(1200 * time.Millisecond)
	n = int(f.Frames())
	time.Sleep(2300 * time.Millisecond)
	if m := int(f.Frames()); m != n {
		t.Errorf("muted keeps writing: %d frames, then %d", n, m)
	}
	if last := f.last(); last[0] != (hw.RGB{R: uint8(math.Round(255 * ringMuted))}) {
		t.Errorf("muted: %v", last[0])
	}
	// the log: each state once, in order
	var states []string
	for _, l := range logLines(&buf) {
		if strings.Contains(l, "ring state") {
			states = append(states, l[strings.Index(l, "state=")+6:])
		}
	}
	if strings.Join(states, ",") != "idle,listening,idle,muted" {
		t.Errorf("state lines %q", states)
	}
	// the status and the face know the ring
	s := d.ringStatus()
	if s["present"] != true || s["state"] != "muted" || s["segments"] == nil {
		t.Errorf("ring status %v", s)
	}
	face := (&webBackend{d: d, tk: d.tk, usb: &usbSock{}}).Face()
	if ring, ok := face["ring"].([][3]int); !ok || len(ring) != 12 || ring[0] != [3]int{46, 0, 0} {
		t.Errorf("face ring %v", face["ring"])
	}
	if st := (&webBackend{d: d, tk: d.tk, usb: &usbSock{}}).Status(); st["ring"] == nil {
		t.Error("the status has no ring")
	}
	// out: the ring is blanked
	cancel()
	<-done
	if f.last() != ([hw.RingSegments]hw.RGB{}) {
		t.Errorf("on exit: %v", f.last()[0])
	}
	// the clock: no ring in the status, none in the face
	c := statusDaemon(t, board.Luna)
	if c.ringStatus() != nil || c.ringSegments() != nil {
		t.Error("the clock has a ring status")
	}
	if _, ok := (&webBackend{d: c, tk: c.tk, usb: &usbSock{}}).Face()["ring"]; ok {
		t.Error("the clock's face has a ring")
	}
}

// A preview, a notification and its clear wake the loop at once (the clock's
// 40 ms ticker used to catch them): nothing of the 2 s rest is left.
func TestRingWake(t *testing.T) {
	d, f := ringDaemon(t, &bytes.Buffer{})
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { d.runLEDs(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	time.Sleep(300 * time.Millisecond)
	n := int(f.Frames())
	d.previewLEDs(ledMuted) // a still state: one eased run, right away
	deadline := time.Now().Add(600 * time.Millisecond)
	for int(f.Frames()) == n && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if int(f.Frames()) == n {
		t.Error("a preview did not reach the ring within 0.6 s")
	}
	want := hw.RGB{R: uint8(math.Round(255 * ringMuted))}
	deadline = time.Now().Add(time.Second)
	for f.last()[0] != want && time.Now().Before(deadline) { // then the eased way up
		time.Sleep(20 * time.Millisecond)
	}
	if last := f.last(); last[0] != want {
		t.Errorf("the preview shows %v", last[0])
	}
	// the preview ends by itself (3 s) and the ring eases back to idle
	deadline = time.Now().Add(4500 * time.Millisecond)
	for f.last() != ([hw.RingSegments]hw.RGB{}) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if last := f.last(); last != ([hw.RingSegments]hw.RGB{}) {
		t.Errorf("after the preview: %v", last[0])
	}
	n = int(f.Frames())
	d.notifyLEDs("blue", 5, "solid")
	deadline = time.Now().Add(600 * time.Millisecond)
	for int(f.Frames()) == n && time.Now().Before(deadline) { // the first frame at once
		time.Sleep(20 * time.Millisecond)
	}
	if int(f.Frames()) == n {
		t.Error("a notification did not reach the ring within 0.6 s")
	}
	deadline = time.Now().Add(time.Second)
	for f.last()[3] != (hw.RGB{B: 255}) && time.Now().Before(deadline) { // then the eased way up
		time.Sleep(20 * time.Millisecond)
	}
	if last := f.last(); last[3] != (hw.RGB{B: 255}) {
		t.Errorf("the notification shows %v", last[3])
	}
	d.clearLEDNotify()
	deadline = time.Now().Add(600 * time.Millisecond)
	for f.last() != ([hw.RingSegments]hw.RGB{}) && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if f.last() != ([hw.RingSegments]hw.RGB{}) {
		t.Errorf("after led_clear: %v", f.last()[3])
	}
	// the clock: a daemon without a ring wakes nothing (the calls are safe there)
	c := statusDaemon(t, board.Luna)
	c.previewLEDs(ledMuted)
	c.notifyLEDs("blue", 5, "solid")
	c.clearLEDNotify()
}

// Without Animate the turns are still: listening writes up to its level,
// then nothing.
func TestRingLoopStatic(t *testing.T) {
	d, f := ringDaemon(t, &bytes.Buffer{})
	d.cfg.Update(func(c *config.Config) { c.LEDs.Animate = false })
	d.mu.Lock()
	d.st = stListening
	d.mu.Unlock()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { d.runLEDs(ctx); close(done) }()
	defer func() { cancel(); <-done }()
	time.Sleep(1500 * time.Millisecond)
	n := int(f.Frames())
	if n < 2 || n > 14 { // blank, then the eased frames to the level
		t.Fatalf("static listening: %d frames", n)
	}
	if last := f.last(); last[0] != (hw.RGB{R: 89, G: 89, B: 89}) {
		t.Errorf("static listening: %v", last[0])
	}
	time.Sleep(2300 * time.Millisecond)
	if m := int(f.Frames()); m != n {
		t.Errorf("static listening keeps writing: %d, then %d", n, m)
	}
}
