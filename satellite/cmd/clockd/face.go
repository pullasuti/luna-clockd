package main

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/display"
	"lenovo-satellite/internal/hw"
	"lenovo-satellite/internal/is31"
)

// face drives the LED clock face: time, colon, weekday, status icons and
// short overlays (e.g. the volume level). On a device without a display (the
// Echo Dot 2) the loop never starts; the setters below stay harmless, and the
// web UI hides what needs a face (state "none").
type face struct {
	log *slog.Logger
	cfg *config.Store
	tk  *timeKeeper
	wx  *weather
	amb *ambient
	nt  *nightCtl
	// kind is the device: on a headless one (the Echo Dot 2) run returns at
	// once and never opens the display; on the Smart Clock with Alexa it
	// drives the face through the LED chip the daemon opened (chip), which it
	// shares with the status LEDs
	kind board.Kind
	// chip is the Smart Clock with Alexa's LED chip (is31.Chip; nil on the
	// other boards, and when it did not open: then the face stays off)
	chip *is31.Chip
	// mood reports what the assistant is doing (moodNone, moodListening, ...).
	mood func() int
	eyes *eyes
	// haDown reports whether Home Assistant has been unreachable for a while.
	haDown func() bool
	// sleepLeft: the sleep timer's time left (0 = none): minutes on the small digits
	sleepLeft func() time.Duration
	// timerLeft: the soonest voice timer's time left at now (ok = false: none,
	// the setting off), shown on the small digits before the sleep timer's
	// (smallCountdown)
	timerLeft func(now time.Time) (time.Duration, bool)
	// timerTotal: that timer's full length, for the weekday bar (timer_tick "bar")
	timerTotal  func(now time.Time) time.Duration
	lastLostMsg time.Time
	tick        atomic.Int64 // last loop pass (unix ns): the update health check
	running     atomic.Bool  // the loop is going (the display is open)

	mu           sync.Mutex
	overlay      string
	overlayUntil time.Time
	overlayBlink bool   // the overlay blinks (identify.go) while it lasts
	code         string // web login code, shown above everything else
	brightness   int    // current display brightness (1..16)
	wakeUntil    time.Time
	blank        bool // display switched off for the night
	muted        bool
	ringing      bool
	alarmSet     bool       // an alarm is on (or snoozed): the alarm icon stays lit
	av           *alarmView // setting or browsing alarms on the clock (alarmset.go)
	testUntil    time.Time  // every segment lit at full brightness (photographing the overlay)
	teaserStart  time.Time  // a teaser runs (teaser.go)
	teaserSeed   uint64
	teaserV      teaserTiming
	teaserB      teaserBoard   // the board's word and mask for it
	anim         digitAnim     // the digit-change animation (digitanim.go)
	shown        display.Frame // last frame sent to the chips, for the web UI picture
	shownAt      time.Time
	queue        []*message
	cur          *message
}

// message is a text scrolled across the big digits.
type message struct {
	text    string
	strip   []byte
	repeats int
	start   time.Time
}

const maxQueued = 10

// faceTick is the face loop's period: one frame every 40 ms (25 a second).
const faceTick = 40 * time.Millisecond

// clockText is the time as the big digits show it: 24-hour, or 12-hour with
// a space before a single hour (digitanim.go's preview shows a minute before
// the same way).
func clockText(now time.Time, h24 bool) string {
	h := now.Hour()
	if h24 {
		return fmt.Sprintf("%02d%02d", h, now.Minute())
	}
	if h = h % 12; h == 0 {
		h = 12
	}
	return fmt.Sprintf("%2d%02d", h, now.Minute())
}

// showText queues a scrolling message (repeats >= 1).
func (f *face) showText(text string, repeats int) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	repeats = max(1, min(repeats, 20))
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.queue) >= maxQueued {
		f.queue = f.queue[1:]
	}
	f.queue = append(f.queue, &message{text: text, strip: display.Strip(text), repeats: repeats})
	f.log.Info("display message queued", "text", text, "repeats", repeats, "queued", len(f.queue))
}

// textIdle: no message is showing or queued.
func (f *face) textIdle() bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.cur == nil && len(f.queue) == 0
}

