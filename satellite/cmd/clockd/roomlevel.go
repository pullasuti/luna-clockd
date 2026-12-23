package main

// Room sound level: an opt-in Home Assistant sensor with how loud the room
// is, from the raw microphones (before apmd, the two-mic null and our gain:
// the same blocks as the wake vote's level, feedRaw in micsource.go), for
// quiet-house automations (voice and volume down at night). The value is the
// mean power of the last 5 s as dBFS, rounded to 1 dB (floor -100). It goes
// to Home Assistant at most once a minute and only on a change of 2 dB or
// more from the last value sent (HA's recorder writes a row per state
// change, so wobble below the step never sends). While the clock plays
// sound its own speaker is in the microphones, and while it is muted the
// microphones are off: in both cases the last value stays and nothing is
// sent. One log line says when reporting starts or stops, and why. Nothing
// is measured or sent while the setting (voice.room_level) is off: the
// feed is an atomic load then. Own code (the design brief is the TODO item).

import (
	"context"
	"math"
	"sync"
	"sync/atomic"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/localmic"
)

const (
	roomWindow     = 5 * time.Second   // the mean's window
	roomWindowSamp = 5 * localmic.Rate // the same in samples (16 kHz)
	roomTick       = 5 * time.Second   // the reporter looks this often (one window)
	roomEvery      = time.Minute       // at most one value a minute
	roomStepDB     = 2                 // a smaller change from the last value sent is wobble: never sent
	roomFloorDB    = -100              // dBFS of silence
)

// roomHold is how long a pause (muted, playing, off) holds the reporter
// after the look that saw it: the window refills from empty in one window,
// and a tick's worth more covers the sound that ended between two looks.
const roomHold = roomWindow + roomTick

// roomBlock is one mic block's energy (10 ms, 160 samples on every source).
type roomBlock struct {
	sq int64 // sum of the squares
	n  int32
}

// roomLevel keeps the last window of raw mic blocks as a ring (nothing is
// allocated per block) and the setting. feed runs on the mic goroutine
// (under micMu) and returns at once while the setting is off. The ring is
// the mic goroutine's and the reporter's: its own mutex, never taken with
// d.mu held.
type roomLevel struct {
	on  atomic.Bool   // the setting (voice.room_level), as the feed sees it
	fed atomic.Uint64 // the blocks fed: stalls while the microphones are off

	mu      sync.Mutex
	ring    [1024]roomBlock // 10 s of 10 ms blocks; the window keeps 5 s by samples
	head    int             // the oldest block
	count   int
	totalSq int64
	totalN  int64
	cur     int  // the reporter's last reading (dBFS)
	curOK   bool // it has one now (on, not paused, a full window)
}

// setOn follows the setting: a change starts a fresh window (nothing measured
// before the switch went on, nothing stale after it went off).
func (r *roomLevel) setOn(v bool) {
	if r.on.Swap(v) != v {
		r.reset()
	}
}

// reset empties the window.
func (r *roomLevel) reset() {
	r.mu.Lock()
	r.head, r.count, r.totalSq, r.totalN = 0, 0, 0, 0
	r.mu.Unlock()
}

// feed adds one raw mic block: one pass, integer squares, no logarithm and
// no allocation (BenchmarkRoomLevelFeed).
func (r *roomLevel) feed(s []int16) {
	if !r.on.Load() {
		return
	}
	var sq int64
	for _, v := range s {
		sq += int64(v) * int64(v)
	}
	r.fed.Add(1)
	r.mu.Lock()
	if r.count == len(r.ring) { // blocks smaller than the window needs: the oldest goes
		o := r.ring[r.head]
		r.totalSq, r.totalN = r.totalSq-o.sq, r.totalN-int64(o.n)
		r.head = (r.head + 1) % len(r.ring)
		r.count--
	}
	r.ring[(r.head+r.count)%len(r.ring)] = roomBlock{sq: sq, n: int32(len(s))}
	r.count++
	r.totalSq, r.totalN = r.totalSq+sq, r.totalN+int64(len(s))
	for r.count > 1 { // the window: the last roomWindowSamp, the rest goes
		o := r.ring[r.head]
		if r.totalN-int64(o.n) < roomWindowSamp {
			break
		}
		r.totalSq, r.totalN = r.totalSq-o.sq, r.totalN-int64(o.n)
		r.head = (r.head + 1) % len(r.ring)
		r.count--
	}
	r.mu.Unlock()
}

// level is the window's mean power as dBFS, rounded to 1 dB, and whether
// the window is full.
func (r *roomLevel) level() (int, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.totalN < roomWindowSamp {
		return 0, false
	}
	if r.totalSq <= 0 {
		return roomFloorDB, true
	}
	db := 10 * math.Log10(float64(r.totalSq)/float64(r.totalN)/(32768*32768))
	return max(int(math.Round(db)), roomFloorDB), true
}

// show is the reporter's reading for the status page (none while paused).
func (r *roomLevel) show(v int, ok bool) {
	r.mu.Lock()
	r.cur, r.curOK = v, ok
	r.mu.Unlock()
}

// reading is the last reading, if there is one now.
func (r *roomLevel) reading() (int, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.cur, r.curOK
}

// roomAction is what one look of the reporter decided.
type roomAction struct {
	Send  bool
	Value int    // the reading (the value to send when Send)
	Live  bool   // a reading exists now (the status page may show Value)
	Log   string // the line to log ("" = none)
}

