package main

import (
	"context"
	"math"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/hw"
	"lenovo-satellite/internal/output"
)

// The volume cue on the Echo Dot 2's ring (ring.go): after a change of the
// speaker volume the ring shows the level as a gauge for ringVolumeFor. The
// arc's levels, the colour, the window and its extension, what stays over
// it, and the clock's LEDs untouched.

// volumeDaemon is the Dot with a (fake) ring and everything a volume change
// touches (the mixer, the saver, the page's remote).
func volumeDaemon(t *testing.T) (*daemon, *fakeRing, *webBackend) {
	t.Helper()
	d, b, _, _ := heroDaemon(t, board.Biscuit)
	f := &fakeRing{}
	d.ledRing = &ringDisplay{dev: f, log: d.log, kick: make(chan struct{}, 1), state: -1}
	d.cfg.Update(func(c *config.Config) { c.LEDs.Animate = false }) // still shapes
	return d, f, b
}

// frame is a ring frame as the renderer's channels (0-255 each).
func frame(c [hw.RingSegments]hw.RGB) [36]float64 {
	var out [36]float64
	for i, x := range c {
		out[i*3], out[i*3+1], out[i*3+2] = float64(x.R), float64(x.G), float64(x.B)
	}
	return out
}

// close3 is near with a tolerance of its own: the speaker's volume is a
// float32, so a level set as 0.33 reaches the ring as 0.33000001.
func close3(a, b [3]float64, tol float64) bool {
	for i := range a {
		if math.Abs(a[i]-b[i]) > tol {
			return false
		}
	}
	return true
}

