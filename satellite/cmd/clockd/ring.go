package main

import (
	"context"
	"log/slog"
	"math"
	"sync"
	"time"

	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/hw"
)

// The Echo Dot 2's ring: twelve RGB segments where the clock has four status
// LEDs. It shows the same states in the same order (ledState), with the
// LEDs settings' colours, Brightness and Animate, and shapes of its own:
//
//	idle		 off (Home Assistant's "Status LEDs" colour, if it set one)
//	listening	 the whole ring breathes (the clock's pulse, 2 s)
//	thinking	 in the setting's style (leds.think_style): one soft comet
//		 going round, 2 s a turn, or a scanner, a block of two
//		 segments sweeping to and fro over the top arc
//	speaking	 the answer's loudness, from the same levels the clock's four
//		 LEDs get (speakLevels), in the LEDs setting's style
//		 (leds.speak_style), every segment fully on or off at
//		 leds.speak_peak: "steps" from two opposite points, "dots",
//		 "voicebox" two columns, "column" one over the whole ring
//	muted		 dim red (the LEDs colour if one is set)
//	alarm ringing	 blinks 0.5 s on / 0.5 s off, as the clock; eased here
//	error		 two soft red pulses in the flash's second (leds.error)
//	setup hotspot	 blue, breathing (a state of the Dot's own; leds.setup)
//	HA unreachable	 a white swell every 5 s while the face's lost hint is on (the Dot's own; leds.lost)
//	notify (led_notify)	 the clock's frame on four arcs
//	start-up	 one comet round the ring (display.startup_animation), then off
//	volume		 the speaker's volume as a gauge: an arc clockwise from the top,
//				 as long as the volume (0 %: one dim segment; 100 %: the whole
//				 ring), for ringVolumeFor after the last change of the volume
//				 (setVolume: the Dot's buttons, the page's keys and slider, Home
//				 Assistant), in its own colour (leds.volume)
//
// What stays visible over the volume cue, in the ring's order: a preview, the
// back-to-stock hold, an error flash, a ringing timer or alarm, rescue mode,
// the start-up sweep, the setup hotspot, the lost swell and muted: everything
// that asks for a look. The cue covers, for its moment, a turn's light
// (listening, thinking, speaking), a notification and the idle colours.
//
// Every state but the sweep and a notification can be switched off
// (leds.hidden_states, config.RingStates): the ring then shows what it would
// if that state were not on. The web UI previews any of them (previewLEDs).
//
// Every change is eased (an exponential approach, 70 ms; a short one while
// the speaking styles follow the voice): no hard steps, and nothing is
// written while the ring is settled. The loop ticks only while something
// moves; settled, it looks again every 2 s (night mode, Home Assistant
// coming back) and at once on a state change (updateLEDs wakes it).
//
// The levels are lower than the clock's: four tiny LEDs can be bright, a
// diffused ring of twelve cannot. The speaking styles are the exception:
// they go up to the top of the range, because the voice has to stand out of
// a dark ring (a dim base with a slightly brighter animation over it reads
// as nothing: the user's finding on Dot #1). Each state takes a share of
// the ring (ringTurn...), Brightness scales all but the alarm (as on the
// clock) and the night schedule dims all but the alarm. Tunables for the
// options UI.

// LED states of the Dot only (after the clock's; the web UI previews none
// but the ones it has a row for).
const (
	ledSetup  = ledNotify + 1 + iota // the setup hotspot is on
	ledLost                          // Home Assistant unreachable for over 30 s (the clock's face shows its hint)
	ledSweep                         // the start-up sweep (display.startup_animation), once
	ledVolume                        // the volume cue: after a change of the speaker volume
)

// How much of the ring each state takes (of full PWM, before Brightness and
// the night factor). Chosen for a dark room; nobody has looked yet.
const (
	ringTurn   = 0.35 // listening: the top of the breathe
	ringThink  = 0.5  // the comet's head
	ringMuted  = 0.18 // red while muted
	ringAlarm  = 0.6  // ringing: it has to be noticed, not harsh
	ringError  = 0.4  // the error pulses
	ringLost   = 0.3  // the lost swell
	ringSetup  = 0.35 // the setup hotspot
	ringVolume = 0.5  // the volume gauge: a whole ring of it at 100 %
	ringNight  = 0.35 // the night schedule: everything but the alarm
)

