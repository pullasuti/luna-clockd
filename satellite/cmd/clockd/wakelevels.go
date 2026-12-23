package main

import (
	"log/slog"
	"math"
)

// Each wake word attempt also records how loud the microphone was, at two
// points: the raw signal (before noise suppression and automatic gain) and
// what the wake word models get. The level floor (wakefloor.go) uses the raw
// one: the models score a quiet sound in a quiet room as high as a voice,
// because the processing in front of them evens the level out, while the raw
// level tells them apart. Design, field names and the first measurements:
// GitHub #7 / PR #9 (rensw90).

// levelStat is the microphone level around an attempt, RMS in dBFS, of the
// signal above 150 Hz (wakeHP).
type levelStat struct {
	LoudDB  float64 `json:"loud_db"`  // loudest 50 ms of the last second
	MeanDB  float64 `json:"mean_db"`  // the full last second
	FloorDB float64 `json:"floor_db"` // the room: the quiet frames of the last four seconds
	SNRDB   float64 `json:"snr_db"`   // loud over floor, the number the clocks vote with
}

// wakeLevels is what the microphone heard at the highest score of an attempt.
type wakeLevels struct {
	// Clean is the signal the wake word models get: after the noise
	// suppression and automatic gain, and after the mic gain setting.
	Clean *levelStat `json:"clean,omitempty"`
	// Raw is the signal before all of those, the one the wake vote measures.
	// Only our own microphone sources give it (not the vendor's).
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
// ok is false while less than a second is known (snr is 0 then).
func (l *wakeLevel) stat() (st levelStat, ok bool) {
	loud, mean, room, ok := l.window()
	if !ok {
		return st, false
	}
	return levelStat{
		LoudDB:  meanSquareDBFS(loud),
		MeanDB:  meanSquareDBFS(mean),
		FloorDB: meanSquareDBFS(room),
		SNRDB:   math.Round(snrDB(loud, room)*10) / 10,
	}, true
}

// meanSquareDBFS is a frame's mean square (of 16-bit samples) as dBFS.
func meanSquareDBFS(ms float64) float64 { return dbfs(math.Sqrt(ms) / 32768) }

// levelsNow is what the microphone heard in the last seconds (nil: nothing
// yet). It runs on the mic goroutine, under micMu like the meters' feeds.
func (d *daemon) levelsNow() *wakeLevels {
	lv := &wakeLevels{}
	if st, ok := d.cleanLvl.stat(); ok {
		lv.Clean = &st
	}
	// wakeLvl holds the raw blocks while one of our own sources runs
	// (feedRaw); with the vendor's it gets the same packets as cleanLvl
	if d.lvlRaw.Load() {
		if st, ok := d.wakeLvl.stat(); ok {
			lv.Raw = &st
			if d.mic != nil {
				if l := d.mic.tapTarget(); l != nil {
					lv.HeadroomDB = math.Round(l.HeadroomDB()*10) / 10
				}
			}
		}
	}
	if lv.Clean == nil && lv.Raw == nil {
		return nil
	}
	return lv
}

// note keeps what the microphone heard at the highest score of the attempt
// so far: a near miss is reported after its score fell back, and the word
// may have left the last second by then. Call it before track.
func (n *nearMiss) note(score, floor float64, levels func() *wakeLevels) {
	if score >= floor*0.4 && (!n.active || score > n.peak) {
		n.levels = levels()
	}
}
