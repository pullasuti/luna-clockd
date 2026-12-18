package main

import (
	"log/slog"
	"math"
	"slices"
	"sync"
)

// Measuring build: each wake word attempt also records how loud the
// microphone was. The numbers must show whether a minimum sound level can
// tell a spoken wake word from a quiet room that scores high. Nothing here
// changes what the clock does.

// levelStat is the microphone level around an attempt, RMS in dBFS.
type levelStat struct {
	LoudDB  float64 `json:"loud_db"`  // loudest 50 ms of the last second
	MeanDB  float64 `json:"mean_db"`  // the full last second
	FloorDB float64 `json:"floor_db"` // the room: the quiet frames of the last four seconds
	SNRDB   float64 `json:"snr_db"`   // loud over floor, the number the clocks vote with
}

// wakeLevels is what the microphone heard at the highest score of an attempt.
type wakeLevels struct {
	// Clean is the signal the wake word models get: after the canceller's
	// noise suppression and automatic gain, and after the mic gain setting.
	Clean *levelStat `json:"clean,omitempty"`
	// Raw is the signal the canceller gets, before all of those. Only our
	// own microphone sources give it.
	Raw *levelStat `json:"raw,omitempty"`
	// HeadroomDB is how far the automatic headroom had the capture gain down
	// (<= 0): Raw reads that much lower than the room was.
	HeadroomDB float64 `json:"headroom_db"`
}

// LogValue puts the levels on a log line as levels.raw.loud_db=...: the
// history keeps 50 attempts, the log keeps more.
func (w *wakeLevels) LogValue() slog.Value {
	if w == nil {
		return slog.GroupValue()
	}
	var attrs []slog.Attr
	if w.Clean != nil {
		attrs = append(attrs, w.Clean.logGroup("clean"))
	}
	if w.Raw != nil {
		attrs = append(attrs, w.Raw.logGroup("raw"))
	}
	return slog.GroupValue(append(attrs, slog.Float64("headroom_db", w.HeadroomDB))...)
}

func (s levelStat) logGroup(name string) slog.Attr {
	return slog.Group(name, "loud_db", s.LoudDB, "mean_db", s.MeanDB, "floor_db", s.FloorDB, "snr_db", s.SNRDB)
}

// stat gives the levels of the last seconds, from the same frames as snr.
// ok is false when less than a second is known (snr is 0 then).
func (l *wakeLevel) stat() (st levelStat, ok bool) {
	const lastSecond = 20 // frames
	if l.count < lastSecond {
		return st, false
	}
	var buf [len(l.ring)]float64
	frames := buf[:0]
	var loud, sum float64
	for i := 1; i <= l.count; i++ {
		v := l.ring[(l.pos-i+len(l.ring))%len(l.ring)]
		frames = append(frames, v)
		if i <= lastSecond {
			loud = max(loud, v)
			sum += v
		}
	}
	slices.Sort(frames)
	floor := frames[len(frames)/5]
	return levelStat{
		LoudDB:  meanSquareDBFS(loud),
		MeanDB:  meanSquareDBFS(sum / lastSecond),
		FloorDB: meanSquareDBFS(floor),
		SNRDB:   math.Round(10*math.Log10((loud+1)/(floor+1))*10) / 10,
	}, true
}

// meanSquareDBFS is a frame's mean square (of 16-bit samples) as dBFS.
func meanSquareDBFS(ms float64) float64 { return dbfs(math.Sqrt(ms) / 32768) }

// rawLevel is wakeLevel on the canceller's input. The capture loop feeds it
// while a detection can run on another goroutine (a microphone source switch
// can briefly overlap two), hence the lock.
type rawLevel struct {
	mu  sync.Mutex
	lvl wakeLevel
}

func (r *rawLevel) feed(s []int16) {
	r.mu.Lock()
	r.lvl.feed(s)
	r.mu.Unlock()
}

// reset forgets what was heard: the source that fed it has ended.
func (r *rawLevel) reset() {
	r.mu.Lock()
	r.lvl = wakeLevel{}
	r.mu.Unlock()
}

func (r *rawLevel) stat() (levelStat, bool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.lvl.stat()
}

// levelsNow is what the microphone heard in the last seconds (nil: nothing
// yet). It runs on the mic goroutine.
func (d *daemon) levelsNow() *wakeLevels {
	lv := &wakeLevels{}
	if st, ok := d.wakeLvl.stat(); ok {
		lv.Clean = &st
	}
	if st, ok := d.rawLvl.stat(); ok {
		lv.Raw = &st
		if d.mic != nil {
			if l := d.mic.tapTarget(); l != nil {
				lv.HeadroomDB = math.Round(l.HeadroomDB()*10) / 10
			}
		}
	}
	if lv.Clean == nil && lv.Raw == nil {
		return nil
	}
	return lv
}

// note keeps what the microphone heard at the highest score of the attempt
// so far. A near miss is reported after its score fell back, and the word
// may have left the last second by then. Call it before track.
func (n *nearMiss) note(score, floor float64, levels func() *wakeLevels) {
	if score >= floor*0.4 && (!n.active || score > n.peak) {
		n.levels = levels()
	}
}