// The volume cue. The gauge is the volume times twelve segments from
// ringVolumeTop clockwise, the segment at the front taking a fractional
// level, so it glides from level to level; at 0 % that first segment stays
// at ringVolumeMin, so the minimum shows as one dim segment (nothing lit
// would read as "off"). Tunables for the options UI.
const (
	ringVolumeFor     = 1500 * time.Millisecond // after the last change of the volume
	ringVolumeMin     = 0.2                     // the first segment's level at 0 %
	ringVolumePreview = 0.6                     // what a preview shows (the web UI's card)
	ringVolumeTop     = 0                       // the segment the gauge starts at: the top (12 o'clock), unverified by eye
)

// The speaking styles follow the clock's speaking frame (speakLevels: the
// answer's loudness with the clock's automatic gain, so strong syllables
// come out the same whether the voice is loud or soft; the imitation while
// nothing plays), each of its four levels from ringSpeakFloor in silence to
// ringSpeakTop on the strongest syllables; ringLevels makes them 0-1, so
// silence is dark. The outer pair only joins in on the stronger parts, so
// it stays under the top.
const (
	ringSpeakFloor = 0.06 // the frame's level in silence
	ringSpeakTop   = 0.65 // ... on the strongest syllables (the imitation goes to 1: it clips there)
)

// What the styles do with those levels (0-1): each lights whole segments,
// fully on or off, at the responding colour times ringSpeakPeak times the
// setting's peak (leds.speak_peak, 60 % by default): with the default colour
// (#333333) and 100 % a lit segment is the top of the ring's range.
// Brightness and the night schedule scale it as every state but the alarm.
// A level makes a number of steps (ringSteps: up at once with the voice,
// down one step at a time as the eased level falls), and the steps light:
//
//	steps	 from the seeds 0 and 6 both ways: 2, 6, 10 segments
//	dots	 every third segment, every other one, all twelve
//	voicebox two columns of five round 0 (the middle LEDs' level) and 6
//		 (the outer pair's: a beat later, on the stronger parts): 1, 3, 5
//	column	 one column round 0 down both sides: 1, 3, ... 11, then 12
//
// Tunables for the options UI.
const (
	ringSpeakPeak  = 5.0  // times the responding colour: a lit segment at 100 % (the default colour at full)
	ringOuterTop   = 0.85 // the outer pair's level at its most (it joins in only on the stronger parts)
	ringStepMargin = 0.5  // ringSteps: the top step needs (n-1+margin)/(n+margin) of the range
)

// The easing of the speaking styles. The levels rise at once (a syllable
// shows, as on the clock's LEDs) and fall in ringSpeakFall (the light falls
// back between syllables instead of blinking off), so the ring reads as
// pulsing with speech, not flicker; under that, the ring's approach is the
// short ringSpeakEase, so a syllable's top lands: the ring's own 70 ms took
// the top off a 160 ms syllable (its target is the clock's envelope already).
const (
	ringSpeakFall = 200 * time.Millisecond // the voice levels' fall
	ringSpeakEase = 20 * time.Millisecond  // the ring's approach while speaking: at once within a frame
)

// Timing of the loop and its easing. A write takes 13 ms and about 3 ms of
// CPU on the Dot (TestRingOnDevice), so the slow shapes take half the frames.
const (
	ringFast    = 40 * time.Millisecond // speaking, ringing, an error, or settling
	ringSlow    = 80 * time.Millisecond // the slow shapes
	ringSettled = 2 * time.Second       // a settled ring looks this often
	ringEase    = 70 * time.Millisecond // exponential approach: 90 % in 160 ms
	ringSweep   = 1500 * time.Millisecond
)

// ringWriter is the ring as the renderer sees it: hw.Ring, or a fake in tests.
type ringWriter interface {
	Set(c [hw.RingSegments]hw.RGB) error
	Frames() uint64
}

