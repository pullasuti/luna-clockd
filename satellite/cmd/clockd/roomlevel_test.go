package main

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"math"
	"os"
	"strings"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/localmic"
	"lenovo-satellite/internal/output"
)

// roomSine is n samples of a sine at the mic rate with the given peak
// amplitude (int16 counts), continuing from *phase (samples).
func roomSine(amp float64, hz float64, n int, phase *float64) []int16 {
	out := make([]int16, n)
	for i := range out {
		out[i] = int16(math.Round(amp * math.Sin(2*math.Pi*hz*(*phase)/localmic.Rate)))
		*phase++
	}
	return out
}

// roomSeconds feeds s seconds of 10 ms blocks from next.
func roomSeconds(r *roomLevel, s float64, next func() []int16) {
	for blocks := int(math.Round(s * 100)); blocks > 0; blocks-- {
		r.feed(next())
	}
}

// roomDBFS is a sine's level by the formula the sensor uses: mean power
// amp^2/2 over full scale, in dB.
func roomDBFS(amp float64) int {
	return int(math.Round(10 * math.Log10(amp*amp/2/(32768*32768))))
}

// TestRoomLevelDBFS: a known sine, silence (the floor) and the 5 s window.
func TestRoomLevelDBFS(t *testing.T) {
	var r roomLevel
	blk := roomSine(32767, 997, 160, new(float64))
	// off: nothing is measured
	r.feed(blk)
	if r.fed.Load() != 0 {
		t.Fatalf("fed %d blocks while off", r.fed.Load())
	}
	if _, ok := r.level(); ok {
		t.Error("a reading while off")
	}
	r.setOn(true)
	for _, c := range []struct {
		amp float64
		hz  float64
	}{{32767, 997}, {3276.7, 440}, {327.67, 3000}} {
		var phase float64
		next := func() []int16 { return roomSine(c.amp, c.hz, 160, &phase) }
		r.reset()
		roomSeconds(&r, 4.99, next)
		if v, ok := r.level(); ok {
			t.Errorf("amp %v: a reading from a partial window: %d", c.amp, v)
		}
		r.feed(next()) // the window is full (5 s)
		v, ok := r.level()
		if want := roomDBFS(c.amp); !ok || v != want {
			t.Errorf("amp %v: %d dBFS (ok %v), want %d", c.amp, v, ok, want)
		}
		if c.amp == 32767 && (v != -3) {
			t.Errorf("a full-scale sine reads %d dBFS, want -3", v)
		}
	}
	// the window: 5 s, no more. Half a second of the sine still in it with
	// silence around it, then silence only: the floor.
	var phase float64
	r.reset()
	roomSeconds(&r, 5, func() []int16 { return roomSine(32767, 997, 160, &phase) })
	silent := make([]int16, 160)
	roomSeconds(&r, 4.5, func() []int16 { return silent })
	if v, _ := r.level(); v != -13 { // 10*log10(0.5 s of 0.5 over 5 s) = -13
		t.Errorf("4.5 s into silence: %d dBFS, want -13 (half a second of the sine left)", v)
	}
	roomSeconds(&r, 0.6, func() []int16 { return silent })
	if v, ok := r.level(); !ok || v != roomFloorDB {
		t.Errorf("silence: %d dBFS (ok %v), want the floor %d", v, ok, roomFloorDB)
	}
	// a long run: the ring keeps the window by samples, nothing grows
	roomSeconds(&r, 60, func() []int16 { return silent })
	r.mu.Lock()
	n, count := r.totalN, r.count
	r.mu.Unlock()
	if n != roomWindowSamp || count != 500 {
		t.Errorf("after 60 s: %d samples in %d blocks, want %d in 500", n, count, roomWindowSamp)
	}
	// odd block sizes (another source's hop): still the last 5 s by samples
	r.reset()
	phase = 0
	for i := 0; i < 1000; i++ { // 1000 x 8 ms = 8 s of a sine at -3 dBFS
		r.feed(roomSine(32767, 997, 128, &phase))
	}
	if v, ok := r.level(); !ok || v != -3 {
		t.Errorf("8 ms blocks: %d dBFS (ok %v), want -3", v, ok)
	}
	r.mu.Lock()
	n = r.totalN
	r.mu.Unlock()
	if n < roomWindowSamp || n >= roomWindowSamp+128 {
		t.Errorf("8 ms blocks: %d samples in the window, want %d..%d", n, roomWindowSamp, roomWindowSamp+127)
	}
}

