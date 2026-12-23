package main

import (
	"fmt"
	"testing"
	"time"

	"github.com/ygelfand/go-esphome-device/api"

	esphome "github.com/ygelfand/go-esphome-device"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/display"
)

// The soonest running voice timer's time left (the face's small digits, and
// the front page's chips): none, one, two (the sooner wins), one whose time
// is up, a cancelled one, and the setting off (the status list stays).
func TestTimerLeft(t *testing.T) {
	d, _, _, _ := heroDaemon(t, board.Luna)
	now := time.Now()
	on := api.VoiceAssistantTimerEvent_VOICE_ASSISTANT_TIMER_STARTED
	up := api.VoiceAssistantTimerEvent_VOICE_ASSISTANT_TIMER_UPDATED
	off := api.VoiceAssistantTimerEvent_VOICE_ASSISTANT_TIMER_CANCELLED
	if left, ok := d.timerLeft(now); ok || left != 0 {
		t.Fatalf("no timer: %v %v", left, ok)
	}
	d.timerEvent(esphome.TimerEvent{Type: on, TimerID: "pasta", Name: "Pasta", TotalSeconds: 600, SecondsLeft: 600}, now.Add(-30*time.Second))
	if left, ok := d.timerLeft(now); !ok || left != 570*time.Second {
		t.Fatalf("one timer: %v %v", left, ok)
	}
	// a second, shorter one is the soonest
	d.timerEvent(esphome.TimerEvent{Type: up, TimerID: "tea", Name: "Tea", TotalSeconds: 120, SecondsLeft: 90}, now.Add(-30*time.Second))
	if left, ok := d.timerLeft(now); !ok || left != 60*time.Second {
		t.Fatalf("two timers, the sooner: %v %v", left, ok)
	}
	// the tea's time is up without another event: the pasta counts alone
	if left, ok := d.timerLeft(now.Add(61 * time.Second)); !ok || left != 509*time.Second {
		t.Fatalf("one over: %v %v", left, ok)
	}
	d.timerEvent(esphome.TimerEvent{Type: off, TimerID: "pasta"}, now)
	if left, ok := d.timerLeft(now); !ok || left != 60*time.Second {
		t.Fatalf("the pasta cancelled: %v %v", left, ok)
	}
	// the setting off: nothing for the face, the chips keep the list
	d.cfg.Apply(func(c *config.Config) { c.Display.TimerOnFace = false })
	if _, ok := d.timerLeft(now); ok {
		t.Fatal("the setting off still shows a timer")
	}
	if timers := d.timersStatus(now); len(timers) != 1 || timers[0]["id"] != "tea" {
		t.Errorf("the status list follows the face's setting: %v", timers)
	}
	d.cfg.Apply(func(c *config.Config) { c.Display.TimerOnFace = true })
	if _, ok := d.timerLeft(now); !ok {
		t.Fatal("the setting back on shows nothing")
	}
}

// What the small digits show while a voice timer runs: minutes rounded up as
// the sleep timer's (10 min -> 10, 61 s -> 2), the last minute in seconds
// (59 s -> 59), the voice timer over the sleep timer, nothing of it while
// something rings, and with the setting off (no timer) the sleep timer's
// minutes or the temperature.
func TestSmallCountdown(t *testing.T) {
	const min = time.Minute
	for _, c := range []struct {
		name         string
		timer, sleep time.Duration
		ringing      bool
		want         int
		secs, ok     bool
	}{
		{"10 min", 10 * min, 0, false, 10, false, true},
		{"10 min less a moment: still 10", 10*min - time.Second, 0, false, 10, false, true},
		{"61 s: two minutes rounded up", 61 * time.Second, 0, false, 2, false, true},
		{"60 s: the last minute counts seconds", 60 * time.Second, 0, false, 60, true, true},
		{"59 s: seconds", 59 * time.Second, 0, false, 59, true, true},
		{"a moment left: 1", 300 * time.Millisecond, 0, false, 1, true, true},
		{"199 min at most", 5 * time.Hour, 0, false, 199, false, true},
		{"over the sleep timer", 10 * min, 30 * min, false, 10, false, true},
		{"ringing: the sleep timer's minutes stay", 10 * min, 30 * min, true, 30, false, true},
		{"ringing without a sleep timer: nothing", 10 * min, 0, true, 0, false, false},
		{"no voice timer: the sleep timer's", 0, 30 * min, false, 30, false, true},
		{"none", 0, 0, false, 0, false, false},
	} {
		v, secs, ok := smallCountdown(c.timer, c.sleep, c.ringing)
		if v != c.want || secs != c.secs || ok != c.ok {
			t.Errorf("%s: %d secs=%v ok=%v, want %d %v %v", c.name, v, secs, ok, c.want, c.secs, c.ok)
		}
	}
}