// ringDisplay draws the ring: the eased frame on it and the wake-up channel
// the loop waits on (updateLEDs after every state change).
type ringDisplay struct {
	dev  ringWriter // nil: no ring on this device
	log  *slog.Logger
	kick chan struct{} // 1: a state changed (wake)

	sweepUntil time.Time // the start-up sweep, until

	levels func(time.Duration) [4]float64 // the speaking frame the styles follow: nil is d.speakLevels (tests give a curve)

	mu       sync.Mutex  // cur, state, lastStep, voice, voiceAt
	cur      [36]float64 // on the ring, 0-255 per channel
	state    int         // the state drawn last (-1: none yet)
	lastStep time.Time
	voice    [4]float64 // the speaking styles' levels, 0-1 each, eased (0 between turns)
	voiceAt  time.Time  // when they were last moved (zero: not yet)
}

// newRingDisplay opens the Dot's ring and takes it over from the driver: the
// boot animation off, the current at full, blank. A ring that cannot be
// opened is logged and never fatal: the Dot runs without it.
func newRingDisplay(d *daemon) *ringDisplay {
	r := &ringDisplay{log: d.log, kick: make(chan struct{}, 1), state: -1}
	if d.cfg.Get().Display.StartupAnimation {
		r.sweepUntil = time.Now().Add(ringSweep)
	}
	dev, err := hw.OpenRing()
	if err != nil {
		d.log.Warn("LED ring: none on this device", "err", err, "board", d.board.String())
		return r
	}
	if err := dev.Setup(); err != nil {
		d.log.Warn("LED ring: setup", "err", err)
	}
	if err := dev.Off(); err != nil {
		d.log.Warn("LED ring: blank", "err", err)
	}
	cur, _ := dev.Current()
	d.log.Info("LED ring: IS31FL3236, 12 segments", "dir", hw.RingDir, "led_current", cur)
	r.dev = dev
	return r
}

// wake tells the loop that the state may have changed (never blocks). A
// display without a ring (nil) has nothing to wake.
func (r *ringDisplay) wake() {
	if r == nil {
		return
	}
	select {
	case r.kick <- struct{}{}:
	default:
	}
}

// present reports whether the device has a ring.
func (r *ringDisplay) present() bool { return r != nil && r.dev != nil }

// segments is the frame on the ring as last drawn.
func (r *ringDisplay) segments() [hw.RingSegments]hw.RGB {
	r.mu.Lock()
	defer r.mu.Unlock()
	return ringColours(r.cur)
}

// drawn is the state last drawn and the frames written.
func (r *ringDisplay) drawn() (int, uint64) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.dev == nil {
		return r.state, 0
	}
	return r.state, r.dev.Frames()
}

// ringColours rounds the eased frame to the ring's bytes.
func ringColours(cur [36]float64) [hw.RingSegments]hw.RGB {
	var c [hw.RingSegments]hw.RGB
	for i := range c {
		c[i] = hw.RGB{R: uint8(math.Round(cur[i*3])), G: uint8(math.Round(cur[i*3+1])), B: uint8(math.Round(cur[i*3+2]))}
	}
	return c
}

// ringStateAt is the ring's state at now and the time it ends by itself
// (zero: until something else changes it): the LEDs' states as they are,
// with the Dot's own under them: the start-up sweep, the setup hotspot,
// Home Assistant unreachable for over 30 s while the face's lost hint is on
// (the Dot has no face to show it), and the volume cue after a change of the
// speaker volume, over a turn's light, a notification and the idle colours.
// Anything the clock shows comes first. A state the LEDs setting switches
// off (leds.hidden_states) is left out: the ring shows what it would if that
// state were not on.
func (d *daemon) ringStateAt(now time.Time) (int, time.Time) {
	setup := d.setup != nil && d.setup.Active()
	lost := d.haLostCue()
	var hidden config.LEDs
	if d.cfg != nil {
		hidden = d.cfg.Get().LEDs
	}
	hides := func(state int) bool { return hidden.Hides(ledStateName(state)) }
	d.mu.Lock()
	defer d.mu.Unlock()
	// the volume cue, when it is on and not switched off
	volume := d.hw.volumeUntil
	if !now.Before(volume) || hides(ledVolume) {
		volume = time.Time{}
	}
	if s, until, ok := d.ledStateChain(now, hides); ok && (volume.IsZero() || !ringUnderVolume(s)) {
		return s, until // a preview, the hold, an error, ringing: as before; a turn's light only when the cue is off
	}
	if d.rescue {
		// rescue mode's cue: the error pulse, repeated until the restart (no
		// setting hides it; a hold's amber arcs still come first, above)
		return ledError, time.Time{}
	}
	if d.ledRing != nil && now.Before(d.ledRing.sweepUntil) {
		return ledSweep, d.ledRing.sweepUntil
	}
	if setup && !hides(ledSetup) {
		return ledSetup, time.Time{}
	}
	if lost && !hides(ledLost) {
		return ledLost, time.Time{}
	}
	if s, _ := d.ledStateUnder(now); s == ledMuted && !hides(s) { // muted, else idle
		return s, time.Time{}
	}
	if !volume.IsZero() {
		return ledVolume, volume
	}
	return ledIdle, time.Time{}
}