// TestRoomReporterRule: the first value goes at once; a change under 2 dB
// never goes, however long; one of 2 dB or more goes after a minute, then.
func TestRoomReporterRule(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	var rp roomReporter
	a := rp.tick(-50, true, "", t0)
	if !a.Send || a.Value != -50 || a.Log != "reporting" || !a.Live {
		t.Fatalf("the first value: %+v, want -50 sent with the start line", a)
	}
	for _, tc := range []struct {
		dt time.Duration
		v  int
	}{{roomTick, -49}, {roomEvery, -51}, {10 * roomEvery, -49}, {24 * time.Hour, -50}} {
		if a := rp.tick(tc.v, true, "", t0.Add(tc.dt)); a.Send || !a.Live || a.Log != "" || a.Value != -50 {
			t.Errorf("%v at %v: %+v, want nothing sent (wobble), the last value shown", tc.v, tc.dt, a)
		}
	}
	// exactly 2 dB: too soon before the minute
	if a := rp.tick(-48, true, "", t0.Add(roomEvery-roomTick)); a.Send {
		t.Error("-48 after 55 s: sent, want held until a minute")
	}
	a = rp.tick(-48, true, "", t0.Add(roomEvery))
	if !a.Send || a.Value != -48 || a.Log != "" {
		t.Errorf("-48 at a minute: %+v, want sent without a line", a)
	}
	// 1 dB from the new last value (-48) is wobble again; a 3 dB change
	// half a minute after that send waits for its minute
	if a := rp.tick(-49, true, "", t0.Add(2*roomEvery)); a.Send {
		t.Error("-49 from -48: sent, want wobble")
	}
	if a := rp.tick(-51, true, "", t0.Add(roomEvery+30*time.Second)); a.Send {
		t.Error("-51 30 s after the last send: sent, want held until a minute")
	}
	if a := rp.tick(-51, true, "", t0.Add(2*roomEvery)); !a.Send || a.Value != -51 {
		t.Errorf("-51 at 2 minutes: %+v, want sent", a)
	}
	if a := rp.tick(-50, true, "", t0.Add(10*roomEvery)); a.Send {
		t.Error("-50 from -51: sent, want wobble")
	}
	// no full window: no reading, nothing shown, reporting stays on
	if a := rp.tick(0, false, "", t0.Add(11*roomEvery)); a.Send || a.Live || a.Log != "" {
		t.Errorf("no window: %+v, want nothing", a)
	}
}