// iconLit tells whether a named icon of the frame is on (every bit of its mask).
func iconLit(fr display.Frame, name string) bool {
	ic := display.Icons[name]
	return fr.B[ic.Grid]&ic.Mask == ic.Mask
}

// The frame the face draws (countdown, wired as run does): a voice timer's
// minutes over the temperature (the sign and unit icons off, the "1" LED from
// 100, the weather icon left alone), its seconds plain on the two digits, the
// temperature kept with the setting off, the sleep timer's minutes as before,
// and nothing while something rings.
func TestFaceTimerFrame(t *testing.T) {
	timer := func(left time.Duration, ok bool) func(time.Time) (time.Duration, bool) {
		return func(time.Time) (time.Duration, bool) { return left, ok }
	}
	sleep := func(left time.Duration) func() time.Duration {
		return func() time.Duration { return left }
	}
	weather := func() display.Frame {
		var fr display.Frame
		fr.Temperature(-3)
		fr.Set("celsius", true)
		fr.Set("sun", true)
		return fr
	}
	now := time.Now()

	// 10 minutes: "10" on the small digits, no sign, no unit; the weather icon stays
	fr := weather()
	(&face{timerLeft: timer(10*time.Minute, true)}).countdown(&fr, now, false, "off")
	if fr.B[0] != display.Glyph('1') || fr.B[1] != display.Glyph('0') || !iconLit(fr, "sun") || iconLit(fr, "minus") || iconLit(fr, "celsius") || iconLit(fr, "hundred") {
		t.Errorf("10 min: % x", fr.B)
	}
	// 105 minutes: the "1" LED and "05"
	fr = weather()
	(&face{timerLeft: timer(105*time.Minute, true)}).countdown(&fr, now, false, "off")
	if fr.B[0] != display.Glyph('0') || fr.B[1] != display.Glyph('5') || !iconLit(fr, "hundred") || iconLit(fr, "minus") || iconLit(fr, "celsius") {
		t.Errorf("105 min: % x", fr.B)
	}
	// the last minute: seconds, "59" on the two digits and no "1" LED
	fr = weather()
	(&face{timerLeft: timer(59*time.Second, true)}).countdown(&fr, now, false, "off")
	if fr.B[0] != display.Glyph('5') || fr.B[1] != display.Glyph('9') || iconLit(fr, "hundred") || iconLit(fr, "minus") || iconLit(fr, "celsius") || !iconLit(fr, "sun") {
		t.Errorf("59 s: % x", fr.B)
	}
	// a voice timer over the sleep timer
	fr = weather()
	(&face{timerLeft: timer(61*time.Second, true), sleepLeft: sleep(30 * time.Minute)}).countdown(&fr, now, false, "off")
	if fr.B[0] != 0 || fr.B[1] != display.Glyph('2') {
		t.Errorf("voice over sleep: % x", fr.B)
	}
	// the setting off (timerLeft says none): the sleep timer's minutes, as before
	fr = weather()
	(&face{timerLeft: timer(0, false), sleepLeft: sleep(30 * time.Minute)}).countdown(&fr, now, false, "off")
	if fr.B[0] != display.Glyph('3') || fr.B[1] != display.Glyph('0') || iconLit(fr, "minus") || iconLit(fr, "celsius") {
		t.Errorf("setting off, sleep timer: % x", fr.B)
	}
	// the setting off and no sleep timer: the temperature stays as it was
	fr = weather()
	(&face{timerLeft: timer(0, false), sleepLeft: sleep(0)}).countdown(&fr, now, false, "off")
	if fr.B[0] != display.Glyph('-') || fr.B[1] != display.Glyph('3') || !iconLit(fr, "celsius") {
		t.Errorf("setting off, temperature: % x", fr.B)
	}
	// a bare face (no funcs): nothing changes
	fr = weather()
	(&face{}).countdown(&fr, now, false, "off")
	if fr.B[0] != display.Glyph('-') || !iconLit(fr, "celsius") {
		t.Errorf("no funcs: % x", fr.B)
	}
	// ringing: nothing of the voice timer; the sleep timer's minutes stay
	fr = weather()
	(&face{timerLeft: timer(59*time.Second, true), sleepLeft: sleep(30 * time.Minute)}).countdown(&fr, now, true, "off")
	if fr.B[0] != display.Glyph('3') || fr.B[1] != display.Glyph('0') {
		t.Errorf("ringing: % x", fr.B)
	}
	fr = weather()
	(&face{timerLeft: timer(59*time.Second, true)}).countdown(&fr, now, true, "off")
	if fr.B[0] != display.Glyph('-') || fr.B[1] != display.Glyph('3') || !iconLit(fr, "celsius") {
		t.Errorf("ringing, no sleep timer: the temperature stays: % x", fr.B)
	}
}