// ringUnderVolume reports whether the volume cue covers the state (a turn's
// light, a notification): the rest of the LEDs' chain stays visible over it.
func ringUnderVolume(state int) bool {
	switch state {
	case ledListening, ledThinking, ledSpeaking, ledNotify:
		return true
	}
	return false
}

// haLostCue: Home Assistant has been unreachable for over 30 s and the
// setting that shows it on the clock's face is not off.
func (d *daemon) haLostCue() bool {
	if d.cfg == nil || d.cfg.Get().Display.HALostHint == "off" {
		return false
	}
	return d.haDown()
}

// ringPreview reports whether a preview of state is on at now (d.mu held):
// from ledPreviewFor before its end to the end itself.
func (d *daemon) ringPreview(state int, now time.Time) bool {
	return d.hw.previewState == state && !now.Before(d.hw.previewUntil.Add(-ledPreviewFor)) && now.Before(d.hw.previewUntil)
}

// ringMoves reports whether the state animates by itself.
func (d *daemon) ringMoves(state int) bool {
	switch state {
	case ledRinging, ledError, ledLost, ledSetup, ledSweep:
		return true
	case ledListening, ledThinking, ledSpeaking:
		return d.cfg.Get().LEDs.Animate
	case ledNotify:
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.hw.notifyStyle != "solid"
	}
	return false
}

// ringEvery is the frame interval of a moving state.
func ringEvery(state int) time.Duration {
	switch state {
	case ledSpeaking, ledRinging, ledError:
		return ringFast
	}
	return ringSlow
}