// TestRoomReporterPause: a mute or a sound holds the last value, with one
// line when reporting stops and one when it returns; a look with no reading
// before anything was reported logs nothing (the default, off, is silent).
func TestRoomReporterPause(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	var rp roomReporter
	rp.tick(-50, true, "", t0)
	a := rp.tick(-40, true, "the clock plays", t0.Add(roomTick))
	if a.Send || a.Live || a.Log != "paused (the clock plays)" {
		t.Errorf("the clock plays: %+v, want held, one stop line", a)
	}
	for i := 2; i < 5; i++ { // the sound goes on: no line per look, nothing sent
		if a := rp.tick(-20, true, "the clock plays", t0.Add(time.Duration(i)*roomTick)); a.Send || a.Live || a.Log != "" {
			t.Fatalf("look %d while playing: %+v", i, a)
		}
	}
	// the sound ended after the look at 4 ticks (so the hold runs until 4
	// ticks + roomHold = 30 s, 10 s after the last value went out): no
	// reading before that, then reporting again, too soon to send
	end := t0.Add(4 * roomTick)
	if a := rp.tick(-20, true, "", end.Add(roomTick)); a.Live {
		t.Errorf("a tick after the sound: %+v, want held while the window refills", a)
	}
	a = rp.tick(-45, true, "", end.Add(roomHold))
	if !a.Live || a.Log != "reporting" || a.Send {
		t.Errorf("the hold over: %+v, want reporting (30 s after the last value is too soon to send)", a)
	}
	a = rp.tick(-45, true, "", t0.Add(roomEvery+roomTick))
	if !a.Send || a.Value != -45 || a.Log != "" {
		t.Errorf("a minute after the last value: %+v, want -45 sent without a line", a)
	}
	// muted: the same, named
	a = rp.tick(-45, true, "muted", t0.Add(roomEvery+2*roomTick))
	if a.Log != "paused (muted)" || a.Send || a.Live {
		t.Errorf("muted: %+v", a)
	}
	if a := rp.tick(-45, true, "muted", t0.Add(roomEvery+3*roomTick)); a.Log != "" {
		t.Errorf("still muted: %+v, want no second line", a)
	}
	// off or muted before anything was reported: no line at all
	for _, why := range []string{"switched off", "muted", "no microphone blocks"} {
		var rp2 roomReporter
		if a := rp2.tick(0, false, why, t0); a.Log != "" || a.Live || a.Send {
			t.Errorf("%s before any value: %+v, want silence", why, a)
		}
	}
}

// roomRig is a daemon with the peripherals and a log buffer, as main.go
// builds them, for the switch, the status and the reporter's looks.
func roomRig(t *testing.T) (*daemon, *bytes.Buffer, string) {
	t.Helper()
	d := statusDaemon(t, board.Luna)
	buf := &bytes.Buffer{}
	log := slog.New(slog.NewTextHandler(buf, nil))
	d.log = log
	d.out = output.New(log)
	d.ents = esphome.NewEntities()
	if err := d.ents.Add(d.buildPeripherals()...); err != nil {
		t.Fatal(err)
	}
	d.initSavers() // the switch's saver (setRoomLevel), as at start-up
	buf.Reset()    // the peripherals' own start-up lines are not the reporter's
	return d, buf, d.cfg.Path
}

// TestRoomLevelJSON: the config file and API carry the setting under its
// name, off unless set.
func TestRoomLevelJSON(t *testing.T) {
	b, err := json.Marshal(config.Voice{RoomLevel: true})
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(b), `"room_level":true`) {
		t.Errorf("json %s lacks room_level", b)
	}
	var back config.Voice
	if err := json.Unmarshal(b, &back); err != nil || !back.RoomLevel {
		t.Errorf("round trip: %+v %v", back, err)
	}
	b, _ = json.Marshal(config.Voice{})
	if !strings.Contains(string(b), `"room_level":false`) {
		t.Errorf("defaults: %s", b)
	}
}