// The sign that a timer's minutes count (display.timer_tick): the minus
// ticks with the second, the minutes go out a quarter second every 2 s, the
// weekday bar shrinks with the time left; none for the last minute's seconds
// or for the sleep timer, and nothing with "off".
func TestTimerTick(t *testing.T) {
	at := func(ms int64) time.Time { return time.UnixMilli(1_700_000_000_000 + ms) }
	draw := func(tick string, now time.Time, left, total time.Duration, sleep time.Duration) display.Frame {
		var fr display.Frame
		f := &face{timerLeft: func(time.Time) (time.Duration, bool) { return left, left > 0 },
			timerTotal: func(time.Time) time.Duration { return total },
			sleepLeft:  func() time.Duration { return sleep }}
		f.countdown(&fr, now, false, tick)
		return fr
	}
	// minus: on in the first half of the second, off in the second
	if fr := draw("minus", at(100), 5*time.Minute, 0, 0); !iconLit(fr, "minus") || iconLit(fr, "celsius") || fr.B[1] != display.Glyph('5') {
		t.Errorf("minus, first half: % x", fr.B)
	}
	if fr := draw("minus", at(600), 5*time.Minute, 0, 0); iconLit(fr, "minus") || fr.B[1] != display.Glyph('5') {
		t.Errorf("minus, second half: % x", fr.B)
	}
	// blink: dark for 250 ms of every 2 s, then the minutes
	if fr := draw("blink", at(2000+100), 105*time.Minute, 0, 0); fr.B[0] != 0 || fr.B[1] != 0 || iconLit(fr, "hundred") {
		t.Errorf("blink, dark phase: % x", fr.B)
	}
	if fr := draw("blink", at(2000+300), 105*time.Minute, 0, 0); fr.B[1] != display.Glyph('5') || !iconLit(fr, "hundred") {
		t.Errorf("blink, lit phase: % x", fr.B)
	}
	// bar: sevenths left, rounded up; at least one mark while it runs
	marks := func(fr display.Frame) (n int) {
		for i := 1; i <= 7; i++ {
			if iconLit(fr, fmt.Sprintf("W%d", i)) {
				n++
			}
		}
		return n
	}
	for _, c := range []struct {
		left, total time.Duration
		want        int
	}{{70 * time.Minute, 70 * time.Minute, 7}, {35 * time.Minute, 70 * time.Minute, 4}, {11 * time.Minute, 70 * time.Minute, 2}, {2 * time.Minute, 70 * time.Minute, 1}, {5 * time.Minute, 0, 0}} {
		if n := marks(draw("bar", at(0), c.left, c.total, 0)); n != c.want {
			t.Errorf("bar %v of %v: %d marks, want %d", c.left, c.total, n, c.want)
		}
	}
	// no sign: "off", the last minute's seconds, the sleep timer
	if fr := draw("off", at(100), 5*time.Minute, 0, 0); iconLit(fr, "minus") {
		t.Error("off: the minus is lit")
	}
	if fr := draw("minus", at(100), 30*time.Second, 0, 0); iconLit(fr, "minus") {
		t.Error("the last minute's seconds got the minus")
	}
	if fr := draw("minus", at(100), 0, 0, 30*time.Minute); iconLit(fr, "minus") {
		t.Error("the sleep timer got the minus")
	}
}
