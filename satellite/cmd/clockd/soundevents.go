package main

// Sound events: an opt-in Home Assistant event entity ("Sound") that fires
// when the clock hears snoring, water running, an appliance beeping, a dog
// barking, a baby crying, glass breaking, a smoke alarm, a knock or the
// doorbell. The classifier is the soundd helper (<state>/bin/soundd, built by
// tools/soundd/build-soundd.sh: YAMNet on TFLite, Apache-2.0) with its model
// <state>/aec/yamnet.tflite; it gets the raw microphone blocks (the same ones
// the room sound level reads, before apmd and our gain) and prints the
// scores of a 0.975 s window every 0.5 s (~41 ms per window on the A53; live
// ~10 % of one core). It runs only while the setting (voice.sound_events) is on,
// at a lower priority than clockd.
//
// The rule (soundRule), measured on 6 h of evening TV, a bedroom night and
// labelled clips (Engineering Notes 2026-12-22, tools/soundbench/groups_eval.py):
// a group's score in a window is the highest of its classes (a far tap scores
// as Spray/Liquid, not as Water tap); a group at soundThresh or over in at
// least its need of the last soundOf windows (10 s) is an event, then the group
// rests soundRest windows (60 s), so a long snore is one event a minute, not
// one per window. The need follows how long the sound lasts: a knock fills a
// few windows at most, a snorer many, and snoring is what the TV fakes most.
// While the clock plays sound its own speaker is in the microphones: the rule
// pauses then (and a moment after), like the room level. The clock hears the
// whole home, so an event means "the clock heard it", not "it happened in this
// room". Nothing but the event type leaves the clock; no sound is stored or sent.

import (
	"archive/zip"
	"bufio"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"lenovo-satellite/internal/config"
)

const (
	// a class score this high counts: 0.3 / 0.4 / 0.5 caught four real events at
	// 97 / 88 / 61 % of the window offsets, with 21 / 13 / 6 false events in 6 h of TV
	soundThresh = 0.4
	soundOf     = 20  // the windows a group's need is counted over (0.5 s hop: 10 s)
	soundRest   = 120 // windows a group rests after an event (60 s)
	soundHop    = 8000
	soundHold   = 2 * time.Second // after the clock stopped playing (a window is ~1 s long)
	soundRecent = 10              // events the status page lists
)

// soundClass is one YAMNet class: its index in the model's output and its
// name in the model's label list (checked when the model is loaded, so a
// different model can't send the wrong events).
type soundClass struct {
	idx  int
	name string
}

// soundGroup is one event type, the windows it takes and the classes that make it.
type soundGroup struct {
	event   string // the Home Assistant event type
	need    int    // windows over the threshold, of the last soundOf, for an event
	classes []soundClass
}

// soundGroups: keep in step with tools/soundbench/groups_eval.py. The event
// names are the ones the Echo Dot 3's own sound detection sends to Home
// Assistant (echo-dot-assist), so one automation serves both; knock and
// doorbell are ours.
var soundGroups = []soundGroup{
	// these go on
	{"snoring", 6, []soundClass{{38, "Snoring"}}},
	{"water", 4, []soundClass{{364, "Water tap, faucet"}, {447, "Spray"}, {438, "Liquid"}, {443, "Pour"},
		{444, "Trickle, dribble"}, {446, "Fill (with liquid)"}, {368, "Toilet flush"},
		{365, "Sink (filling or washing)"}, {366, "Bathtub (filling or washing)"}}},
	{"dog_bark", 4, []soundClass{{69, "Dog"}, {70, "Bark"}, {73, "Bow-wow"}, {72, "Howl"}, {71, "Yip"}}},
	{"baby_cry", 4, []soundClass{{20, "Baby cry, infant cry"}}},
	{"smoke_or_co_alarm", 4, []soundClass{{393, "Smoke detector, smoke alarm"}, {394, "Fire alarm"}}},
	// a few beeps
	{"beeping_appliance", 3, []soundClass{{475, "Beep, bleep"}, {362, "Microwave oven"}}},
	// over in a second or two
	{"glass_break", 2, []soundClass{{437, "Shatter"}, {435, "Glass"}}},
	{"knock", 2, []soundClass{{353, "Knock"}}},
	{"doorbell", 2, []soundClass{{349, "Doorbell"}, {350, "Ding-dong"}}},
}