// ringTarget is the frame the state wants at now: 0-255 per channel, after
// the state's share of the ring, Brightness and the night factor. The colours
// are the LEDs settings': the five the clock's LEDs share, and the ring's own
// (leds.error, lost, setup, volume).
func (d *daemon) ringTarget(state int, now time.Time) [36]float64 {
	lc := d.cfg.Get().LEDs
	defErr, defLost, defSetup, defVolume := config.DefaultRingColours()
	t := time.Duration(now.UnixNano())
	var col [hw.RingSegments]hw.RGB
	lvl := ringOneLevel(1)
	share, scaled := 1.0, true
	switch state {
	case ledSweep:
		col, lvl, share = ringOne(ledColours(lc.Listening)[0]), ringComet(t), ringTurn
	case ledError:
		// two pulses in the second the flash lasts (errorUntil is its end); a
		// preview has no flash: it repeats that second while it lasts
		d.mu.Lock()
		since, preview := d.hw.errorUntil.Add(-time.Second), d.ringPreview(ledError, now)
		if preview {
			since = d.hw.previewUntil.Add(-ledPreviewFor)
		}
		if d.rescue {
			// the cue of rescue mode: the same pulse, every second, until the restart
			preview, since = true, now.Add(-time.Hour)
		}
		d.mu.Unlock()
		tt := now.Sub(since)
		if preview {
			tt %= time.Second
		}
		col, lvl, share = ringOne(ringColour(lc.Error, defErr)), ringOneLevel(ringErrorPulse(tt)), ringError
	case ledStock:
		// warm amber, one arc (three segments) more every 3 s
		d.mu.Lock()
		held := now.Sub(d.stockAt)
		d.mu.Unlock()
		n := 1 + int(held/(3*time.Second))
		col = ringArcs(ledColours("#ff8000"), min(n, 4))
	case ledRinging:
		// blink 0.5 s on / 0.5 s off at full, as on the clock: neither
		// Brightness nor the night schedule scales it
		col, scaled = ringOne(ledColours(lc.Ringing)[0]), false
		share = ringAlarm
		if (now.UnixMilli()/500)%2 != 0 {
			lvl = [hw.RingSegments]float64{}
		}
	case ledListening:
		col, share = ringOne(ledColours(lc.Listening)[0]), ringTurn
		if lc.Animate {
			lvl = ringOneLevel(pulse(t))
		}
	case ledThinking:
		col, share = ringOne(ledColours(lc.Thinking)[0]), ringThink
		if lc.Animate {
			if lc.ThinkStyle == config.ThinkStyleScanner {
				lvl = ringScanner(t)
			} else {
				lvl = ringComet(t)
			}
		}
	case ledSpeaking:
		col = ringOne(ledColours(lc.Responding)[0])
		if lc.Animate {
			// the frame the clock's four LEDs get (speakLevels), in the
			// setting's style; without Animate the colour, steady
			v := d.ledRing.voiceLevel(d.ringSpeakLevels(t), now)
			lvl, share = ringSpeakStyle(lc.SpeakStyle, v), ringSpeakPeak*lc.SpeakPeakShare()
		}
	case ledNotify:
		col = ringArcs(d.notifyFrame(t), 4)
	case ledSetup:
		col, lvl, share = ringOne(ringColour(lc.Setup, defSetup)), ringOneLevel(pulse(t)), ringSetup
	case ledLost:
		// the swell every 5 s; a preview starts with one
		d.mu.Lock()
		if d.ringPreview(ledLost, now) {
			t = now.Sub(d.hw.previewUntil.Add(-ledPreviewFor))
		}
		d.mu.Unlock()
		col, lvl, share = ringOne(ringColour(lc.Lost, defLost)), ringOneLevel(ringLostPulse(t)), ringLost
	case ledVolume:
		// the gauge at the speaker's volume; a preview shows ringVolumePreview
		d.mu.Lock()
		x := float64(max(0, min(d.vol, 1)))
		if d.ringPreview(ledVolume, now) {
			x = ringVolumePreview
		}
		d.mu.Unlock()
		col, lvl, share = ringOne(ringColour(lc.Volume, defVolume)), ringGauge(x), ringVolume
	case ledMuted:
		if lc.Muted == "" {
			col, share = ringOne(hw.RGB{R: 255}), ringMuted // dim red
		} else {
			col = ringOne(ledColours(lc.Muted)[0])
		}
	default: // idle: off, or what Home Assistant set the status LEDs to
		d.mu.Lock()
		idle := d.hw.idleColour[0]
		d.mu.Unlock()
		col = ringOne(idle)
	}
	factor := share
	if scaled {
		factor *= float64(lc.Brightness) / 100
		if d.night != nil {
			if night, _ := d.night.State(); night {
				factor *= ringNight
			}
		}
	}
	var out [36]float64
	for i := range col {
		c := [3]float64{float64(col[i].R), float64(col[i].G), float64(col[i].B)}
		for k, v := range c {
			out[i*3+k] = min(v*lvl[i]*factor, 255) // a bright colour times a share can pass full: no wrap in the ring's bytes
		}
	}
	return out
}

// ringOne is one colour on every segment.
func ringOne(c hw.RGB) [hw.RingSegments]hw.RGB {
	var cols [hw.RingSegments]hw.RGB
	for i := range cols {
		cols[i] = c
	}
	return cols
}

// ringColour is one of the ring's own colours (leds.error, lost, setup): the
// setting's, or def where the setting holds nothing clockd can show (a
// config built without config.Load, as the tests do).
func ringColour(setting, def string) hw.RGB {
	if !config.ValidRingColour(setting) {
		setting = def
	}
	return ledColours(setting)[0]
}

// ringArcs is the clock's four LEDs on four arcs of three segments, the
// first n lit (n = 4: all).
func ringArcs(c [4]hw.RGB, n int) [hw.RingSegments]hw.RGB {
	var cols [hw.RingSegments]hw.RGB
	for i := range cols {
		if i/3 < n {
			cols[i] = c[i/3]
		}
	}
	return cols
}