// TestRoomLevelSwitch: the entities, and the switch's round trip: the
// setting is saved once per change, the feed's gate and the switch follow
// it, from HA's switch and from the web UI's save alike.
func TestRoomLevelSwitch(t *testing.T) {
	r := newProfileRig(t)
	d, b := r.d, r.b
	d.initSavers()
	db, sw := d.hw.roomDB, d.hw.roomSwitch
	if db == nil || sw == nil {
		t.Fatal("no room sound level entities")
	}
	if db.ObjectID != "room_sound_level" || db.Name != "Room sound level" || db.Unit != "dBFS" || db.Decimals != 0 || db.StateClass != esphome.StateClassMeasurement {
		t.Errorf("sensor: %q %q %q %v", db.ObjectID, db.Name, db.Unit, db.StateClass)
	}
	if sw.ObjectID != "room_level" || sw.Name != "Room sound level" || sw.Category != esphome.CategoryConfig {
		t.Errorf("switch: %q %q %v", sw.ObjectID, sw.Name, sw.Category)
	}
	if sw.Get() || d.roomLvl.on.Load() || d.cfg.Get().Voice.RoomLevel {
		t.Error("on by default")
	}
	blk := roomSine(32767, 997, 160, new(float64))
	d.roomLvl.feed(blk)
	if d.roomLvl.fed.Load() != 0 {
		t.Error("measured while off")
	}
	// HA turns it on: the gate opens and the switch shows on at once; the
	// write waits for its saver (2 s), then one write
	before := mtime(d.cfg.Path)
	sw.OnCommand(true)
	if !d.cfg.Get().Voice.RoomLevel || !d.roomLvl.on.Load() || !sw.Get() {
		t.Errorf("on: config %v gate %v switch %v", d.cfg.Get().Voice.RoomLevel, d.roomLvl.on.Load(), sw.Get())
	}
	if !mtime(d.cfg.Path).Equal(before) {
		t.Error("written at once: the saver should hold it for its 2 s")
	}
	d.sw.flush()
	if mtime(d.cfg.Path).Equal(before) {
		t.Error("the setting was not saved")
	}
	data, err := os.ReadFile(d.cfg.Path)
	if err != nil || !strings.Contains(string(data), `"room_level": true`) {
		t.Errorf("file: %v %s", err, data)
	}
	// the same value again: nothing written
	after := mtime(d.cfg.Path)
	sw.OnCommand(true)
	if !mtime(d.cfg.Path).Equal(after) {
		t.Error("an unchanged setting rewrote the config")
	}
	d.roomLvl.feed(blk)
	if d.roomLvl.fed.Load() != 1 {
		t.Errorf("fed %d blocks while on, want 1", d.roomLvl.fed.Load())
	}
	// the page's save (ApplyConfig) with the setting off: gate and switch follow
	c := d.cfg.Get()
	c.Voice.RoomLevel = false
	if err := b.ApplyConfig(c); err != nil {
		t.Fatal(err)
	}
	if d.roomLvl.on.Load() || sw.Get() || d.cfg.Get().Voice.RoomLevel {
		t.Error("off through ApplyConfig: the gate or the switch stayed on")
	}
	d.roomLvl.feed(blk)
	if d.roomLvl.fed.Load() != 1 {
		t.Error("measured after the page switched it off")
	}
	c.Voice.RoomLevel = true
	if err := b.ApplyConfig(c); err != nil {
		t.Fatal(err)
	}
	if !d.roomLvl.on.Load() || !sw.Get() {
		t.Error("on through ApplyConfig: the gate or the switch stayed off")
	}
	// the sensor itself: unknown (never set) until a value was sent
	if db.Get() != 0 {
		t.Errorf("the sensor reads %v before anything was sent", db.Get())
	}
}

// TestRoomLevelStatus: /api/status has room_level (the switch) always and
// room_level_db only while the setting is on and there is a reading.
func TestRoomLevelStatus(t *testing.T) {
	d := statusDaemon(t, board.Luna)
	d.buildPeripherals()
	b := &webBackend{d: d, tk: d.tk}
	s := b.Status()
	if on, ok := s["room_level"].(bool); !ok || on {
		t.Errorf("room_level %v, want false", s["room_level"])
	}
	if _, has := s["room_level_db"]; has {
		t.Error("room_level_db while off")
	}
	d.roomLvl.setOn(true)
	d.roomLvl.show(-47, true)
	s = b.Status()
	if on, ok := s["room_level"].(bool); !ok || !on {
		t.Errorf("room_level %v, want true", s["room_level"])
	}
	if v, ok := s["room_level_db"].(int); !ok || v != -47 {
		t.Errorf("room_level_db %v (%T), want -47", s["room_level_db"], s["room_level_db"])
	}
	d.roomLvl.show(0, false) // muted, playing: no reading now
	if _, has := b.Status()["room_level_db"]; has {
		t.Error("room_level_db without a reading")
	}
}