func soundEventTypes() []string {
	t := make([]string, len(soundGroups))
	for i, g := range soundGroups {
		t[i] = g.event
	}
	return t
}

// soundRule is the persistence rule over the windows, one group per entry.
// Pure logic, for the tests.
type soundRule struct {
	hist [9]uint32 // per group: the last soundOf windows, a bit each (newest = bit 0)
	rest [9]int    // per group: windows left to rest
}

// step takes one window's scores (class index -> score) and returns the
// groups that became events.
func (r *soundRule) step(scores map[int]float32) []string {
	var out []string
	for gi, g := range soundGroups {
		over := false
		for _, c := range g.classes {
			if scores[c.idx] >= soundThresh {
				over = true
				break
			}
		}
		h := r.hist[gi] << 1 & (1<<soundOf - 1)
		if over {
			h |= 1
		}
		r.hist[gi] = h
		if r.rest[gi] > 0 {
			r.rest[gi]--
			continue
		}
		if bitCount(h) >= g.need {
			out = append(out, g.event)
			r.rest[gi] = soundRest
		}
	}
	return out
}

// reset forgets the windows (a pause: the clock played), not the rests.
func (r *soundRule) reset() {
	r.hist = [9]uint32{}
}

func bitCount(v uint32) int {
	n := 0
	for ; v != 0; v &= v - 1 {
		n++
	}
	return n
}

// parseSoundLine reads one soundd line: "<n> <class>:<score> ...".
func parseSoundLine(line string) (map[int]float32, error) {
	f := strings.Fields(line)
	if len(f) == 0 {
		return nil, errors.New("empty line")
	}
	if _, err := strconv.ParseUint(f[0], 10, 64); err != nil {
		return nil, fmt.Errorf("bad window number %q", f[0])
	}
	m := make(map[int]float32, len(f)-1)
	for _, p := range f[1:] {
		k, v, ok := strings.Cut(p, ":")
		ci, err1 := strconv.Atoi(k)
		sc, err2 := strconv.ParseFloat(v, 32)
		if !ok || err1 != nil || err2 != nil {
			return nil, fmt.Errorf("bad score %q", p)
		}
		m[ci] = float32(sc)
	}
	return m, nil
}