// ringOneLevel is one level on every segment.
func ringOneLevel(v float64) [hw.RingSegments]float64 {
	var out [hw.RingSegments]float64
	for i := range out {
		out[i] = v
	}
	return out
}

// ringGauge is the volume cue at x (0-1): an arc of x times twelve segments
// from ringVolumeTop clockwise, as on a gauge; the segment the front is in
// takes the fractional level, so the front glides over the ring instead of
// stepping. At 0 the first segment stays at ringVolumeMin: the minimum shows
// as one dim segment. The rest is dark.
func ringGauge(x float64) [hw.RingSegments]float64 {
	var out [hw.RingSegments]float64
	front := max(0, min(x, 1)) * hw.RingSegments
	for i := range out {
		place := (i - ringVolumeTop + hw.RingSegments) % hw.RingSegments // steps clockwise from the top
		out[i] = min(max(front-float64(place), 0), 1)
	}
	out[ringVolumeTop] = max(out[ringVolumeTop], ringVolumeMin)
	return out
}

// ringSpeakLevels is the speaking frame the ring's styles follow: what the
// clock's four LEDs get (d.speakLevels), or the curve a test gave the ring.
func (d *daemon) ringSpeakLevels(now time.Duration) [4]float64 {
	if r := d.ledRing; r != nil && r.levels != nil {
		return r.levels(now)
	}
	return d.speakLevels(now)
}

// ringLevels is the speaking frame's four levels as 0-1 each: from the
// frame's floor in silence to its top on the strongest syllables. The
// middle pair is the voice; the outer pair joins in only on the stronger
// parts, a moment later, and stays under the top.
func ringLevels(l [4]float64) [4]float64 {
	var out [4]float64
	for i, v := range l {
		out[i] = max(0, min((v-ringSpeakFloor)/(ringSpeakTop-ringSpeakFloor), 1))
	}
	return out
}

