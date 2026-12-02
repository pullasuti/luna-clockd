package main

// The alarm speech layer: while an alarm rings with its sound (the built-in
// tune, the radio, a USB file or its copy, an uploaded sound) a spoken clip
// plays over it every SpeechEvery seconds, counted from one clip's start to
// the next's; the first one speechDelay after the ring begins. While a clip
// plays the sound's own gain stage (gainStage, around the sound's source)
// goes down to speechDuck over speechDuckDown and comes back over
// speechDuckUp after it. The clip is a second voice in the alarm group at
// the alarm's ramp level, never under speechFloor, so the first words are
// audible; everything else is as for the sound: an announcement turns both
// down (SetGroupGain(alarmGroup) in main.go: that is why the duck is a
// per-voice stage and not the group gain), the stop word listens in the
// clip's pauses as in the tune's (apmd's reference is the whole mix, clip
// included), and stop, snooze, the 5-minute limit and the fallbacks end the
// sound's voice, and the goroutine takes the clip with it. A ring that
// starts again (snooze, re-ring) starts the speech again. Timers (alarmID
// "") never get speech.
//
// What a ring says: the alarm's Speech (alarms.Alarm) — "upload:<id>" (an
// uploaded sound, alarmsound.go; the TTS cache stores its clips the same
// way), "off" (nothing) or "" = the clock's default (Voice.AlarmSpeech) —
// and SpeechEvery (0 = Voice.AlarmSpeechEvery). A clip that is gone or
// fails at ring time means no speech for that ring, logged once.
//
// Nothing here writes to the flash.

import (
	"fmt"
	"os"
	"sync"
	"time"

	"lenovo-satellite/internal/alarms"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/output"
)

const (
	speechDuck     = 0.25 // the sound's gain while a clip plays: -12 dB, the music stays present under the voice (duckGain, 0.15, is for speech that carries the information: turns, announcements)
	speechFloor    = 0.5  // a clip's gain is at least this much of the alarm's level: -6 dB, clearly audible, under the alarm's full level
	speechDuckDown = 300 * time.Millisecond
	speechDuckUp   = time.Second
	speechBuffer   = 5 // seconds of a clip held ahead of the speaker
)

// speechDelay is how long after the ring begins the first clip plays (every
// sound alike: the quick ramp has started, and a tune's first bars are heard
// before a voice comes over them); speechEveryMin is the fastest the ring
// ever repeats a clip (a hand-edited alarms.json). Variables for the tests.
var (
	speechDelay    = 5 * time.Second
	speechEveryMin = time.Duration(alarms.SpeechEveryMin) * time.Second
)

// speechFor is what the ring of alarmID says over its sound: the clip's
// upload id ("" = nothing) and the time between clip starts. A timer says
// nothing; what an alarm says is resolved like what it rings with
// (resolveAlarmAudio): the alarm's own speech and interval, else its
// profile's, else the clock's default.
func (d *daemon) speechFor(alarmID string) (string, time.Duration) {
	if alarmID == "" || d.alarms == nil {
		return "", 0
	}
	a, _ := d.alarms.byID(alarmID) // not in the list any more: the defaults, like an alarm set without a choice
	s := resolveAlarmAudio(a, d.cfg.Get().Voice)
	id, ok := alarms.UploadIDOf(s.speech)
	if !ok {
		return "", 0 // "off", or nothing set
	}
	every := s.speechEvery
	if every <= 0 || every > alarms.SpeechEveryMax {
		every = config.DefaultAlarmSpeechEvery // unset or out of range (a hand-edited file)
	}
	return id, max(time.Duration(every)*time.Second, speechEveryMin)
}

// startSpeech runs the speech layer for the ring of alarmID, whose sound
// plays through the gain stage g at the ramp r, so a clip can duck the one
// and follow the other. Nothing for a timer or without a clip.
func (d *daemon) startSpeech(v *output.Voice, g *gainStage, r *rampSource, alarmID string) {
	id, every := d.speechFor(alarmID)
	if id == "" {
		return
	}
	file, ok := d.alarms.copies.uploadFile(id)
	if !ok {
		d.log.Warn("alarm: the speech clip is gone, ringing without it", "speech", "upload:"+id)
		return
	}
	d.log.Info("alarm: speech over the sound", "speech", "upload:"+id, "first", speechDelay, "every", every)
	go d.speechLoop(v, g, r, file, every)
}

// speechLoop says the clip every every seconds (clip start to clip start)
// until the ring ends or a clip fails.
func (d *daemon) speechLoop(ring *output.Voice, g *gainStage, r *rampSource, file string, every time.Duration) {
	wait := speechDelay
	for {
		select {
		case <-ring.Done():
			return
		case <-time.After(wait):
		}
		at := time.Now()
		if !d.sayClip(ring, g, r, file) {
			return
		}
		wait = max(every-time.Since(at), 0)
	}
}