// clearText drops the current and queued messages.
func (f *face) clearText() {
	f.mu.Lock()
	f.queue, f.cur = nil, nil
	f.mu.Unlock()
}

// scrollWindow returns the current message view, advancing the queue.
func (f *face) scrollWindow(step time.Duration) ([4]byte, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for {
		if f.cur == nil {
			if len(f.queue) == 0 {
				return [4]byte{}, false
			}
			f.cur, f.queue = f.queue[0], f.queue[1:]
			f.cur.start = time.Now()
		}
		n := int(time.Since(f.cur.start) / step)
		steps := display.ScrollSteps(f.cur.strip)
		if n/steps < f.cur.repeats {
			return display.Window(f.cur.strip, n%steps), true
		}
		f.cur = nil
	}
}

// flash shows text on the big digits for d, then returns to the clock.
func (f *face) flash(text string, d time.Duration) {
	f.mu.Lock()
	f.overlay, f.overlayUntil, f.overlayBlink = text, time.Now().Add(d), false
	f.mu.Unlock()
}

// flashBlink is flash with the text blinking (half a second on, half off):
// identify's "HI" (identify.go). Like any overlay it shows over a face that
// is off for the night (run never blanks under an overlay), so it wakes the
// face by itself.
func (f *face) flashBlink(text string, d time.Duration) {
	f.mu.Lock()
	f.overlay, f.overlayUntil, f.overlayBlink = text, time.Now().Add(d), true
	f.mu.Unlock()
}

// overlayShown is what the big digits draw for an overlay this frame: the
// text, or blank digits in the off half of a blinking one.
func overlayShown(overlay string, blink, blinkOn bool) string {
	if overlay != "" && blink && !blinkOn {
		return "    "
	}
	return overlay
}

// wake shows the face for a while when it is off for the night.
func (f *face) wake(d time.Duration) {
	f.mu.Lock()
	f.wakeUntil = time.Now().Add(d)
	f.mu.Unlock()
}

// setCode shows a web login code ("" clears it).
func (f *face) setCode(code string) {
	f.mu.Lock()
	f.code = code
	f.mu.Unlock()
}

func (f *face) setMuted(m bool) {
	f.mu.Lock()
	f.muted = m
	f.mu.Unlock()
}

func (f *face) setAlarmSet(on bool) {
	f.mu.Lock()
	f.alarmSet = on
	f.mu.Unlock()
}

// alarmView is what the face shows while alarms are browsed or set on the
// clock: the big digits (blink marks the part being changed), the days on the
// weekday marks, AM/PM and the alarm icon.
type alarmView struct {
	big       string
	blink     [4]bool
	colon     bool
	days      []int // weekday marks (0 = Sunday)
	daysBlink bool
	am, pm    bool
	ampmBlink bool
	alarmIcon bool
}

// setAlarmView shows v instead of the time (nil returns to the clock).
func (f *face) setAlarmView(v *alarmView) {
	f.mu.Lock()
	f.av = v
	f.mu.Unlock()
}

func (f *face) setRinging(r bool) {
	f.mu.Lock()
	f.ringing = r
	f.mu.Unlock()
}

// testPattern lights every segment of both chips at full brightness for d
// (0 ends it): for photographing the face with all symbols visible.
func (f *face) testPattern(d time.Duration) {
	f.mu.Lock()
	f.testUntil = time.Now().Add(min(d, 10*time.Minute))
	f.mu.Unlock()
}

// snapshot returns what the display shows now; ok is false when the face is
// not running (display disabled or unavailable, or none on this device).
func (f *face) snapshot() (fr display.Frame, brightness int, ok bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.shown, f.brightness, time.Since(f.shownAt) < 2*time.Second
}

// The face loop's states, for the web UI (status key "face").
const (
	faceOff  = "off"  // not running: the display is off in the settings, or none was found
	faceNone = "none" // this device has no display (the Echo Dot 2)
	faceOK   = "ok"   // running
)

// state is how the face loop is doing: "ok" while it runs, "none" on a device
// without a display, "off" otherwise.
func (f *face) state() string {
	switch {
	case f.running.Load():
		return faceOK
	case f.kind.Headless():
		return faceNone
	}
	return faceOff
}