// settlesWithin polls ok every 20 ms until it holds or limit has passed.
func settlesWithin(limit time.Duration, ok func() bool) bool {
	deadline := time.Now().Add(limit)
	for time.Now().Before(deadline) {
		if ok() {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return ok()
}

// The gauge: the volume times twelve segments from segment 0 clockwise, the
// segment at the front fractional; 0 % is one dim segment, 100 % the whole
// ring, and nothing is ever lit behind the front.
func TestRingGauge(t *testing.T) {
	all := func(v float64) [hw.RingSegments]float64 {
		var out [hw.RingSegments]float64
		for i := range out {
			out[i] = v
		}
		return out
	}
	min := [hw.RingSegments]float64{}
	min[0] = ringVolumeMin
	for _, c := range []struct {
		pct  float64
		want [hw.RingSegments]float64
	}{
		{0, min},
		{1, min}, // a twelfth of a segment: still the minimum's dim segment
		{33, [hw.RingSegments]float64{1, 1, 1, 0.96}},
		{50, [hw.RingSegments]float64{1, 1, 1, 1, 1, 1}},
		{99, [hw.RingSegments]float64{1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 1, 0.88}},
		{100, all(1)},
	} {
		got := ringGauge(c.pct / 100)
		for i := range got {
			if math.Abs(got[i]-c.want[i]) > 1e-9 {
				t.Errorf("%v %%: segment %d at %v, want %v (all: %v)", c.pct, i, got[i], c.want[i], got)
			}
		}
	}
	// out of range is clamped; the levels only grow with the volume, and
	// stay within 0-1
	if got := ringGauge(-0.5); got != min {
		t.Errorf("below zero: %v", got)
	}
	if got := ringGauge(1.5); got != all(1) {
		t.Errorf("above one: %v", got)
	}
	prev := ringGauge(0)
	for i := 1; i <= 100; i++ {
		got := ringGauge(float64(i) / 100)
		for s, v := range got {
			if v+1e-12 < prev[s] || v < 0 || v > 1 {
				t.Fatalf("%d %%: segment %d at %v after %v", i, s, v, prev[s])
			}
		}
		prev = got
	}
	// the front glides: a step of 5 % (the buttons') moves it by 0.6 segment,
	// so the front segment takes a fractional level
	if got := ringGauge(0.30); math.Abs(got[3]-0.6) > 1e-9 || got[4] != 0 {
		t.Errorf("30 %%: %v", got)
	}
	// the start: ringVolumeTop, clockwise (the next segment is the next place)
	top := ringVolumeTop % hw.RingSegments
	g := ringGauge(0.2)
	if g[top] != 1 || g[(top+1)%hw.RingSegments] != 1 || math.Abs(g[(top+2)%hw.RingSegments]-0.4) > 1e-9 || g[(top+3)%hw.RingSegments] != 0 || g[(top+hw.RingSegments-1)%hw.RingSegments] != 0 {
		t.Errorf("20 %% from segment %d: %v", top, g)
	}
}

// What the cue puts on the ring: the gauge at the speaker's volume in the
// volume colour (white by default), at ringVolume, scaled by Brightness and
// the night schedule as every state but the alarm; a preview shows
// ringVolumePreview whatever the volume is.
func TestRingVolumeTarget(t *testing.T) {
	d, _, b := volumeDaemon(t)
	white := func(level float64) [3]float64 {
		return [3]float64{255 * ringVolume * level, 255 * ringVolume * level, 255 * ringVolume * level}
	}
	now := at(5000)
	// the slider's way: the web action sets the volume
	if err := b.Action("volume", 0.33); err != nil {
		t.Fatal(err)
	}
	f := d.ringTarget(ledVolume, now)
	for i, want := range [][3]float64{white(1), white(1), white(1), white(0.96), {}, {}, {}, {}, {}, {}, {}, {}} {
		if got := seg(f, i); !close3(got, want, 0.01) {
			t.Errorf("33 %%: segment %d %v, want %v", i, got, want)
		}
	}
	// the minimum: one dim segment
	d.setVolume(0)
	f = d.ringTarget(ledVolume, now)
	if got := seg(f, 0); !close3(got, white(ringVolumeMin), 0.01) || seg(f, 1) != ([3]float64{}) {
		t.Errorf("0 %%: %v %v, want one dim segment", seg(f, 0), seg(f, 1))
	}
	// full: the whole ring
	d.setVolume(1)
	f = d.ringTarget(ledVolume, now)
	if got := seg(f, 11); !close3(got, white(1), 0.01) {
		t.Errorf("100 %%: the last segment %v", got)
	}
	// a colour of its own reaches the ring at the share
	d.cfg.Update(func(c *config.Config) { c.LEDs.Volume = "#ff40a0" })
	d.setVolume(0.5)
	if got := seg(d.ringTarget(ledVolume, now), 5); !close3(got, [3]float64{127.5, 32, 80}, 0.01) {
		t.Errorf("a custom colour: %v", got)
	}
	// Brightness and the night schedule scale it
	d.cfg.Update(func(c *config.Config) { c.LEDs.Brightness = 50 })
	d.night.mu.Lock()
	d.night.active = true
	d.night.mu.Unlock()
	if got := seg(d.ringTarget(ledVolume, now), 0); !close3(got, [3]float64{255 * 0.25 * ringNight, 64 * 0.25 * ringNight, 160 * 0.25 * ringNight}, 0.01) {
		t.Errorf("at night, 50 %%: %v", got)
	}
	d.night.mu.Lock()
	d.night.active = false
	d.night.mu.Unlock()
	// a LEDs setting with nothing for the ring's own states (as the tests
	// build one): the default, white
	d.cfg.Update(func(c *config.Config) { c.LEDs = config.LEDs{Brightness: 100} })
	if got := seg(d.ringTarget(ledVolume, now), 0); !close3(got, white(1), 0.01) {
		t.Errorf("without the setting: %v, want the default", got)
	}
	// a preview shows ringVolumePreview (60 %), whatever the volume is
	d.setVolume(0.1)
	d.previewLEDs(ledVolume)
	if s, until := d.ringStateAt(time.Now()); s != ledVolume || time.Until(until) <= 2*time.Second {
		t.Fatalf("a volume preview: %s, %v", ledStateName(s), until)
	}
	f = d.ringTarget(ledVolume, time.Now())
	for i, want := range [][3]float64{white(1), white(1), white(1), white(1), white(1), white(1), white(1), white(0.2), {}} {
		if got := seg(f, i); !close3(got, want, 1e-9) {
			t.Errorf("the preview: segment %d %v, want %v", i, got, want)
		}
	}
}

// The window: a change shows the gauge for ringVolumeFor after the last
// change, then the ring goes back to what is under it; a second change moves
// the end and the level follows; every way the volume changes sets it (the
// Dot's buttons and the page's keys, the page's slider, Home Assistant); the
// loop draws it and lets it go.
func TestRingVolumeCue(t *testing.T) {
	d, f, b := volumeDaemon(t)
	d.setVolume(0.33)
	now := time.Now()
	s, until := d.ringStateAt(now)
	if s != ledVolume || until.Sub(now) <= 1400*time.Millisecond || until.Sub(now) > ringVolumeFor {
		t.Errorf("after a change: %s for %v, want volume for %v", ledStateName(s), until.Sub(now), ringVolumeFor)
	}
	if got := seg(d.ringTarget(ledVolume, now), 3); !close3(got, [3]float64{122.4, 122.4, 122.4}, 0.01) {
		t.Errorf("the gauge after a change to 33 %%: %v", got)
	}
	// still: it eases in and waits for its end
	if d.ringMoves(ledVolume) || ringEvery(ledVolume) != ringSlow || d.ringEaseFor(ledVolume) != ringEase {
		t.Error("the cue moves, or is not at the ring's own cadence")
	}
	if s, _ := d.ringStateAt(until); s != ledIdle {
		t.Errorf("at its end: %s, want idle", ledStateName(s))
	}
	if s, _ := d.ringStateAt(until.Add(time.Second)); s != ledIdle {
		t.Errorf("after its end: %s, want idle", ledStateName(s))
	}
	// the ring's loop was woken
	select {
	case <-d.ledRing.kick:
	default:
		t.Error("a change did not wake the ring")
	}
	// a second change within the window moves the end: the gauge stays on
	t0 := at(10_000)
	d.showVolume(t0)
	if _, until = d.ringStateAt(t0.Add(time.Second)); !until.Equal(t0.Add(ringVolumeFor)) {
		t.Errorf("the end of the first change: %v", until)
	}
	d.showVolume(t0.Add(time.Second))
	if s, until = d.ringStateAt(t0.Add(2 * time.Second)); s != ledVolume || !until.Equal(t0.Add(time.Second+ringVolumeFor)) {
		t.Errorf("a second change: %s until %v, want volume until %v", ledStateName(s), until, t0.Add(time.Second+ringVolumeFor))
	}
	if s, _ := d.ringStateAt(t0.Add(time.Second + ringVolumeFor)); s != ledIdle {
		t.Errorf("after the extended window: %s, want idle", ledStateName(s))
	}
	// the level follows live: the buttons' step, the page's keys, Home Assistant
	d.setVolume(0.5)
	d.onKey(hw.KeyEvent{Code: hw.KeyVolumeUp, Value: 1})
	if got := d.ringTarget(ledVolume, time.Now()); !close3(seg(got, 5), [3]float64{127.5, 127.5, 127.5}, 0.01) || !close3(seg(got, 6), [3]float64{76.5, 76.5, 76.5}, 0.01) {
		t.Errorf("after the button's step to 55 %%: %v %v", seg(got, 5), seg(got, 6))
	}
	if err := b.Action("volume_down", 0); err != nil { // the page's - key: the button's press
		t.Fatal(err)
	}
	if _, until = d.ringStateAt(time.Now()); time.Until(until) <= 1400*time.Millisecond {
		t.Errorf("the page's key: the cue ends in %v", time.Until(until))
	}
	d.onMediaCommand(esphome.MediaCommand{HasVolume: true, Volume: 0.05})
	if got := d.ringTarget(ledVolume, time.Now()); !close3(seg(got, 0), [3]float64{76.5, 76.5, 76.5}, 0.01) || seg(got, 1) != ([3]float64{}) {
		t.Errorf("Home Assistant's volume change did not reach the gauge: %v %v", seg(got, 0), seg(got, 1))
	}
	if s, _ := d.ringStateAt(time.Now()); s != ledVolume {
		t.Errorf("after Home Assistant's change: %s, want volume", ledStateName(s))
	}
	// the loop draws it and lets it go: with the loop running, a change takes
	// the ring to the gauge and, once the window is over, back to dark
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { d.runRing(ctx); close(done) }()
	d.setVolume(0.5)
	gauge := frame(f.last())
	if !settlesWithin(2*time.Second, func() bool {
		gauge = frame(f.last())
		return close3(seg(gauge, 5), [3]float64{128, 128, 128}, 1) && seg(gauge, 6) == ([3]float64{}) // the ring's bytes: 127.5 rounds to 128
	}) {
		t.Fatalf("the loop never showed the gauge: %v", gauge)
	}
	if !settlesWithin(4*time.Second, func() bool { return f.last() == ([hw.RingSegments]hw.RGB{}) }) {
		t.Errorf("the ring is not dark %v after the last change", time.Since(now))
	}
	cancel()
	<-done
}

// What stays visible over the cue, and what it covers (ring.go's header):
// muted, the lost swell, an error flash, a ringing timer or alarm, the
// back-to-stock hold, rescue mode, the sweep, the setup hotspot and a preview
// stay; a turn's light, a notification and the idle colours give way; the
// setting switches the cue off like any state.
func TestRingVolumeOrder(t *testing.T) {
	d, _, _ := volumeDaemon(t)
	situation := func(st state, speaking, mic, hotspot, ringing bool) {
		d.mu.Lock()
		d.st, d.speaking, d.muted = st, speaking, mic
		d.alarm = nil
		if ringing {
			d.alarm = &output.Voice{}
		}
		d.mu.Unlock()
		d.setup = nil
		if hotspot {
			d.setup = &setupMode{active: true}
		}
	}
	now := at(5000)
	want := func(name string) {
		t.Helper()
		if s, _ := d.ringStateAt(now); s != ringNamed(name) {
			t.Errorf("state %d, speaking %v, muted %v: the ring shows %s, want %s", d.st, d.speaking, d.muted, ledStateName(s), name)
		}
	}
	// no change yet: nothing
	if s, _ := d.ringStateAt(now); s != ledIdle {
		t.Errorf("before any change: %s", ledStateName(s))
	}
	d.showVolume(now)
	situation(stIdle, false, false, false, false)
	want("volume")
	situation(stListening, false, false, false, false)
	want("volume")
	situation(stResponding, false, false, false, false)
	want("volume")
	situation(stResponding, true, false, false, false)
	want("volume")
	// a notification gives way too (it does over alarms and turns)
	d.notifyLEDs("blue", 30, "solid")
	want("volume")
	d.clearLEDNotify()
	// what asks for a look stays
	situation(stIdle, false, true, false, false)
	want("muted")
	situation(stIdle, false, false, false, true)
	want("ringing")
	d.mu.Lock()
	d.hw.errorUntil = now.Add(time.Second)
	d.mu.Unlock()
	situation(stIdle, false, false, false, false)
	want("error")
	d.mu.Lock()
	d.hw.errorUntil = time.Time{}
	d.mu.Unlock()
	d.mu.Lock()
	d.stockAt = now.Add(-time.Second)
	d.mu.Unlock()
	want("stock")
	d.mu.Lock()
	d.stockAt = time.Time{}
	d.mu.Unlock()
	d.rescue = true
	want("error")
	d.rescue = false
	d.ledRing.sweepUntil = now.Add(time.Second)
	want("sweep")
	d.ledRing.sweepUntil = time.Time{}
	situation(stIdle, false, false, true, false)
	want("setup")
	situation(stIdle, false, false, false, false)
	d.mu.Lock()
	d.haSeen = time.Now().Add(-40 * time.Second)
	d.mu.Unlock()
	want("lost")
	d.mu.Lock()
	d.haSeen = time.Now()
	d.mu.Unlock()
	if s, _ := d.ringStateAt(now.Add(ringVolumeFor + time.Second)); s != ledIdle {
		t.Errorf("after the cue: %s, want idle", ledStateName(s))
	}
	// a preview was asked for: it stays
	d.mu.Lock()
	d.hw.previewState, d.hw.previewUntil = ledMuted, now.Add(time.Second)
	d.mu.Unlock()
	want("muted")
	d.mu.Lock()
	d.hw.previewUntil = time.Time{}
	d.mu.Unlock()
	// switched off: the state under it, as for any state
	d.cfg.Update(func(c *config.Config) { c.LEDs.HiddenStates = []string{"volume"} })
	situation(stListening, false, false, false, false)
	want("listening")
	situation(stIdle, false, false, false, false)
	want("idle")
	// and a preview of it anyway (it was asked for)
	d.previewLEDs(ledVolume)
	if s, _ := d.ringStateAt(time.Now()); s != ledVolume {
		t.Errorf("a preview of the switched-off cue: %s", ledStateName(s))
	}
}

// The clock's status LEDs do not know the cue: a volume change keeps nothing
// there, its LED state is as before, the cue is not previewable, and its
// chain never shows it even with the end set.
func TestRingVolumeClock(t *testing.T) {
	d, b, _, _ := heroDaemon(t, board.Luna)
	if s := d.ledState(); s != ledIdle {
		t.Fatalf("the clock before: %s", ledStateName(s))
	}
	d.setVolume(0.4)
	d.mu.Lock()
	until := d.hw.volumeUntil
	d.mu.Unlock()
	if !until.IsZero() {
		t.Errorf("a volume change set the ring's cue on the clock: %v", until)
	}
	if s := d.ledState(); s != ledIdle {
		t.Errorf("the clock after a volume change: %s", ledStateName(s))
	}
	if d.previewableLEDs(ledVolume) || d.previewableLEDs(ledLost) {
		t.Error("the clock previews a state of the ring")
	}
	if err := b.Action("led_preview", 12); err == nil {
		t.Error("the clock: led_preview 12 was taken, want refused")
	}
	// the end set by hand: the clock's chain does not read it
	d.mu.Lock()
	d.hw.volumeUntil = time.Now().Add(time.Second)
	d.mu.Unlock()
	if s, _ := d.ledStateAt(time.Now()); s != ledIdle {
		t.Errorf("the clock's LEDs with the cue's end set: %s, want idle", ledStateName(s))
	}
	d.mu.Lock()
	d.muted = true
	d.mu.Unlock()
	if s := d.ledState(); s != ledMuted {
		t.Errorf("the clock muted with the cue's end set: %s, want muted", ledStateName(s))
	}
	d.mu.Lock()
	d.muted = false
	d.st = stListening
	d.mu.Unlock()
	if s := d.ledState(); s != ledListening {
		t.Errorf("the clock listening with the cue's end set: %s, want listening", ledStateName(s))
	}
}
