package main

import (
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"lenovo-satellite/internal/alarms"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/output"
)

// The speech layer over a ringing alarm (alarmspeech.go), through the real
// mixer without a device: mixerWatch mixes a period every 10 ms as the
// playback loop would, so voices end and gains move as they do at the
// speaker, and records the alarm group's voice count and the sound's gain
// on the way.

// quickSpeech makes the ring's speech fast for a test: the first clip after
// delay, clips at least min apart (restored at the end).
func quickSpeech(t *testing.T, delay, min time.Duration) {
	t.Helper()
	oldDelay, oldMin := speechDelay, speechEveryMin
	speechDelay, speechEveryMin = delay, min
	t.Cleanup(func() { speechDelay, speechEveryMin = oldDelay, oldMin })
}

type voiceChange struct {
	at time.Time
	n  int
}

type gainSample struct {
	at    time.Time
	level float32
}

type mixerWatch struct {
	d      *daemon
	period time.Duration
	quit   chan struct{}
	done   chan struct{}

	mu      sync.Mutex
	changes []voiceChange
	last    int
	gains   []gainSample
}

func newMixerWatch(d *daemon) *mixerWatch {
	w := &mixerWatch{d: d, period: 10 * time.Millisecond, quit: make(chan struct{}), done: make(chan struct{})}
	go w.run()
	return w
}

func (w *mixerWatch) run() {
	defer close(w.done)
	buf := make([]float32, int(w.period.Seconds()*output.Rate)*output.Channels)
	tick := time.NewTicker(w.period)
	defer tick.Stop()
	for {
		select {
		case <-w.quit:
			return
		case <-tick.C:
		}
		w.d.out.Mix(buf)
		n := w.d.out.Voices(alarmGroup)
		w.d.mu.Lock()
		stage := w.d.alarmStage
		w.d.mu.Unlock()
		level := float32(1)
		if stage != nil {
			level = stage.level()
		}
		now := time.Now()
		w.mu.Lock()
		if n != w.last {
			w.last = n
			w.changes = append(w.changes, voiceChange{now, n})
		}
		w.gains = append(w.gains, gainSample{now, level})
		w.mu.Unlock()
	}
}

func (w *mixerWatch) stop() {
	close(w.quit)
	<-w.done
}

// clipStarts: when the alarm group gained a voice (a clip began).
func (w *mixerWatch) clipStarts() []time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()
	var at []time.Time
	for _, c := range w.changes {
		if c.n == 2 {
			at = append(at, c.at)
		}
	}
	return at
}

func (w *mixerWatch) voiceChanges() []voiceChange {
	w.mu.Lock()
	defer w.mu.Unlock()
	return append([]voiceChange(nil), w.changes...)
}

// gain is the sound's gain sampled closest to t.
func (w *mixerWatch) gain(t time.Time) float32 {
	w.mu.Lock()
	defer w.mu.Unlock()
	best, bestD := float32(-1), time.Hour
	for _, g := range w.gains {
		d := g.at.Sub(t)
		if d < 0 {
			d = -d
		}
		if d < bestD {
			best, bestD = g.level, d
		}
	}
	return best
}

// minGain: the lowest gain sampled between from and to.
func (w *mixerWatch) minGain(from, to time.Time) float32 {
	w.mu.Lock()
	defer w.mu.Unlock()
	m := float32(2)
	for _, g := range w.gains {
		if !g.at.Before(from) && !g.at.After(to) {
			m = min(m, g.level)
		}
	}
	return m
}

// waitStarts waits for n clip starts in all; fails after timeout.
func (w *mixerWatch) waitStarts(t *testing.T, n int, timeout time.Duration) []time.Time {
	t.Helper()
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); {
		if at := w.clipStarts(); len(at) >= n {
			return at
		}
		time.Sleep(5 * time.Millisecond)
	}
	var rel []string
	for _, c := range w.voiceChanges() {
		rel = append(rel, fmt.Sprintf("%v:%d", c.at.Format("15:04:05.000"), c.n))
	}
	t.Fatalf("only %d clip starts in %v (voice changes %s)", len(w.clipStarts()), timeout, strings.Join(rel, " "))
	return nil
}

