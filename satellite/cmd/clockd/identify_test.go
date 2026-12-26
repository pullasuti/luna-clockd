package main

import (
	"bytes"
	"io"
	"log/slog"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/display"
)

// The action's value: 0 (and a value the page did not send) is 5 s, more
// than 10 is 10, fractions count, a negative one or NaN is refused.
func TestIdentifyFor(t *testing.T) {
	for _, c := range []struct {
		v    float64
		want time.Duration
		err  bool
	}{
		{0, 5 * time.Second, false}, {3, 3 * time.Second, false}, {10, 10 * time.Second, false}, {99, 10 * time.Second, false},
		{2.5, 2500 * time.Millisecond, false}, {-1, 0, true}, {nan(), 0, true},
	} {
		got, err := identifyFor(c.v)
		if c.err {
			if err == nil {
				t.Errorf("identifyFor(%v) = %v, want refused", c.v, got)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("identifyFor(%v) = %v, %v; want %v", c.v, got, err, c.want)
		}
	}
}

func nan() float64 {
	var f float64
	return f / f
}

// about: t is when a duration d started about now ends (within a second).
func about(t time.Time, d time.Duration) bool {
	now := time.Now()
	return t.After(now.Add(d-time.Second)) && !t.After(now.Add(d+time.Second))
}

// faceState is what the face was told, under its lock.
func faceState(f *face) (overlay string, until, wake time.Time, blink bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.overlay, f.overlayUntil, f.wakeUntil, f.overlayBlink
}

// ledPreview is the status LEDs' preview as set, under the daemon's lock.
func ledPreview(d *daemon) (state int, until time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.hw.previewState, d.hw.previewUntil
}

// On the clock identify wakes the face with a blinking "HI" for the time
// and sets the status LEDs to the moving thinking state for as long, and
// logs one line with the seconds; a second identify restarts the time; a
// refused value changes nothing.
func TestIdentifyOnTheClock(t *testing.T) {
	d := statusDaemon(t, board.Luna)
	var buf bytes.Buffer
	d.log = slog.New(slog.NewTextHandler(&buf, nil))
	d.identifyHW = func(int) error { return nil } // the night light blink: TestIdentifyNightLight
	t.Cleanup(func() { d.identifyGen.Add(1) })    // ends the blink goroutines
	b := &webBackend{d: d}
	if err := b.Action("identify", 0); err != nil {
		t.Fatal(err)
	}
	text, until, wake, blink := faceState(d.face)
	if text != identifyText || !blink {
		t.Errorf("the face shows %q blinking = %v", text, blink)
	}
	if !about(until, 5*time.Second) {
		t.Errorf("the overlay ends at %v, want 5 s from the call", until)
	}
	if state, leds := ledPreview(d); state != ledThinking || !about(leds, 5*time.Second) {
		t.Errorf("the LEDs show %s until %v, want thinking for 5 s", ledStateName(state), leds)
	}
	if !strings.Contains(buf.String(), "msg=identify seconds=5") || strings.Count(buf.String(), "msg=") != 1 {
		t.Errorf("one identify log line with the seconds, got %q", buf.String())
	}
	// the overlay alone keeps a face that is off for the night on (face.go
	// run blanks nothing under an overlay): identify needs no wake of its own
	if !wake.IsZero() {
		t.Error("identify set a separate wake time")
	}

	time.Sleep(20 * time.Millisecond)
	if err := b.Action("identify", 99); err != nil {
		t.Fatal(err)
	}
	text2, until2, _, _ := faceState(d.face)
	state2, leds2 := ledPreview(d)
	if text2 != identifyText || !until2.After(until) || !about(until2, 10*time.Second) {
		t.Errorf("a second identify restarts the time: %q until %v (was %v)", text2, until2, until)
	}
	if state2 != ledThinking || !about(leds2, 10*time.Second) {
		t.Errorf("the LEDs follow: %s until %v", ledStateName(state2), leds2)
	}
	// a plain flash after it does not blink
	d.face.flash("10", time.Second)
	if _, _, _, blink := faceState(d.face); blink {
		t.Error("a plain flash after identify still blinks")
	}
	// refused values change nothing
	d.face.flash("", 0)
	d.mu.Lock()
	d.hw.previewUntil = time.Time{}
	d.mu.Unlock()
	for _, v := range []float64{-1, nan()} {
		if err := b.Action("identify", v); err == nil {
			t.Errorf("identify %v was taken", v)
		}
	}
	if _, until, _, _ := faceState(d.face); time.Now().Before(until) {
		t.Error("a refused identify touched the face")
	}
	if _, until := ledPreview(d); time.Now().Before(until) {
		t.Error("a refused identify touched the LEDs")
	}
}

// The Echo Dots have no face: identify touches only the ring, with its
// start-up sweep for the time, and the preview lasts as long (not the web
// UI's 3 s).
func TestIdentifyOnTheDots(t *testing.T) {
	for _, k := range []board.Kind{board.Biscuit, board.Donut} {
		t.Run(k.Product(), func(t *testing.T) { identifyOnDot(t, k) })
	}
}

func identifyOnDot(t *testing.T, k board.Kind) {
	d := statusDaemon(t, k)
	var buf bytes.Buffer
	d.log = slog.New(slog.NewTextHandler(&buf, nil))
	b := &webBackend{d: d}
	if err := b.Action("identify", 4); err != nil {
		t.Fatal(err)
	}
	text, until, wake, blink := faceState(d.face)
	if text != "" || !until.IsZero() || !wake.IsZero() || blink {
		t.Errorf("the Dot's face was told something: %q until %v wake %v blink %v", text, until, wake, blink)
	}
	state, leds := ledPreview(d)
	if state != ledSweep || !about(leds, 4*time.Second) {
		t.Errorf("the ring shows %s until %v, want the sweep for 4 s", ledStateName(state), leds)
	}
	if s, u := d.ringStateAt(time.Now()); s != ledSweep || !u.Equal(leds) {
		t.Errorf("the ring's state is %s until %v, want sweep until %v", ledStateName(s), u, leds)
	}
	if !d.ringMoves(ledSweep) {
		t.Error("the sweep does not move")
	}
	if !strings.Contains(buf.String(), "msg=identify seconds=4") {
		t.Errorf("the log line: %q", buf.String())
	}
}

// The blinking overlay's frame: the text while on, blank digits while off;
// a plain overlay is never blanked, and "HI" is in the 7-segment font.
func TestOverlayShown(t *testing.T) {
	for _, c := range []struct {
		overlay string
		blink   bool
		on      bool
		want    string
	}{
		{"HI", true, true, "HI"}, {"HI", true, false, "    "}, {"100", false, false, "100"}, {"", true, false, ""},
	} {
		if got := overlayShown(c.overlay, c.blink, c.on); got != c.want {
			t.Errorf("overlayShown(%q, blink %v, on %v) = %q, want %q", c.overlay, c.blink, c.on, got, c.want)
		}
	}
	for _, r := range identifyText {
		if r != ' ' && display.Glyph(r) == 0 {
			t.Errorf("identify text %q: %q is not in the font", identifyText, r)
		}
	}
	var fr display.Frame
	fr.Big(overlayShown(identifyText, true, true))
	if fr != (display.Frame{A: [6]byte{0, display.Glyph('H'), display.Glyph('I'), 0}}) {
		t.Errorf("the frame (HI centred on the big digits): %+v", fr)
	}
}

// The night light blinks for the identify time and then gets the level it
// should have back (off here); a newer identify takes the blink over and
// the old one writes nothing more.
func TestIdentifyNightLight(t *testing.T) {
	d := statusDaemon(t, board.Luna)
	d.log = slog.New(slog.NewTextHandler(io.Discard, nil))
	var mu sync.Mutex
	var got []int
	d.identifyHW = func(l int) error { mu.Lock(); got = append(got, l); mu.Unlock(); return nil }
	done := make(chan struct{})
	go func() { d.identifyNightLight(d.identifyGen.Add(1), 1200*time.Millisecond); close(done) }()
	<-done
	mu.Lock()
	want := []int{identifyGlow, 0, identifyGlow, 0}
	if !slices.Equal(got, want) {
		t.Errorf("writes %v, want %v (on, off, on, then back to off)", got, want)
	}
	got = nil
	mu.Unlock()

	old := d.identifyGen.Add(1)
	go d.identifyNightLight(old, time.Second)
	time.Sleep(100 * time.Millisecond)
	d.identifyGen.Add(1) // a newer identify
	time.Sleep(600 * time.Millisecond)
	mu.Lock()
	defer mu.Unlock()
	if len(got) != 1 {
		t.Errorf("writes after a newer identify took over: %v, want only the first", got)
	}
}

// The night light blinks against how it stands: off -> identifyGlow and back
// to off, lit -> off and back to its own level.
func TestIdentifyBlinkLevel(t *testing.T) {
	for _, c := range []struct {
		level int
		on    bool
		want  int
	}{{0, true, identifyGlow}, {0, false, 0}, {120, true, 0}, {120, false, 120}, {1, true, 0}, {1, false, 1}} {
		if got := identifyBlinkLevel(c.level, c.on); got != c.want {
			t.Errorf("identifyBlinkLevel(%d, %v) = %d, want %d", c.level, c.on, got, c.want)
		}
	}
}