// voiceLevel is the speaking frame l at now as the styles' levels (0-1
// each), moved by one eased step from where they were since the last call:
// up at once, down in ringSpeakFall. A ring that is not there (the clock)
// gives the frame's levels as they are.
func (r *ringDisplay) voiceLevel(l [4]float64, now time.Time) [4]float64 {
	target := ringLevels(l)
	if r == nil {
		return target
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	dt := ringFast
	if !r.voiceAt.IsZero() {
		// a longer gap between calls counts for at most two frames: the
		// levels move the way they always do, never in one jump
		dt = min(max(now.Sub(r.voiceAt), 0), 2*ringFast)
	}
	r.voiceAt = now
	fall := 1 - math.Exp(-float64(dt)/float64(ringSpeakFall))
	for i, v := range target {
		if v >= r.voice[i] {
			r.voice[i] = v // up at once: a syllable shows, as on the clock's LEDs
			continue
		}
		r.voice[i] += (v - r.voice[i]) * fall
		if math.Abs(v-r.voice[i]) < 1e-3 {
			r.voice[i] = v
		}
	}
	return r.voice
}

// ringSteps is a level x (0-1) as one of n steps: 0 in silence, n only near
// the top of the range (ringStepMargin), so the last step stays for the
// stronger syllables.
func ringSteps(x float64, n int) int {
	return min(n, int(max(0, min(x, 1))*(float64(n)+ringStepMargin)))
}

// ringFromTop is how many segments i is from the top (0), either way.
func ringFromTop(i int) int { return min(i, hw.RingSegments-i) }

// ringSpeakStyle is a speaking style's frame for the styles' levels v (the
// four, 0-1, eased): every segment 0 or 1. A style the file does not know
// (Load makes it steps) is steps.
func ringSpeakStyle(style string, v [4]float64) [hw.RingSegments]float64 {
	x := (v[1] + v[2]) / 2 // the middle LEDs' level: the voice
	var out [hw.RingSegments]float64
	on := func(b bool) float64 {
		if b {
			return 1
		}
		return 0
	}
	switch style {
	case config.SpeakStyleDots:
		k := ringSteps(x, 3)
		for i := range out {
			out[i] = on(k == 3 || (k == 2 && i%2 == 0) || (k == 1 && i%3 == 0))
		}
	case config.SpeakStyleVoicebox:
		top := ringSteps(x, 3)
		bottom := ringSteps((v[0]+v[3])/2/ringOuterTop, 3)
		for i := range out {
			d := ringFromTop(i)
			out[i] = on(d <= top-1 || hw.RingSegments/2-d <= bottom-1)
		}
	case config.SpeakStyleColumn:
		k := ringSteps(x, 7)
		for i := range out {
			out[i] = on(k == 7 || ringFromTop(i) <= k-1)
		}
	default: // steps
		k := ringSteps(x, 3)
		for i := range out {
			d := i % (hw.RingSegments / 2)
			out[i] = on(min(d, hw.RingSegments/2-d) <= k-1)
		}
	}
	return out
}

// ringScanArc is the top arc the scanner sweeps, from 9 o'clock to 3.
var ringScanArc = [...]int{9, 10, 11, 0, 1, 2, 3}

// ringScanStep is how long the scanner's block stays in a place.
const ringScanStep = 150 * time.Millisecond

// ringScanner is the thinking state's scanner: a block of two segments
// sweeping to and fro over the top arc, one place every ringScanStep (1.5 s
// there and back), fully on, the rest dark.
func ringScanner(t time.Duration) [hw.RingSegments]float64 {
	places := len(ringScanArc) - 1 // the block's places: 0..5
	// t is the wall clock's nanoseconds: the step count overflows a 32-bit
	// int (the Echo Dot 2 is armv7), so the remainder is taken in int64
	// first, and a time before the epoch still counts forwards
	period := int64(2 * (places - 1))
	k := int((int64(t/ringScanStep)%period + period) % period)
	if k >= places {
		k = 2*(places-1) - k // on the way back
	}
	var out [hw.RingSegments]float64
	out[ringScanArc[k]], out[ringScanArc[k+1]] = 1, 1
	return out
}

// ringComet is one soft comet going clockwise, 2 s a turn: a head with a
// tail of about three and a half segments, over a faint outline of the ring
// (the clock's chase keeps 8 % on its LEDs).
func ringComet(t time.Duration) [hw.RingSegments]float64 {
	const turn = 2 * time.Second
	head := float64(t%turn) / float64(turn) * hw.RingSegments
	var out [hw.RingSegments]float64
	for i := range out {
		d := math.Mod(head-float64(i)+hw.RingSegments, hw.RingSegments) // segments behind the head
		var v float64
		switch {
		case d >= hw.RingSegments-0.5: // in front of the head: rises over half a segment
			v = 2 * (d - (hw.RingSegments - 0.5))
		case d < 3.5: // the tail
			v = 1 - d/3.5
			v *= v
		}
		out[i] = 0.06 + 0.94*v
	}
	return out
}

// ringErrorPulse is two soft pulses in the second an error flash lasts: t is
// the time since the flash began.
func ringErrorPulse(t time.Duration) float64 {
	const (
		pulseLen = 350 * time.Millisecond
		gap      = 550 * time.Millisecond
	)
	for i := 0; i < 2; i++ {
		at := time.Duration(i) * gap
		if t >= at && t < at+pulseLen {
			return math.Sin(math.Pi * float64(t-at) / float64(pulseLen))
		}
	}
	return 0
}

// ringLostPulse is one white swell, a second long, every 5 s: a slow blink,
// the style's "needs a look".
func ringLostPulse(t time.Duration) float64 {
	const (
		period = 5 * time.Second
		swell  = 1200 * time.Millisecond
	)
	if t = t % period; t < swell {
		return math.Sin(math.Pi * float64(t) / float64(swell))
	}
	return 0
}

// step moves the ring toward the target by one eased step (an exponential
// approach in ease) and writes what changed. It reports whether the ring is
// settled on the target.
func (r *ringDisplay) step(target [36]float64, now time.Time, ease time.Duration) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lastStep.IsZero() {
		r.lastStep = now
	}
	// the step is time-based, but a target that changed after a long rest
	// still eases in (not one jump to it): the gap counts for at most one frame
	a := 1 - math.Exp(-float64(min(now.Sub(r.lastStep), ringFast))/float64(ease))
	r.lastStep = now
	settled := true
	for i := range r.cur {
		diff := target[i] - r.cur[i]
		if math.Abs(diff) < 0.5 {
			r.cur[i] = target[i]
			continue
		}
		r.cur[i] += diff * a
		settled = false
	}
	if r.dev != nil {
		if err := r.dev.Set(ringColours(r.cur)); err != nil {
			r.log.Debug("LED ring", "err", err)
		}
	}
	return settled
}