func waitUntil(t time.Time) {
	if d := time.Until(t); d > 0 {
		time.Sleep(d)
	}
}

// speechRig: a daemon with the mixer watched, an alarm list and the
// uploaded sounds; its cleanup silences whatever rings.
type speechRig struct {
	t     *testing.T
	d     *daemon
	c     *alarmCtl
	logs  *syncBuffer
	watch *mixerWatch
}

func newSpeechRig(t *testing.T) *speechRig {
	t.Helper()
	var logs syncBuffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	cfg, err := config.Load(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	d := &daemon{log: log, cfg: cfg, face: &face{}, out: output.New(log), fw: &firmware{}}
	state := filepath.Join(t.TempDir(), "state")
	if err := os.MkdirAll(state, 0o700); err != nil {
		t.Fatal(err)
	}
	c := &alarmCtl{d: d, path: filepath.Join(state, "alarms.json"),
		copies: newAlarmCopies(filepath.Join(state, alarmCopyDir), log, nil)}
	d.alarms = c
	r := &speechRig{t: t, d: d, c: c, logs: &logs, watch: newMixerWatch(d)}
	t.Cleanup(func() {
		d.stopRinging()
		r.watch.stop()
	})
	return r
}

// upload stores data as an uploaded sound and gives its id.
func (r *speechRig) upload(name string, data []byte) string {
	r.t.Helper()
	return entryID(mustUpload(r.t, r.c.copies, name, data))
}

func (r *speechRig) setAlarms(l alarms.List) {
	r.t.Helper()
	if err := r.c.Set(l); err != nil {
		r.t.Fatal(err)
	}
}

// setSpeechEvery: an alarm's interval straight into the list, under the
// setting's minimum (the ring clamps at speechEveryMin, which the test
// lowered; the saving path would refuse it).
func (r *speechRig) setSpeechEvery(id string, every int) {
	r.t.Helper()
	r.c.mu.Lock()
	for i := range r.c.list {
		if r.c.list[i].ID == id {
			r.c.list[i].SpeechEvery = every
		}
	}
	r.c.mu.Unlock()
}

func (r *speechRig) hasLine(key string) bool {
	return r.logs.last(key) != ""
}

func (r *speechRig) logText() string {
	r.logs.mu.Lock()
	defer r.logs.mu.Unlock()
	return r.logs.b.String()
}

// ring starts the built-in tune for alarmID ("" = a timer) and gives the
// time it began.
func (r *speechRig) ring(alarmID string) time.Time {
	r.t.Helper()
	r.logs.reset()
	t0 := time.Now()
	r.d.ring("", alarmID, 0, 100)
	if r.d.ringingAlarm() != alarmID {
		r.t.Fatalf("ringing %q, wanted %q", r.d.ringingAlarm(), alarmID)
	}
	return t0
}

// voices: the alarm group's voices now.
func (r *speechRig) voices() int { return r.d.out.Voices(alarmGroup) }

// quietFor: the alarm group keeps n voices for d (no clip came or went).
func (r *speechRig) quietFor(n int, d time.Duration) {
	r.t.Helper()
	for deadline := time.Now().Add(d); time.Now().Before(deadline); {
		if got := r.voices(); got != n {
			r.t.Fatalf("%d voices in the alarm group, wanted %d (changes %v)", got, n, r.watch.voiceChanges())
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// silenced: the alarm group is empty within timeout.
func (r *speechRig) silenced(timeout time.Duration) {
	r.t.Helper()
	for deadline := time.Now().Add(timeout); time.Now().Before(deadline); {
		if r.voices() == 0 {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
	r.t.Fatalf("still %d voices (changes %v)", r.voices(), r.watch.voiceChanges())
}

// stopLikeLimit: what the 5-minute limit does: the ring's voice is stopped
// by the mixer's side.
func (r *speechRig) stopLikeLimit() {
	r.t.Helper()
	r.d.mu.Lock()
	v := r.d.alarm
	r.d.mu.Unlock()
	r.d.out.Stop(v)
}

// A ring with speech: the first clip comes speechDelay after the ring, the
// next every SpeechEvery after each clip's start; while one plays the
// sound's gain goes down to speechDuck and comes back after it, fully once
// the clips are over; a stop during a clip silences it with the sound at
// once, and nothing comes after.
func TestAlarmRingSpeech(t *testing.T) {
	const delay = 150 * time.Millisecond
	quickSpeech(t, delay, 100*time.Millisecond)
	r := newSpeechRig(t)
	clip := r.upload("good morning.wav", wavTone(48000, 660, 0.5, 0.5)) // 0.5 s: longer than the duck down
	r.setAlarms(alarms.List{{ID: "a", Time: "07:00", On: true, Speech: "upload:" + clip}})
	r.setSpeechEvery("a", 1)
	t0 := r.ring("a")
	starts := r.watch.waitStarts(t, 3, 6*time.Second)
	for i, at := range starts {
		if d := at.Sub(t0) - delay - time.Duration(i)*time.Second; d > 300*time.Millisecond || d < -300*time.Millisecond {
			t.Errorf("clip %d started %v after the ring, want %v", i+1, at.Sub(t0).Round(time.Millisecond), delay+time.Duration(i)*time.Second)
		}
	}
	if !r.hasLine("alarm: speech over the sound") || !r.hasLine(clip) {
		t.Errorf("no log line about the speech: %q", r.logs.last("alarm: speech"))
	}
	// under the second clip (down in 300 ms, it lasts 500 ms) the sound is at speechDuck;
	// between the clips (up in 1 s, the gap is 500 ms) it is on its way back
	if g := r.watch.minGain(starts[1].Add(350*time.Millisecond), starts[1].Add(480*time.Millisecond)); g < speechDuck-0.01 || g > speechDuck+0.01 {
		t.Errorf("the sound's gain under a clip: %v, want %v", g, speechDuck)
	}
	if g := r.watch.gain(starts[2].Add(-30 * time.Millisecond)); g < 0.45 || g > 0.8 {
		t.Errorf("the gain just before the third clip: %v, want it recovering (about 0.6)", g)
	}
	// a stop during the third clip: both voices at once, and nothing after
	waitUntil(starts[2].Add(200 * time.Millisecond))
	if !r.d.stopRinging() || r.voices() != 0 || r.d.ringingAlarm() != "" {
		t.Fatalf("after the stop: %d voices, ringing %q (changes %v)", r.voices(), r.d.ringingAlarm(), r.watch.voiceChanges())
	}
	r.quietFor(0, 1500*time.Millisecond) // two clip intervals
	// the next ring (clips 2 s apart): the sound is back at full gain a
	// second after its clip, before the next one
	r.setSpeechEvery("a", 2)
	t1 := r.ring("a")
	starts = r.watch.waitStarts(t, 4, 3*time.Second)
	if d := starts[3].Sub(t1) - delay; d > 300*time.Millisecond || d < -300*time.Millisecond {
		t.Errorf("the next ring's first clip %v after it, want %v", starts[3].Sub(t1).Round(time.Millisecond), delay)
	}
	waitUntil(starts[3].Add(1800 * time.Millisecond))
	if g := r.watch.gain(time.Now()); g < 0.99 {
		t.Errorf("the gain a second after the clip: %v, want 1", g)
	}
	r.d.stopRinging()
}

// Snooze silences the sound and the clip together and nothing comes while
// it waits; the snoozed ring, and a re-ring after the 5-minute limit,
// start the speech over like a first ring.
func TestAlarmRingSpeechRestarts(t *testing.T) {
	const delay = 150 * time.Millisecond
	quickSpeech(t, delay, 100*time.Millisecond)
	r := newSpeechRig(t)
	clip := r.upload("good morning.wav", wavTone(48000, 660, 0.5, 0.5))
	r.setAlarms(alarms.List{{ID: "a", Time: "07:00", On: true, Speech: "upload:" + clip}})
	r.setSpeechEvery("a", 1)
	r.ring("a")
	starts := r.watch.waitStarts(t, 2, 4*time.Second)
	waitUntil(starts[1].Add(200 * time.Millisecond)) // during the second clip
	if !r.d.snoozeAlarm() || r.voices() != 0 || r.c.snoozed().IsZero() {
		t.Fatalf("snooze: %d voices, snoozed until %v", r.voices(), r.c.snoozed())
	}
	r.quietFor(0, 1200*time.Millisecond)
	// the snoozed ring: the first clip after the delay, not at once
	t1 := r.ring("a")
	starts = r.watch.waitStarts(t, 3, 3*time.Second)
	if d := starts[2].Sub(t1) - delay; d > 300*time.Millisecond || d < -100*time.Millisecond {
		t.Errorf("the snoozed ring's first clip %v after it, want about %v", starts[2].Sub(t1).Round(time.Millisecond), delay)
	}
	// the 5-minute limit ends the ring mid-clip: the clip goes with it
	waitUntil(starts[2].Add(200 * time.Millisecond))
	r.stopLikeLimit()
	r.silenced(time.Second)
	// the ring ends a moment after its sound does
	waitFor(t, "the ring to end after the limit", time.Second, func() bool { return r.d.ringingAlarm() == "" })
	waitFor(t, "the re-ring of the unanswered alarm", time.Second, func() bool { return !r.c.snoozed().IsZero() })
	r.quietFor(0, 1200*time.Millisecond)
	// the re-ring speaks again like a first ring
	t2 := r.ring("a")
	starts = r.watch.waitStarts(t, 4, 3*time.Second)
	if d := starts[3].Sub(t2) - delay; d > 300*time.Millisecond || d < -100*time.Millisecond {
		t.Errorf("the re-ring's first clip %v after it, want about %v", starts[3].Sub(t2).Round(time.Millisecond), delay)
	}
	r.d.stopRinging()
}

// What a ring says: an alarm without its own speech takes the clock's
// default; a timer never speaks; "off" on the alarm beats the default; the
// alarm's own clip and interval beat the default's.
func TestSpeechFor(t *testing.T) {
	quickSpeech(t, 150*time.Millisecond, 100*time.Millisecond)
	r := newSpeechRig(t)
	clip := r.upload("good morning.wav", wavTone(48000, 660, 0.2, 0.5))
	other := r.upload("other.wav", wavTone(48000, 440, 0.2, 0.5))
	r.d.cfg.Update(func(x *config.Config) {
		x.Voice.AlarmSpeech, x.Voice.AlarmSpeechEvery = "upload:"+clip, 90
	})
	r.setAlarms(alarms.List{
		{ID: "inherit", Time: "07:00", On: true},
		{ID: "off", Time: "07:30", On: true, Speech: alarms.SpeechOff},
		{ID: "own", Time: "08:00", On: true, Speech: "upload:" + other, SpeechEvery: 120},
		{ID: "fast", Time: "08:30", On: true, SpeechEvery: 45},
	})
	for _, tc := range []struct {
		id, wantClip string
		wantEvery    time.Duration
	}{
		{"inherit", clip, 90 * time.Second},
		{"off", "", 0},
		{"own", other, 120 * time.Second},
		{"fast", clip, 45 * time.Second},
		{"", "", 0},                        // a timer
		{"nobody", clip, 90 * time.Second}, // not in the list: the default, like an alarm set without a choice
	} {
		id, every := r.d.speechFor(tc.id)
		if id != tc.wantClip || every != tc.wantEvery {
			t.Errorf("%s: speech %q every %v, want %q every %v", tc.id, id, every, tc.wantClip, tc.wantEvery)
		}
	}
	// out of range (a hand-edited file): the default interval; a fast one
	// still never under speechEveryMin
	r.c.mu.Lock()
	r.c.list[3].SpeechEvery = -5
	r.c.mu.Unlock()
	if _, every := r.d.speechFor("fast"); every != config.DefaultAlarmSpeechEvery*time.Second {
		t.Errorf("a negative interval became %v, want the default", every)
	}
	r.c.list[3].SpeechEvery = alarms.SpeechEveryMax + 1
	if _, every := r.d.speechFor("fast"); every != config.DefaultAlarmSpeechEvery*time.Second {
		t.Errorf("too large an interval became %v, want the default", every)
	}
	r.d.cfg.Update(func(x *config.Config) { x.Voice.AlarmSpeechEvery = 0 })
	if _, every := r.d.speechFor("inherit"); every != config.DefaultAlarmSpeechEvery*time.Second {
		t.Errorf("an unset default interval became %v, want the default", every)
	}
	// a default whose upload is gone resolves to it; the ring then finds no
	// file and says nothing (TestAlarmRingSpeechGone)
	r.d.cfg.Update(func(x *config.Config) { x.Voice.AlarmSpeech = "upload:0123456789abcdef" })
	if id, _ := r.d.speechFor("inherit"); id != "0123456789abcdef" {
		t.Errorf("a default whose upload is gone resolved to %q", id)
	}

	// through the ring: the inheriting alarm speaks, a timer and an "off" alarm don't
	r.d.cfg.Update(func(x *config.Config) {
		x.Voice.AlarmSpeech, x.Voice.AlarmSpeechEvery = "upload:"+clip, 90
	})
	r.ring("inherit")
	if at := r.watch.waitStarts(t, 1, 3*time.Second); len(at) != 1 {
		t.Fatalf("starts %v", at)
	}
	r.d.stopRinging()
	r.silenced(time.Second)
	r.ring("")
	r.quietFor(1, 700*time.Millisecond)
	r.d.stopRinging()
	r.ring("off")
	r.quietFor(1, 700*time.Millisecond)
	r.d.stopRinging()
}

// A clip that is gone at ring time: no speech, the music unaffected, one
// log line. A clip that fails to decode: tried once, then the ring goes on
// without speech.
func TestAlarmRingSpeechGone(t *testing.T) {
	quickSpeech(t, 150*time.Millisecond, 100*time.Millisecond)
	r := newSpeechRig(t)
	r.d.cfg.Update(func(x *config.Config) { x.Voice.AlarmSpeech = "upload:0123456789abcdef" })
	r.setAlarms(alarms.List{{ID: "a", Time: "07:00", On: true}})
	r.ring("a")
	r.quietFor(1, 700*time.Millisecond)
	if g := r.watch.gain(time.Now()); g != 1 || r.hasLine("alarm: speech over the sound") || !r.hasLine("speech clip is gone") {
		t.Errorf("a gone clip: gain %v, logs %q / %q", g, r.logs.last("alarm: speech over"), r.logs.last("gone"))
	}
	r.d.stopRinging()
	r.silenced(time.Second)

	// a stored clip that is no audio (a damaged file): said once, then no more
	id := "0000000000000000"
	r.c.copies.load()
	if err := os.MkdirAll(r.c.copies.dir, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(r.c.copies.dir, id+".flac"), []byte("fLaC"+strings.Repeat("x", 300)), 0o600); err != nil {
		t.Fatal(err)
	}
	r.c.copies.mu.Lock()
	r.c.copies.uploads[id] = &soundUpload{id: id, name: "broken.flac", ext: ".flac"}
	r.c.copies.mu.Unlock()
	r.setAlarms(alarms.List{{ID: "a", Time: "07:00", On: true, Speech: "upload:" + id}})
	r.ring("a")
	time.Sleep(2500 * time.Millisecond) // the clip, the duck back, two more intervals
	// it fails at once, so the mixer never sees its voice: the log says it, once
	if n := strings.Count(r.logText(), "speech clip failed"); n != 1 {
		t.Errorf("the broken clip failed %d times in the log, want once: %q", n, r.logs.last("alarm: speech"))
	}
	if v, g := r.voices(), r.watch.gain(time.Now()); v != 1 || g < 0.99 {
		t.Errorf("after the broken clip: %d voices, gain %v", v, g)
	}
	r.d.stopRinging()
}

// gainStage: the gain moves from where it is to the target over the
// duration, read from the clock; a block read mid-ramp is scaled per sample.
func TestGainStage(t *testing.T) {
	s := newGainStage(constSource{})
	if s.level() != 1 {
		t.Fatalf("a new stage's level %v", s.level())
	}
	s.set(speechDuck, speechDuckDown)
	t0 := time.Now().Add(-time.Millisecond)
	for _, tc := range []struct {
		after time.Duration
		want  float32
	}{
		{-time.Second, 1}, {150 * time.Millisecond, 0.625}, {speechDuckDown, speechDuck}, {time.Hour, speechDuck},
	} {
		if l := s.levelAt(t0.Add(tc.after)); l < tc.want-0.01 || l > tc.want+0.01 {
			t.Errorf("%v after the duck: %v, want %v", tc.after, l, tc.want)
		}
	}
	// back up from part of the way down (the ramp was interrupted)
	time.Sleep(100 * time.Millisecond)
	t1 := time.Now()
	s.set(1, speechDuckUp)
	from := s.g
	if from <= speechDuck || from >= 0.9 {
		t.Fatalf("the gain when the change came: %v", from)
	}
	buf := make([]float32, 2*output.Rate/100) // 20 ms
	n, ok := s.Read(buf)
	if n != len(buf) || !ok {
		t.Fatalf("read %d %v", n, ok)
	}
	if buf[0] < from-0.001 || buf[len(buf)-1] <= buf[0] || buf[len(buf)-1] > buf[0]+0.02 {
		t.Errorf("a block mid-ramp: %v .. %v (from %v)", buf[0], buf[len(buf)-1], from)
	}
	if l := s.levelAt(t1.Add(speechDuckUp)); l < 0.999 {
		t.Errorf("a second later: %v", l)
	}
}

// The clock's default speech settings as the web backend takes them: an
// uploaded sound that exists, the interval 0 (the default) or in range.
func TestAlarmSpeechSetting(t *testing.T) {
	there := func(id string) bool { return id == "0123456789abcdef" }
	v := config.Voice{}
	if err := alarmSpeechSetting(&v, there); err != nil || v.AlarmSpeech != "" || v.AlarmSpeechEvery != config.DefaultAlarmSpeechEvery {
		t.Errorf("defaults: %+v %v", v, err)
	}
	v = config.Voice{AlarmSpeech: "upload:0123456789abcdef", AlarmSpeechEvery: 20}
	if err := alarmSpeechSetting(&v, there); err != nil || v.AlarmSpeechEvery != 20 {
		t.Errorf("a good one: %+v %v", v, err)
	}
	v = config.Voice{AlarmSpeech: "upload:0123456789abcdef"}
	if err := alarmSpeechSetting(&v, nil); err != nil { // no alarm list: the existence is not checked
		t.Errorf("unchecked: %v", err)
	}
	for _, tc := range []struct {
		v    config.Voice
		want string
	}{
		{config.Voice{AlarmSpeech: "bell"}, "upload:<id>"},
		{config.Voice{AlarmSpeech: "off"}, "upload:<id>"},
		{config.Voice{AlarmSpeech: "upload:0123456789ABCDEF"}, "upload:<id>"},
		{config.Voice{AlarmSpeech: "upload:ffffffffffffffff"}, "no such upload"},
		{config.Voice{AlarmSpeechEvery: 19}, "interval"},
		{config.Voice{AlarmSpeechEvery: 601}, "interval"},
		{config.Voice{AlarmSpeechEvery: -1}, "interval"},
	} {
		if err := alarmSpeechSetting(&tc.v, there); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v: %v, want %q", tc.v, err, tc.want)
		}
	}
}

// Saving alarms: a speech clip must exist like a sound; its shape and
// interval are checked by Clean.
func TestAlarmSetSpeech(t *testing.T) {
	c := testAlarmCtl(t, nil)
	mk := func(speech string, every int) alarms.List {
		return alarms.List{{ID: "a", Time: "07:00", On: true, Speech: speech, SpeechEvery: every}}
	}
	if err := c.Set(mk("upload:0123456789abcdef", 0)); err == nil || !strings.Contains(err.Error(), "speech") || !strings.Contains(err.Error(), "no such upload") {
		t.Errorf("without the sounds directory: %v", err)
	}
	if err := c.Set(mk("bell", 0)); err == nil || !strings.Contains(err.Error(), "speech") {
		t.Errorf("a timer sound as speech: %v", err)
	}
	if err := c.Set(mk("off", 19)); err == nil || !strings.Contains(err.Error(), "speech interval") {
		t.Errorf("a fast interval: %v", err)
	}
	c.copies = newAlarmCopies(filepath.Join(filepath.Dir(c.path), alarmCopyDir), c.d.log, nil)
	m := mustUpload(t, c.copies, "wake.flac", mustRead(filepath.Join("..", "..", "internal", "output", "testdata", "tone44s2.flac")))
	if err := c.Set(mk("upload:"+entryID(m), 20)); err != nil {
		t.Fatalf("an existing clip: %v", err)
	}
	if got := c.List()[0]; got.Speech != m["sound"].(string) || got.SpeechEvery != 20 {
		t.Errorf("saved %+v", got)
	}
	if err := c.Set(mk("upload:0123456789abcdef", 0)); err == nil || !strings.Contains(err.Error(), "no such upload") {
		t.Errorf("a missing clip: %v", err)
	}
	// a voice-set alarm keeps its speech like its sound
	l2, err := setAlarm(c.List(), "07:00", "daily", "")
	if err != nil || l2[0].Speech != m["sound"].(string) || l2[0].SpeechEvery != 20 {
		t.Errorf("setAlarm kept the speech: %+v %v", l2, err)
	}
}

// Deleting an upload: refused while an alarm speaks it (like a sound it
// rings with) and while it is the clock's default speech; the used-by list
// names the alarms' times either way.
func TestSoundDeleteSpeech(t *testing.T) {
	c := newTestCopies(t, newFakeDrive(t))
	mp3 := mustRead(filepath.Join("..", "..", "internal", "output", "testdata", "tone44s2.mp3"))
	id := entryID(mustUpload(t, c, "wake.mp3", mp3))
	other := entryID(mustUpload(t, c, "other.mp3", wavTone(48000, 440, 1, 0.5)))
	c.sync(alarms.List{
		{ID: "a", Time: "07:00", On: true, Speech: "upload:" + id},
		{ID: "b", Time: "08:30", On: true, Sound: "upload:" + other},
		{ID: "c", Time: "09:00", On: true},
	})
	by := map[string][]string{}
	for _, e := range c.sounds()["sounds"].([]map[string]any) {
		by[e["name"].(string)] = e["used_by"].([]string)
	}
	if len(by) != 2 || strings.Join(by["wake.mp3"], ",") != "07:00" || strings.Join(by["other.mp3"], ",") != "08:30" {
		t.Errorf("used_by: %v", by)
	}
	if err := c.delete(id); !errors.Is(err, errSoundInUse) || !strings.Contains(err.Error(), "07:00") {
		t.Errorf("delete in use as speech: %v", err)
	}
	// the clock's default speech keeps it too (the alarm list doesn't know that one)
	ac := testAlarmCtl(t, alarms.List{})
	ac.copies = c
	ac.d.cfg.Update(func(x *config.Config) { x.Voice.AlarmSpeech = "upload:" + id })
	if err := ac.deleteSound(id); !errors.Is(err, errSoundInUse) || !strings.Contains(err.Error(), "default") {
		t.Errorf("delete while the default speech: %v", err)
	}
	if _, ok := c.uploadFile(id); !ok {
		t.Error("a refused delete removed the file")
	}
	// no alarm speaks it, and the default is gone: it goes
	c.sync(alarms.List{{ID: "c", Time: "09:00", On: true}})
	if err := ac.deleteSound(id); !errors.Is(err, errSoundInUse) {
		t.Errorf("still refused without an alarm but as the default: %v", err)
	}
	ac.d.cfg.Update(func(x *config.Config) { x.Voice.AlarmSpeech = "" })
	if err := ac.deleteSound(id); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, ok := c.uploadFile(id); ok {
		t.Error("still served after the delete")
	}
}