// sayClip plays the clip once, the sound ducked under it; false when the
// ring ended meanwhile or the clip gave nothing (then the ring goes on
// without speech: nothing is retried every few seconds).
func (d *daemon) sayClip(ring *output.Voice, g *gainStage, r *rampSource, file string) bool {
	f, err := os.Open(file)
	if err != nil {
		d.log.Warn("alarm: the speech clip did not play", "err", err)
		return false
	}
	buf := output.NewBuffer(speechBuffer)
	decoded := make(chan error, 1)
	go func() {
		decoded <- output.Decode(f, buf)
		f.Close()
	}()
	// under d.mu with the ring's check, so a stop (stopRinging, same lock)
	// either sees this clip and silences it, or this sees the stop and
	// plays nothing
	d.mu.Lock()
	var v *output.Voice
	select {
	case <-ring.Done():
	default:
		// at the alarm's ramp level, never under speechFloor: of the alarm's own
		// full level (a profile's volume scales the clip with the sound)
		v = d.out.Play(buf, max(r.level(), speechFloor)*r.volume(), alarmGroup)
		d.speech = v
	}
	d.mu.Unlock()
	if v == nil {
		buf.Abort()
		<-decoded
		return false
	}
	g.set(speechDuck, speechDuckDown)
	select {
	case <-v.Done(): // the clip is through
	case <-ring.Done(): // stopped, snoozed, the 5 minutes over
	}
	d.out.Stop(v) // by now or right here: silent either way
	buf.Abort()   // lets the decoder go if the clip was cut off
	err = <-decoded
	g.set(1, speechDuckUp)
	d.mu.Lock()
	if d.speech == v {
		d.speech = nil
	}
	d.mu.Unlock()
	if err != nil {
		d.log.Warn("alarm: the speech clip failed", "err", err)
		return false
	}
	select {
	case <-ring.Done():
		return false
	default:
		return true
	}
}

// gainStage scales a source with a gain that moves to a new target over a
// duration, worked out from the clock at each Read (the playback thread
// only multiplies). It wraps the alarm's sound so the speech layer can
// duck it per voice: the group gain stays free for an announcement.
type gainStage struct {
	src output.Source
	mu  sync.Mutex
	g   float32       // the gain when the target last changed
	at  time.Time     // when
	to  float32       // the target
	dur time.Duration // over how long
}

func newGainStage(src output.Source) *gainStage {
	return &gainStage{src: src, g: 1, to: 1}
}

// set moves the gain to target over dur, from wherever it is.
func (s *gainStage) set(target float32, dur time.Duration) {
	now := time.Now()
	s.mu.Lock()
	s.g, s.at, s.to, s.dur = s.levelAt(now), now, target, dur
	s.mu.Unlock()
}

// levelAt is the gain at t (s.mu held).
func (s *gainStage) levelAt(t time.Time) float32 {
	x := float32(0)
	if s.dur > 0 {
		x = float32(min(1, max(0, t.Sub(s.at).Seconds()/s.dur.Seconds())))
	}
	return s.g + (s.to-s.g)*x
}

// level is the gain now.
func (s *gainStage) level() float32 {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.levelAt(time.Now())
}

func (s *gainStage) Read(dst []float32) (int, bool) {
	n, ok := s.src.Read(dst)
	now := time.Now()
	s.mu.Lock()
	g0 := s.levelAt(now)
	g1 := s.levelAt(now.Add(time.Duration(n) * time.Second / (output.Rate * output.Channels)))
	s.mu.Unlock()
	step := (g1 - g0) / float32(max(n, 1))
	for i := range n {
		dst[i] *= g0 + step*float32(i)
	}
	return n, ok
}

// uploadExists: whether the uploaded sound id is there (the web backend's
// check for a default speech; no alarm list means no check).
func (d *daemon) uploadExists(id string) bool {
	return d.alarms == nil || d.alarms.copies.hasUpload(id)
}

// alarmSpeechSetting checks the clock's default speech settings for the web
// backend's ApplyConfig and fills in the default interval: the clip must be
// an uploaded sound that exists (the shape alone is not enough, as for an
// alarm's sound; hasUpload nil = not checked), the interval 0 (the default)
// or SpeechEveryMin-SpeechEveryMax.
func alarmSpeechSetting(v *config.Voice, hasUpload func(string) bool) error {
	if s := v.AlarmSpeech; s != "" {
		id, ok := alarms.UploadIDOf(s)
		if !ok {
			return fmt.Errorf("alarm speech %q: want upload:<id> with the id the sounds list gives", s)
		}
		if hasUpload != nil && !hasUpload(id) {
			return fmt.Errorf("alarm speech %q: no such upload (deleted?)", s)
		}
	}
	if e := v.AlarmSpeechEvery; e != 0 && (e < alarms.SpeechEveryMin || e > alarms.SpeechEveryMax) {
		return fmt.Errorf("alarm speech interval must be %d-%d seconds", alarms.SpeechEveryMin, alarms.SpeechEveryMax)
	}
	if v.AlarmSpeechEvery == 0 {
		v.AlarmSpeechEvery = config.DefaultAlarmSpeechEvery
	}
	return nil
}

// deleteSound removes an uploaded sound; refused (errSoundInUse) while an
// alarm's sound or speech is it or an audio profile uses it (alarmsound.go)
// or while it is the clock's default speech.
func (c *alarmCtl) deleteSound(id string) error {
	sound := "upload:" + id
	if c.d.cfg.Get().Voice.AlarmSpeech == sound {
		return fmt.Errorf("%w: it is the clock's default alarm speech (Voice settings)", errSoundInUse)
	}
	return c.copies.delete(id)
}