// TestRoomLook: the reporter's looks on a daemon: silent while off or
// without microphones, one line when reporting starts and when a sound or
// a mute stops it, the value in the sensor, and the hold after a pause. The
// mic delivers blocks between two looks (look feeds one, as the running
// source would); only the "no microphone blocks" look goes without.
func TestRoomLook(t *testing.T) {
	d, buf, _ := roomRig(t)
	t0 := time.Unix(1_700_000_000, 0)
	var rp roomReporter
	db := d.hw.roomDB
	b := &webBackend{d: d, tk: d.tk}
	loud := roomSine(32767, 997, 160, new(float64))
	quiet := roomSine(3276.7, 440, 160, new(float64))
	look := func(at time.Time) roomAction {
		d.roomLvl.feed(loud)
		return d.roomLook(&rp, at)
	}
	statusDB := func() (any, bool) { v, ok := b.Status()["room_level_db"]; return v, ok }
	// off: nothing, and no line (the default on every clock)
	if a := look(t0); a.Live || a.Send || a.Log != "" || buf.Len() != 0 {
		t.Fatalf("off: %+v, log %q", a, buf.String())
	}
	// on, but no microphone blocks (the sources stop within a second of a
	// mute; none run here): nothing, no line before anything was reported
	d.setRoomLevel(true)
	d.roomLook(&rp, t0.Add(roomTick)) // the first look has nothing to compare with
	if a := d.roomLook(&rp, t0.Add(2*roomTick)); a.Live || a.Log != "" || buf.Len() != 0 {
		t.Errorf("no blocks: %+v, log %q", a, buf.String())
	}
	// blocks: the window fills, the first value goes out with the start line
	roomSeconds(&d.roomLvl, 4, func() []int16 { return loud })
	if a := look(t0.Add(3 * roomTick)); a.Live || a.Send {
		t.Errorf("a partial window: %+v", a)
	}
	roomSeconds(&d.roomLvl, 1.1, func() []int16 { return loud })
	a := look(t0.Add(4 * roomTick))
	if !a.Send || a.Value != -3 || a.Log != "reporting" || db.Get() != -3 {
		t.Errorf("a full window: %+v, sensor %v", a, db.Get())
	}
	if v, ok := statusDB(); !ok || v != -3 {
		t.Errorf("status room_level_db %v, want -3", v)
	}
	// the clock answers: its own speaker is in the microphones
	d.mu.Lock()
	d.st = stResponding
	d.mu.Unlock()
	if a := look(t0.Add(5 * roomTick)); a.Send || a.Live || a.Log != "paused (the clock plays)" || a.Value != -3 {
		t.Errorf("responding: %+v", a)
	}
	if db.Get() != -3 {
		t.Errorf("the sensor changed while the clock plays: %v", db.Get())
	}
	if _, has := statusDB(); has {
		t.Error("status room_level_db while the clock plays")
	}
	// the reply ended: the window was emptied, it fills again while the
	// hold runs (to the look that saw the sound + roomHold); then
	// reporting again, too soon to send
	d.mu.Lock()
	d.st = stIdle
	d.mu.Unlock()
	roomSeconds(&d.roomLvl, 5, func() []int16 { return loud })
	if a := look(t0.Add(6 * roomTick)); a.Live {
		t.Errorf("a tick after the sound: %+v, want held", a)
	}
	a = look(t0.Add(5*roomTick + roomHold))
	if !a.Live || a.Log != "reporting" || a.Send {
		t.Errorf("the hold over: %+v", a)
	}
	// muted: one line, no reading
	d.mu.Lock()
	d.muted = true
	d.mu.Unlock()
	if a := look(t0.Add(5*roomTick + roomHold + roomTick)); a.Log != "paused (muted)" || a.Live {
		t.Errorf("muted: %+v", a)
	}
	if _, has := statusDB(); has {
		t.Error("status room_level_db while muted")
	}
	// unmuted into a quieter room: the window refills, the hold runs, and a
	// minute after the last value the new one goes out with the start line
	d.mu.Lock()
	d.muted = false
	d.mu.Unlock()
	roomSeconds(&d.roomLvl, 5, func() []int16 { return quiet })
	d.roomLvl.feed(quiet)
	a = d.roomLook(&rp, t0.Add(7*roomTick+roomHold+roomEvery))
	if !a.Send || a.Value != -23 || a.Log != "reporting" || db.Get() != -23 {
		t.Errorf("unmuted: %+v, sensor %v", a, db.Get())
	}
	// the mic stops without a mute (a failed source): the blocks stop
	if a := d.roomLook(&rp, t0.Add(8*roomTick+roomHold+roomEvery)); a.Log != "paused (no microphone blocks)" {
		t.Errorf("no blocks: %+v", a)
	}
	// reporting again (the hold of that pause over), then switched off
	// while reporting: one line, then silence
	roomSeconds(&d.roomLvl, 5, func() []int16 { return quiet })
	look(t0.Add(9*roomTick + roomHold + roomEvery)) // held
	if a := look(t0.Add(8*roomTick + 2*roomHold + roomEvery)); a.Log != "reporting" {
		t.Errorf("the hold over, again: %+v", a)
	}
	d.setRoomLevel(false)
	if a := look(t0.Add(9*roomTick + 2*roomHold + roomEvery)); a.Log != "paused (switched off)" {
		t.Errorf("off: %+v", a)
	}
	if a := look(t0.Add(10*roomTick + 2*roomHold + roomEvery)); a.Log != "" {
		t.Errorf("still off: %+v", a)
	}
	lines := logLines(buf)
	want := []string{"room sound level: reporting", "paused (the clock plays)", "room sound level: reporting",
		"paused (muted)", "room sound level: reporting", "paused (no microphone blocks)", "room sound level: reporting",
		"paused (switched off)"}
	if len(lines) != len(want) {
		t.Fatalf("%d lines, want %d:\n%s", len(lines), len(want), buf.String())
	}
	for i, l := range lines {
		if !strings.Contains(l, want[i]) {
			t.Errorf("line %d: %q, want %q", i, l, want[i])
		}
	}
}