// blank puts the ring out at once (the way out of the loop).
func (r *ringDisplay) blank() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.cur = [36]float64{}
	if r.dev != nil {
		if err := r.dev.Set([hw.RingSegments]hw.RGB{}); err != nil {
			r.log.Debug("LED ring", "err", err)
		}
	}
}

// drawState notes the state drawn (one log line per change, debug level).
// Leaving the speaking state lets its levels go: the next turn starts from
// dark.
func (r *ringDisplay) drawState(state int) {
	r.mu.Lock()
	changed := state != r.state
	r.state = state
	if changed && state != ledSpeaking {
		r.voice, r.voiceAt = [4]float64{}, time.Time{}
	}
	r.mu.Unlock()
	if changed {
		r.log.Debug("ring state", "state", ledStateName(state))
	}
}

// ringEaseFor is the ring's approach in a state: ringEase, but the short
// ringSpeakEase while the speaking styles follow the voice (with Animate):
// their target is the clock's envelope already, and a syllable's top has to
// land (with the ring's own approach, a 160 ms syllable reached four fifths
// of it).
func (d *daemon) ringEaseFor(state int) time.Duration {
	if state == ledSpeaking && d.cfg.Get().LEDs.Animate {
		return ringSpeakEase
	}
	return ringEase
}

// runRing is the Dot's light loop (the clock's runLEDs). It draws a frame
// when the state may have changed and while something moves; settled, it
// sleeps until the next state change, the state's own end, or ringSettled.
func (d *daemon) runRing(ctx context.Context) {
	r := d.ledRing
	if r == nil || r.dev == nil {
		d.log.Info("light loop: no ring on this device", "board", d.board.String())
		return
	}
	defer r.blank() // the ring is dark with clockd gone
	for ctx.Err() == nil {
		now := time.Now()
		state, until := d.ringStateAt(now)
		r.drawState(state)
		settled := r.step(d.ringTarget(state, now), now, d.ringEaseFor(state))
		wait := ringSettled
		if d.ringMoves(state) {
			wait = ringEvery(state) // an animation never settles: its own cadence
		} else if !settled {
			wait = ringFast // a still state is being eased in
		}
		if !until.IsZero() && until.Sub(now) < wait {
			wait = until.Sub(now)
		}
		timer := time.NewTimer(max(wait, 0))
		select {
		case <-ctx.Done():
			timer.Stop()
			return
		case <-r.kick:
			timer.Stop()
		case <-timer.C:
		}
	}
}

// ledStateName names a state for the log and the status.
func ledStateName(s int) string {
	names := [...]string{"listening", "thinking", "speaking", "muted", "ringing", "idle", "error", "stock", "notify", "setup", "lost", "sweep", "volume"}
	if s < 0 || s >= len(names) {
		return "?"
	}
	return names[s]
}

// ringStatus is the ring's part of the web status: whether there is one,
// the frames written, the state and the frame on it, and the speaking style
// the LEDs setting asks for (leds.speak_style; the options page to come).
func (d *daemon) ringStatus() map[string]any {
	r := d.ledRing
	if r == nil {
		return nil
	}
	state, frames := r.drawn()
	m := map[string]any{"present": r.present(), "state": ledStateName(state), "frames": frames, "speaking": d.cfg.Get().LEDs.SpeakStyle, "thinking": d.cfg.Get().LEDs.ThinkStyle}
	if r.present() {
		m["segments"] = ringInts(r.segments())
	}
	return m
}

// ringSegments is the ring's frame for /api/face (nil without a ring).
func (d *daemon) ringSegments() [][3]int {
	if d.ledRing == nil || !d.ledRing.present() {
		return nil
	}
	return ringInts(d.ledRing.segments())
}

func ringInts(c [hw.RingSegments]hw.RGB) [][3]int {
	var seg [][3]int
	for _, x := range c {
		seg = append(seg, [3]int{int(x.R), int(x.G), int(x.B)})
	}
	return seg
}