// roomReporter decides what goes to Home Assistant: the throttling rule,
// the pause after a mute or a sound, and one log line per start or stop.
// Pure logic on a clock the caller provides, for the tests.
type roomReporter struct {
	sent      bool
	last      int       // the last value sent
	at        time.Time // when
	active    bool      // has a reading (the log line's state)
	holdUntil time.Time // the window refills until then
	fed       uint64    // the fed counter at the last look
	seenFed   bool      // after the first look
}

// tick is one look. v is the window's level (ok: a full window), why the
// reason there is no reading ("" = none: "muted", "the clock plays", ...),
// now the time.
func (rp *roomReporter) tick(v int, ok bool, why string, now time.Time) roomAction {
	if why != "" {
		rp.holdUntil = now.Add(roomHold)
		if rp.active {
			rp.active = false
			return roomAction{Value: rp.last, Log: "paused (" + why + ")"} // the line says what the last value was
		}
		return roomAction{}
	}
	if !ok || now.Before(rp.holdUntil) {
		return roomAction{}
	}
	var a roomAction
	a.Live = true
	if !rp.active {
		rp.active = true
		a.Log = "reporting"
	}
	if rp.sent {
		d := v - rp.last
		if d < 0 {
			d = -d
		}
		if d < roomStepDB || now.Sub(rp.at) < roomEvery { // wobble, or too soon
			a.Value = rp.last
			return a
		}
	}
	rp.last, rp.at, rp.sent = v, now, true
	a.Send, a.Value = true, v
	return a
}

// roomPlaying is onMic's "sounding" rule (main.go): the clock's own sound
// is in the microphones then. Sendspin's lock comes first: not under d.mu.
func (d *daemon) roomPlaying() bool {
	ss := d.sendspin != nil && d.sendspin.Playing()
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.st == stResponding || d.alarm != nil || d.media != nil || d.announcing || ss
}

// roomLook is one examination of the room: why there is no reading (off,
// muted, no microphone blocks, the clock plays), then the reporter's rule,
// its log line and the value to Home Assistant. runRoomLevel every roomTick.
func (d *daemon) roomLook(rp *roomReporter, now time.Time) roomAction {
	r := &d.roomLvl
	n := r.fed.Load()
	v, ok := r.level()
	why := ""
	switch {
	case !r.on.Load():
		why = "switched off"
	case d.isMuted():
		why = "muted"
	case rp.seenFed && n == rp.fed:
		why = "no microphone blocks"
	case d.roomPlaying():
		why = "the clock plays"
	}
	rp.seenFed, rp.fed = true, n
	if why != "" {
		r.reset() // the window refills once there is something to measure
	}
	a := rp.tick(v, ok, why, now)
	r.show(a.Value, a.Live)
	if a.Log != "" {
		d.log.Info("room sound level: "+a.Log, "db", a.Value)
	}
	if a.Send && d.hw.roomDB != nil {
		d.hw.roomDB.Set(float32(a.Value))
	}
	return a
}

// runRoomLevel is the reporter: every roomTick a look at the window, and a
// value to Home Assistant only as roomReporter says.
func (d *daemon) runRoomLevel(ctx context.Context) {
	t := time.NewTicker(roomTick)
	defer t.Stop()
	var rp roomReporter
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		d.roomLook(&rp, time.Now())
	}
}

// setRoomLevel is the Home Assistant switch: the setting is written on a
// change only (one config write per change, like the Wake sound switch;
// the store skips an unchanged file).
func (d *daemon) setRoomLevel(v bool) {
	if d.cfg.Get().Voice.RoomLevel != v {
		// at once in memory; its saver writes it 2 s later (switchSavers: an
		// automation toggling it is one write per window, not one per toggle)
		d.cfg.Apply(func(c *config.Config) { c.Voice.RoomLevel = v })
		d.sw.roomLevel.Set(v)
	}
	d.syncRoomLevel()
}

// syncRoomLevel follows the setting into the feed's gate and the switch
// (start, ApplyConfig, the switch itself).
func (d *daemon) syncRoomLevel() {
	v := d.cfg.Get().Voice.RoomLevel
	d.roomLvl.setOn(v)
	if d.hw.roomSwitch != nil {
		d.hw.roomSwitch.Set(v)
	}
}

// buildRoomLevel is the sensor and its switch (buildPeripherals). The sensor
// exists on every clock (Home Assistant's entity list is fixed at connect)
// and reads unknown until the first value: the esphome library can say
// "never measured" but not take a value back, so muting or switching off
// keeps the last one in HA (until a restart).
func (d *daemon) buildRoomLevel() (*esphome.Sensor, *esphome.Switch) {
	d.hw.roomDB = &esphome.Sensor{Base: esphome.Base{ObjectID: "room_sound_level", Name: "Room sound level",
		Icon: "mdi:waveform"},
		Unit: "dBFS", StateClass: esphome.StateClassMeasurement, Decimals: 0}
	d.hw.roomSwitch = &esphome.Switch{Base: esphome.Base{ObjectID: "room_level", Name: "Room sound level",
		Category: esphome.CategoryConfig, Icon: "mdi:waveform"}}
	d.hw.roomSwitch.OnCommand = func(v bool) { d.setRoomLevel(v) }
	d.syncRoomLevel()
	return d.hw.roomDB, d.hw.roomSwitch
}