// irisMuteLightHW writes the brightness of the Smart Clock with Alexa's mute
// symbol; a variable for the tests.
var irisMuteLightHW = hw.SetIrisMuteLight

// muteLight keeps that symbol as bright as the face: the stock software gives
// both the same value. A write that fails is logged once.
func (f *face) muteLight() func(pwm byte) {
	failed := false
	return func(pwm byte) {
		if err := irisMuteLightHW(pwm); err != nil && !failed {
			failed = true
			f.log.Warn("mute symbol brightness", "err", err)
		}
	}
}

// run is the face loop, until ctx ends. On a headless device (the Echo Dots)
// it returns at once: there is no display, and whatever sits on the UARTs the
// clock's TM1652 chips use must not get their frames. The log line names the
// product (board.Kind.Product): "the Echo Dot 3 has no display" there. The
// Smart Clock with Alexa has a face on an IS31FL3279 behind its LED class,
// driven through the same frames (display.Matrix) by the chip the daemon
// opened; without it the loop returns like a clock whose display is missing,
// and the page shows the face as off.
func (f *face) run(ctx context.Context) {
	if f.kind.Headless() {
		f.log.Info("clock face: none on this device (the "+f.kind.Product()+" has no display)", "board", f.kind)
		return
	}
	if !f.cfg.Get().Display.Enabled {
		return
	}
	var disp display.Face
	if f.kind == board.Iris {
		m, err := display.OpenMatrix(f.chip)
		if err != nil {
			f.log.Warn("display unavailable (the LED chip did not open)", "board", f.kind)
			return
		}
		m.OnLevel = f.muteLight()
		disp = m
	} else {
		d, err := display.Open()
		if err != nil {
			f.log.Warn("display unavailable (is lenovo_alarm still running?)", "err", err)
			return
		}
		disp = d
	}
	defer disp.Close()
	f.running.Store(true)
	defer f.running.Store(false)
	f.log.Info("clock face running")
	// the startup teaser: the original first one, unless the night schedule
	// has the display off (a glitch show would light a dark bedroom). The
	// schedule is asked directly: nightCtl's state isn't set before its first
	// tick, and the light sensor has no reading yet, so "off when dark" skips too.
	if c := f.cfg.Get(); c.Display.StartupAnimation {
		skip := false
		if f.nt != nil && f.nt.scheduled(c.Night) {
			skip = c.Night.Display == "off" || c.Night.Display == "off_dark"
		}
		if !skip {
			f.playTeaser(teaserFirst)
			f.log.Info("startup teaser")
		}
	}

	brightness := -1
	var lastStep time.Time
	// the night's start and end fade the face over Night.FadeMinutes, at the
	// same pace as the night light: one brightness step every nightStep
	nightWas, nightSeen := false, false
	var nightFadeUntil time.Time
	var nightStep time.Duration
	// closing animation: when a short message ends, its letters drop out
	// left to right before the time returns
	const closeStep = 200 * time.Millisecond
	var lastOverlay [4]byte
	var hadOverlay bool
	var closeStart time.Time
	t := time.NewTicker(faceTick)
	defer t.Stop()
	for {
		f.tick.Store(time.Now().UnixNano())
		c := f.cfg.Get().Display
		lvl, haveLvl := 0.0, false
		if f.amb != nil {
			lvl, haveLvl = f.amb.Level()
		}
		// follow: the brightness for the room's light between lo and hi, with
		// hysteresis (stay put unless the ideal level is clearly different)
		follow := func(lo, hi int) int {
			cont := autoBrightness(lvl, lo, hi)
			if brightness < 0 || math.Abs(cont-float64(brightness)) > 0.7 {
				return int(math.Round(cont))
			}
			return brightness
		}
		target, fade := c.Brightness, c.AutoBrightness
		if c.AutoBrightness && haveLvl {
			target = follow(c.BrightnessMin, c.Brightness)
		}
		// night: the night brightness (also above the day's; with DimFollow the
		// most it gets, dimmer in a darker room) or the face off
		blank := false
		if f.nt != nil {
			active, dark := f.nt.State()
			if nightSeen && active != nightWas {
				nightFadeUntil = time.Now().Add(time.Duration(f.cfg.Get().Night.FadeMinutes) * time.Minute)
				nightStep = 0 // set once the new target is known (below)
			}
			nightWas, nightSeen = active, true
			if active {
				n := f.cfg.Get().Night
				switch n.Display {
				case "dim":
					target = n.DisplayBrightness
					if n.DimFollow && haveLvl {
						target, fade = follow(min(c.BrightnessMin, n.DisplayBrightness), n.DisplayBrightness), true
					}
				case "off":
					blank = true
				case "off_dark":
					blank = dark
				}
			}
		}
		f.mu.Lock()
		if time.Now().Before(f.wakeUntil) || f.code != "" || f.av != nil || len(f.queue) > 0 || f.cur != nil || time.Now().Before(f.overlayUntil) || !f.teaserStart.IsZero() {
			blank = false
		}
		f.blank = blank
		f.mu.Unlock()
		if target != brightness {
			switch {
			case brightness >= 0 && time.Now().Before(nightFadeUntil):
				// the night fade: steps spread evenly over what is left of it
				if nightStep == 0 {
					nightStep = time.Until(nightFadeUntil) / time.Duration(max(1, abs(target-brightness)))
				}
				if time.Since(lastStep) >= nightStep {
					if target > brightness {
						brightness++
					} else {
						brightness--
					}
					lastStep = time.Now()
				}
			case brightness < 0 || !fade:
				brightness = target // first frame / manual change: at once
			case time.Since(lastStep) >= 150*time.Millisecond:
				// auto: fade one step at a time
				if target > brightness {
					brightness++
				} else {
					brightness--
				}
				lastStep = time.Now()
			}
			disp.SetBrightness(brightness)
			f.mu.Lock()
			f.brightness = brightness
			f.mu.Unlock()
		}
		now := f.tk.Now()
		f.mu.Lock()
		overlay, blink := "", false
		if time.Now().Before(f.overlayUntil) {
			overlay, blink = f.overlay, f.overlayBlink
		}
		if f.code != "" {
			overlay, blink = f.code, false
		}
		muted, ringing, alarmSet, av := f.muted, f.ringing, f.alarmSet, f.av
		f.mu.Unlock()

		var fr display.Frame
		// plain: the big digits show nothing but the time (the digit
		// change, digitanim.go, may play over that and nothing else)
		plain := false
		blinkOn := now.Nanosecond() < 500_000_000
		// a blinking overlay is off half the time (identify): blank digits,
		// while the overlay stays on (no eyes, no scrolling under it)
		big := overlayShown(overlay, blink, blinkOn)
		if overlay != "" {
			var tmp display.Frame
			tmp.Big(overlay)
			copy(lastOverlay[:], tmp.A[:4])
			hadOverlay = true
		} else if hadOverlay {
			hadOverlay = false
			closeStart = time.Now()
		}
		closing := overlay == "" && !closeStart.IsZero() && time.Since(closeStart) < 4*closeStep
		var eyeG [4]byte
		eyesOn, mouth := false, false
		if c.Eyes && overlay == "" && f.mood != nil && f.eyes != nil {
			eyeG, mouth, eyesOn = f.eyes.frame(f.mood(), time.Now())
		}
		if av != nil && overlay == "" {
			fr.Big(av.big)
			for i, b := range av.blink {
				if b && !blinkOn {
					fr.A[i] = 0
				}
			}
			fr.Set("colon", av.colon)
		} else if eyesOn {
			fr.SetBig(eyeG)
			fr.Set("colon", mouth)
		} else if closing {
			g := lastOverlay
			for i := 0; i <= int(time.Since(closeStart)/closeStep) && i < 4; i++ {
				g[i] = 0
			}
			fr.SetBig(g)
		} else if win, ok := f.scrollWindow(time.Duration(c.ScrollMs) * time.Millisecond); ok && overlay == "" {
			fr.SetBig(win)
		} else if overlay != "" {
			fr.Big(big)
		} else {
			fr.Big(clockText(now, c.Clock24h))
			if !c.Clock24h {
				fr.Set("am", now.Hour() < 12)
				fr.Set("pm", now.Hour() >= 12)
			}
			fr.Set("colon", !c.ColonBlink || blinkOn)
			plain = f.tk == nil || f.tk.ok(now) // not while "time not set" blinks
			if f.tk != nil && !f.tk.ok(now) && !blinkOn {
				// the classic "time not set" blink (after a power cut, until
				// a sync or a time set by hand; the time shown is approximate)
				fr.Big("    ")
				fr.Set("colon", false)
				fr.Set("am", false)
				fr.Set("pm", false)
			}
		}
		fr.Weekday(now.Weekday())
		fr.Set("mute", muted)
		fr.Set("alarm", ringing && blinkOn || !ringing && alarmSet)
		if av != nil {
			for i := 0; i < 7; i++ {
				fr.Set(fmt.Sprintf("W%d", i+1), false)
			}
			if !av.daysBlink || blinkOn {
				for _, d := range av.days {
					fr.Set(fmt.Sprintf("W%d", d+1), true)
				}
			}
			show := !av.ampmBlink || blinkOn
			fr.Set("am", av.am && show)
			fr.Set("pm", av.pm && show)
			fr.Set("alarm", av.alarmIcon)
		}
		if f.wx != nil {
			wv, in := f.wx.view(), f.wx.indoors()
			night := false
			if f.nt != nil {
				night, _ = f.nt.State()
			}
			for _, ic := range wv.Icons { // the weather's, whichever side the digits show
				fr.Set(ic, true)
			}
			if showIndoors(c.Indoor, wv, in, night, now) {
				putSmall(&fr, in)
				fr.Set("house", true)
			} else {
				putSmall(&fr, wv)
			}
		}
		if f.haDown != nil && f.haDown() {
			switch c.HALostHint {
			case "icon":
				fr.Set("warning", true)
			case "icon_blink":
				fr.Set("warning", blinkOn)
			case "small":
				fr.Set("minus", false)
				fr.Set("hundred", false)
				fr.Set("celsius", false)
				fr.Set("fahrenheit", false)
				fr.Small("--")
				fr.NoHumidity()
				fr.Set("house", false)
			case "message":
				if time.Since(f.lastLostMsg) > time.Minute {
					f.lastLostMsg = time.Now()
					f.showText("no home assistant", 1)
				}
			}
		}
		f.countdown(&fr, now, ringing, c.TimerTick)
		if blank {
			fr = display.Frame{}
		}
		f.mu.Lock()
		testing := time.Now().Before(f.testUntil)
		if !f.teaserStart.IsZero() {
			if out, ok := teaserFrame(fr, time.Since(f.teaserStart), f.teaserSeed, f.teaserV, f.teaserB); ok {
				fr = out
			} else {
				f.teaserStart = time.Time{}
			}
		}
		fr = f.animPass(fr, now, plain && !blank && !testing && f.teaserStart.IsZero())
		f.mu.Unlock()
		if testing {
			for i := range fr.A {
				fr.A[i], fr.B[i] = 0x7f, 0x7f // grids 4-5 of chip A too, in case something hides there
			}
			if brightness != 16 {
				disp.SetBrightness(16)
				brightness = 16 // the normal logic fades back afterwards
			}
		}
		disp.Show(fr)
		f.mu.Lock()
		f.shown, f.shownAt = fr, time.Now()
		f.mu.Unlock()

		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// lastTick is when the face loop last ran (zero: not running).
func (f *face) lastTick() time.Time {
	if n := f.tick.Load(); n != 0 {
		return time.Unix(0, n)
	}
	return time.Time{}
}

// countdown shows a timer's time left on the small digits of fr, over the
// temperature and the HA hint: a voice timer's (the soonest; the setting off
// or none running: none), else the sleep timer's (smallCountdown). One face
// pass; no state of its own.
func (f *face) countdown(fr *display.Frame, now time.Time, ringing bool, tick string) {
	var timer, sleep time.Duration
	if f.timerLeft != nil {
		timer, _ = f.timerLeft(now)
	}
	if f.sleepLeft != nil {
		sleep = f.sleepLeft()
	}
	if v, secs, ok := smallCountdown(timer, sleep, ringing); ok {
		putCountdown(fr, v, secs)
		// a voice timer's minute count: a sign that it runs (its seconds move
		// by themselves; the sleep timer keeps its plain minutes)
		if timer > 0 && !ringing && !secs {
			var total time.Duration
			if tick == "bar" && f.timerTotal != nil {
				total = f.timerTotal(now)
			}
			timerTick(fr, tick, now, timer, total)
		}
	}
}

// timerTick draws display.timer_tick's sign that a timer's minutes are
// counting: "minus" lights the sign in front of the minutes for the first
// half of every second (no unit is lit, so it never reads as a temperature
// below zero), "blink" puts the minutes out for a quarter of a second every
// 2 s, "bar" lights as many of the seven weekday marks as sevenths of the
// timer are left (rounded up: the last one goes out at the end; needs the
// timer's length, total), "off" (or anything else) nothing.
func timerTick(fr *display.Frame, tick string, now time.Time, left, total time.Duration) {
	switch tick {
	case "minus":
		fr.Set("minus", now.Nanosecond() < 500_000_000)
	case "blink":
		if now.UnixMilli()%2000 < 250 {
			fr.Small("  ")
			fr.Set("hundred", false)
		}
	case "bar":
		if total <= 0 {
			return
		}
		n := min(7, max(1, int((7*left+total-1)/total)))
		for i := 1; i <= 7; i++ {
			fr.Set(fmt.Sprintf("W%d", i), i <= n)
		}
	}
}

// smallCountdown is what the small digits show in place of the temperature (and
// over the HA hint): a voice timer's time left while one runs (timer > 0, the
// setting on: daemon.timerLeft), else the sleep timer's (sleep > 0); none: ok
// is false and the frame keeps what it had. Minutes rounded up, 1..199 with the
// "1" LED, no unit, as the sleep timer has always shown; a voice timer's last
// minute counts seconds instead (secs: 60..1 on the two digits). The face has
// no segment that says "seconds" (its icons are the sign, the "1", the units
// and the weather's), so the counting tells: a number that changes every
// second is no minute count. Nothing of a voice timer while something rings:
// the ringing view owns the face (the alarm icon blinks); the sleep timer's
// minutes stay as they were.
func smallCountdown(timer, sleep time.Duration, ringing bool) (value int, secs, ok bool) {
	if timer > 0 && !ringing {
		if s := int64((timer + time.Second - 1) / time.Second); s <= 60 {
			return int(s), true, true
		}
		return minutesUp(timer), false, true
	}
	if sleep > 0 {
		return minutesUp(sleep), false, true
	}
	return 0, false, false
}

// minutesUp is a time left in minutes rounded up, 1..199 (the "1" LED carries
// the hundred).
func minutesUp(left time.Duration) int {
	return min(int((left+time.Minute-1)/time.Minute), 199)
}

// putSmall writes a temperature and a humidity on the small digits.
func putSmall(fr *display.Frame, v weatherView) {
	if v.Valid {
		fr.Temperature(v.Temp)
		fr.Set("celsius", v.Unit == "C")
		fr.Set("fahrenheit", v.Unit == "F")
	}
	if v.HasHumid {
		fr.Humidity(v.Humid)
	}
}

// putCountdown shows value on the small digits in place of the temperature,
// the sign and unit icons off: minutes as Temperature writes them (1..199 with
// the "1" LED), seconds plain on the two digits.
func putCountdown(fr *display.Frame, value int, secs bool) {
	fr.Set("minus", false)
	fr.Set("celsius", false)
	fr.Set("fahrenheit", false)
	if fr.A[5] == 0 { // no humidity beside it: nothing of the indoors is left to mark
		fr.Set("house", false)
	}
	if secs {
		fr.Set("hundred", false)
		fr.Small(fmt.Sprintf("%2d", value))
		return
	}
	fr.Temperature(value)
}

func abs(x int) int {
	if x < 0 {
		return -x
	}
	return x
}