// checkSoundModel reads the model's label list (the .tflite carries it as a
// zip at its end) and checks that every class the groups use has its name.
func checkSoundModel(path string) error {
	zr, err := zip.OpenReader(path)
	if err != nil {
		return fmt.Errorf("no label list in the model: %w", err)
	}
	defer zr.Close()
	for _, f := range zr.File {
		if !strings.HasSuffix(f.Name, "label_list.txt") {
			continue
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		b, err := io.ReadAll(io.LimitReader(rc, 1<<16))
		rc.Close()
		if err != nil {
			return err
		}
		labels := strings.Split(strings.TrimSpace(string(b)), "\n")
		for _, g := range soundGroups {
			for _, c := range g.classes {
				if c.idx >= len(labels) || strings.TrimSpace(labels[c.idx]) != c.name {
					return fmt.Errorf("class %d is not %q in this model", c.idx, c.name)
				}
			}
		}
		return nil
	}
	return errors.New("no label list in the model")
}

// soundHeard is one event, for the status page.
type soundHeard struct {
	Event string    `json:"event"`
	At    time.Time `json:"at"`
}

// soundEvents is the feed, the helper's state and the recent events. feed
// runs on the mic goroutine (under micMu): an atomic load while it is off,
// else a copy into a 1 s ring the writer drains (the helper never holds up
// the microphones; a stalled helper loses the oldest audio).
type soundEvents struct {
	on   atomic.Bool
	kick chan struct{} // the setting changed

	mu      sync.Mutex
	ring    [16000]int16 // 1 s of audio for the writer
	head, n int
	wake    chan struct{} // audio waiting
	state   string        // for the status page: "", "listening", "paused", "not installed", ...
	recent  []soundHeard  // newest first
}

func (s *soundEvents) init() {
	s.kick = make(chan struct{}, 1)
	s.wake = make(chan struct{}, 1)
}

// setOn follows the setting.
func (s *soundEvents) setOn(v bool) {
	if s.on.Swap(v) != v {
		select {
		case s.kick <- struct{}{}:
		default:
		}
	}
}

func (s *soundEvents) feed(b []int16) {
	if !s.on.Load() {
		return
	}
	s.mu.Lock()
	for _, v := range b {
		s.ring[(s.head+s.n)%len(s.ring)] = v
		if s.n < len(s.ring) {
			s.n++
		} else {
			s.head = (s.head + 1) % len(s.ring) // full: the oldest goes
		}
	}
	s.mu.Unlock()
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// take moves the waiting audio into buf (little-endian bytes) and empties the ring.
func (s *soundEvents) take(buf []byte) []byte {
	s.mu.Lock()
	defer s.mu.Unlock()
	buf = buf[:0]
	for i := 0; i < s.n; i++ {
		v := uint16(s.ring[(s.head+i)%len(s.ring)])
		buf = append(buf, byte(v), byte(v>>8))
	}
	s.head, s.n = 0, 0
	return buf
}

func (s *soundEvents) drain() {
	s.mu.Lock()
	s.head, s.n = 0, 0
	s.mu.Unlock()
}

func (s *soundEvents) setState(v string) {
	s.mu.Lock()
	s.state = v
	s.mu.Unlock()
}

func (s *soundEvents) heard(ev string, at time.Time) {
	s.mu.Lock()
	s.recent = append([]soundHeard{{ev, at}}, s.recent...)
	if len(s.recent) > soundRecent {
		s.recent = s.recent[:soundRecent]
	}
	s.mu.Unlock()
}

// status is the state and the recent events (a copy).
func (s *soundEvents) status() (string, []soundHeard) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.state, append([]soundHeard(nil), s.recent...)
}

func (d *daemon) soundPaths() (helper, model string) {
	return filepath.Join(d.stateDir, "bin", "soundd"), filepath.Join(d.stateDir, "aec", "yamnet.tflite")
}

// soundInstalled: the helper and the model are there (an older package or a
// --build install without them: the switch says so).
func (d *daemon) soundInstalled() bool {
	h, m := d.soundPaths()
	_, e1 := os.Stat(h)
	_, e2 := os.Stat(m)
	return e1 == nil && e2 == nil
}

// runSoundEvents keeps the helper running while the setting is on: started
// when it goes on, stopped when it goes off; after an exit it waits (10 s,
// doubling to 5 min) before the next start.
func (d *daemon) runSoundEvents(ctx context.Context) {
	s := &d.sound
	wait := 10 * time.Second
	for ctx.Err() == nil {
		if !s.on.Load() {
			s.setState("")
			select {
			case <-ctx.Done():
				return
			case <-s.kick:
			}
			continue
		}
		if !d.soundInstalled() {
			s.setState("not installed")
			select {
			case <-ctx.Done():
				return
			case <-s.kick:
			case <-time.After(time.Minute): // an update may bring it
			}
			continue
		}
		start := time.Now()
		err := d.soundSession(ctx)
		if ctx.Err() != nil {
			return
		}
		if !s.on.Load() {
			d.log.Info("sound events: stopped (switched off)")
			continue
		}
		if time.Since(start) > 10*time.Minute {
			wait = 10 * time.Second // it had been running: a fresh start
		}
		s.setState("stopped")
		d.log.Warn("sound events: the helper stopped, starting it again", "err", err, "in", wait)
		select {
		case <-ctx.Done():
			return
		case <-time.After(wait):
		}
		wait = min(2*wait, 5*time.Minute)
	}
}

// soundSession runs the helper once, until it exits, the setting goes off
// or clockd stops.
func (d *daemon) soundSession(ctx context.Context) error {
	s := &d.sound
	helper, model := d.soundPaths()
	if err := checkSoundModel(model); err != nil {
		s.setState("wrong model")
		return err
	}
	cctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(cctx, helper, "--hop", strconv.Itoa(soundHop),
		"--min", strconv.FormatFloat(soundThresh, 'f', 2, 64), model)
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	var stderr strings.Builder
	cmd.Stderr = &limitedWriter{w: &stderr, left: 4096}
	if err := cmd.Start(); err != nil {
		s.setState("stopped")
		return err
	}
	// below clockd: the wake words and the voice come first
	syscall.Setpriority(syscall.PRIO_PROCESS, cmd.Process.Pid, 10)
	d.log.Info("sound events: listening", "pid", cmd.Process.Pid)
	s.setState("listening")
	s.drain() // only what comes from now on

	// the setting going off ends the session
	go func() {
		for {
			select {
			case <-cctx.Done():
				return
			case <-s.kick:
				if !s.on.Load() {
					cancel()
					return
				}
			}
		}
	}()
	// the writer: the waiting audio to the helper's stdin
	go func() {
		defer stdin.Close()
		buf := make([]byte, 0, 2*len(s.ring))
		for {
			select {
			case <-cctx.Done():
				return
			case <-s.wake:
			}
			buf = s.take(buf)
			if _, err := stdin.Write(buf); err != nil {
				return
			}
		}
	}()
	var rule soundRule
	var holdUntil time.Time
	paused := false
	sc := bufio.NewScanner(stdout)
	for sc.Scan() {
		scores, err := parseSoundLine(sc.Text())
		if err != nil {
			continue
		}
		now := time.Now()
		if d.roomPlaying() {
			holdUntil = now.Add(soundHold)
		}
		if now.Before(holdUntil) {
			rule.reset()
			if !paused {
				paused = true
				s.setState("paused")
			}
			continue
		}
		if paused {
			paused = false
			s.setState("listening")
		}
		for _, ev := range rule.step(scores) {
			d.log.Info("sound events: heard", "event", ev)
			s.heard(ev, now)
			if d.hw.soundEv != nil {
				d.hw.soundEv.Trigger(ev)
			}
		}
	}
	cancel()
	err = cmd.Wait()
	if msg := strings.TrimSpace(stderr.String()); msg != "" && err != nil && s.on.Load() {
		err = fmt.Errorf("%w: %s", err, lastLine(msg))
	}
	return err
}

func lastLine(s string) string {
	if i := strings.LastIndexByte(s, '\n'); i >= 0 {
		return s[i+1:]
	}
	return s
}

// limitedWriter keeps the first left bytes of the helper's stderr.
type limitedWriter struct {
	w    io.Writer
	left int
}

func (l *limitedWriter) Write(p []byte) (int, error) {
	if l.left > 0 {
		k := min(len(p), l.left)
		l.w.Write(p[:k])
		l.left -= k
	}
	return len(p), nil
}

// setSoundEvents is the Home Assistant switch (like setRoomLevel: in memory
// at once, written by its saver).
func (d *daemon) setSoundEvents(v bool) {
	if d.cfg.Get().Voice.SoundEvents != v {
		d.cfg.Apply(func(c *config.Config) { c.Voice.SoundEvents = v })
		d.sw.soundEvents.Set(v)
	}
	d.syncSoundEvents()
}

// syncSoundEvents follows the setting into the feed, the runner and the
// switch (start, ApplyConfig, the switch itself).
func (d *daemon) syncSoundEvents() {
	v := d.cfg.Get().Voice.SoundEvents
	d.sound.setOn(v)
	if d.hw.soundSwitch != nil {
		d.hw.soundSwitch.Set(v)
	}
}

// buildSoundEvents is the event entity and its switch (buildPeripherals).
func (d *daemon) buildSoundEvents() (*esphome.Event, *esphome.Switch) {
	d.hw.soundEv = &esphome.Event{Base: esphome.Base{ObjectID: "sound", Name: "Sound", Icon: "mdi:ear-hearing"},
		Types: soundEventTypes()}
	d.hw.soundSwitch = &esphome.Switch{Base: esphome.Base{ObjectID: "sound_events", Name: "Sound events",
		Category: esphome.CategoryConfig, Icon: "mdi:ear-hearing"}}
	d.hw.soundSwitch.OnCommand = func(v bool) { d.setSoundEvents(v) }
	d.syncSoundEvents()
	return d.hw.soundEv, d.hw.soundSwitch
}