// TestRoomPlaying: the reporter's rule is onMic's: a reply, an alarm, media
// and an announcement count; the chime of an idle clock does not.
func TestRoomPlaying(t *testing.T) {
	d, _, _ := roomRig(t)
	if d.roomPlaying() {
		t.Error("idle: playing")
	}
	d.mu.Lock()
	d.st = stResponding
	d.mu.Unlock()
	if !d.roomPlaying() {
		t.Error("responding: not playing")
	}
	d.mu.Lock()
	d.st, d.media = stIdle, &output.Voice{}
	d.mu.Unlock()
	if !d.roomPlaying() {
		t.Error("media: not playing")
	}
	d.mu.Lock()
	d.media, d.announcing = nil, true
	d.mu.Unlock()
	if !d.roomPlaying() {
		t.Error("announcing: not playing")
	}
	d.mu.Lock()
	d.announcing, d.alarm = false, &output.Voice{}
	d.mu.Unlock()
	if !d.roomPlaying() {
		t.Error("alarm: not playing")
	}
}

// BenchmarkRoomLevelFeed is the mic path's cost per 10 ms block (160
// samples) while the setting is on.
func BenchmarkRoomLevelFeed(b *testing.B) {
	var r roomLevel
	r.setOn(true)
	blk := roomSine(32767, 997, 160, new(float64))
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		r.feed(blk)
	}
}
