package main

import (
	"encoding/json"
	"log/slog"
	"math"
	"strings"
	"testing"
)

func levelTone(amp float64, n int) []int16 {
	s := make([]int16, n)
	for i := range s {
		s[i] = int16(amp * math.Sin(float64(i)*0.3)) // ~760 Hz: the 150 Hz high-pass keeps it
	}
	return s
}

// roomThenWord feeds 3 s of room and then 0.7 s of wake word, 10x the
// amplitude. A sine of amplitude A has an RMS of A/sqrt(2).
func roomThenWord(feed func([]int16), roomAmp float64) {
	feed(levelTone(roomAmp, 16000*3))
	feed(levelTone(roomAmp*10, 16000*7/10))
}

func wantDB(t *testing.T, name string, got, want float64) {
	t.Helper()
	if math.Abs(got-want) > 0.3 {
		t.Errorf("%s %.1f dB, want about %.1f", name, got, want)
	}
}

// Less than a second of audio gives no levels (the vote's snr is 0 then too).
func TestWakeLevelStatNeedsASecond(t *testing.T) {
	var l wakeLevel
	l.feed(levelTone(100, wakeFrame*19))
	if _, ok := l.stat(); ok {
		t.Error("19 frames should give no levels")
	}
	l.feed(levelTone(100, wakeFrame))
	if _, ok := l.stat(); !ok {
		t.Error("20 frames should give levels")
	}
}

// The levels are RMS in dBFS: the loudest 50 ms and the mean of the last
// second, and the room (the quiet frames of the last four seconds).
func TestWakeLevelStatLevels(t *testing.T) {
	var l wakeLevel
	roomThenWord(l.feed, 100)
	st, ok := l.stat()
	if !ok {
		t.Fatal("no levels")
	}
	wantDB(t, "loud", st.LoudDB, -33.3)   // amplitude 1000
	wantDB(t, "floor", st.FloorDB, -53.3) // amplitude 100
	wantDB(t, "mean", st.MeanDB, -34.9)   // 0.7 s of word and 0.3 s of room
	wantDB(t, "snr", st.SNRDB, 20)
}

// The recorded signal-to-noise ratio is the number the clocks vote with.
func TestWakeLevelStatSNRIsTheVoteSNR(t *testing.T) {
	var l wakeLevel
	roomThenWord(l.feed, 100)
	st, _ := l.stat()
	if want := math.Round(l.snr()*10) / 10; st.SNRDB != want {
		t.Errorf("snr %v, the vote uses %v", st.SNRDB, want)
	}
}

// Digital silence gives a finite level: JSON can't hold -Inf.
func TestWakeLevelStatSilence(t *testing.T) {
	var l wakeLevel
	l.feed(make([]int16, 16000*2))
	st, ok := l.stat()
	if !ok || st.LoudDB != -100 || st.MeanDB != -100 || st.FloorDB != -100 || st.SNRDB != 0 {
		t.Errorf("silence: %+v ok %v, want -100 dB levels and snr 0", st, ok)
	}
	if _, err := json.Marshal(st); err != nil {
		t.Error(err)
	}
}

// Nothing heard yet: an event carries no levels.
func TestLevelsNowNothingHeard(t *testing.T) {
	if lv := (&daemon{}).levelsNow(); lv != nil {
		t.Errorf("levels %+v before any audio", lv)
	}
}

// The vendor's microphone source gives no raw signal: wakeLvl gets onMic's
// packets then, so only the level at the detector is known.
func TestLevelsNowWithoutTheRawSignal(t *testing.T) {
	d := &daemon{}
	roomThenWord(d.cleanLvl.feed, 1000)
	roomThenWord(d.wakeLvl.feed, 1000)
	lv := d.levelsNow()
	if lv == nil || lv.Clean == nil || lv.Raw != nil {
		t.Fatalf("levels %+v, want clean only", lv)
	}
	wantDB(t, "clean loud", lv.Clean.LoudDB, -13.3)
}

// Our own microphone sources feed wakeLvl the raw blocks (feedRaw): both
// levels are known, the raw one before the processing's gain.
func TestLevelsNowWithTheRawSignal(t *testing.T) {
	d := &daemon{}
	d.lvlRaw.Store(true)
	roomThenWord(d.cleanLvl.feed, 1000)
	roomThenWord(d.wakeLvl.feed, 100) // 20 dB quieter before the automatic gain
	lv := d.levelsNow()
	if lv == nil || lv.Clean == nil || lv.Raw == nil {
		t.Fatalf("levels %+v, want clean and raw", lv)
	}
	wantDB(t, "clean loud", lv.Clean.LoudDB, -13.3)
	wantDB(t, "raw loud", lv.Raw.LoudDB, -33.3)
	wantDB(t, "raw floor", lv.Raw.FloorDB, -53.3)
}

// onMic feeds the detector's level with the packet the models get (after
// the mic gain), on every source; wakeLvl keeps the raw blocks.
func TestOnMicFeedsTheCleanLevel(t *testing.T) {
	d := newLevelDaemon(t)
	d.lvlRaw.Store(true)
	for i := 0; i < 25; i++ { // 1.25 s: a second is known
		d.feedRaw(levelTone(100, wakeFrame))
		d.onMic(levelTone(1000, wakeFrame))
	}
	lv := d.levelsNow()
	if lv == nil || lv.Clean == nil || lv.Raw == nil {
		t.Fatalf("levels %+v, want clean and raw", lv)
	}
	wantDB(t, "clean loud", lv.Clean.LoudDB, -33.3)
	wantDB(t, "raw loud", lv.Raw.LoudDB, -53.3)
}

// noteMarked runs the scores through a near miss tracker the way onMic does;
// each call for levels is marked with the score it was asked at.
func noteMarked(n *nearMiss, floor float64, scores ...float64) (asked []float64) {
	for _, sc := range scores {
		n.note(sc, floor, func() *wakeLevels {
			asked = append(asked, sc)
			return &wakeLevels{HeadroomDB: sc}
		})
		n.track(sc, floor, -40)
	}
	return asked
}

// A near miss is reported after its score fell back, so it keeps the levels
// of its highest score.
func TestNearMissNotesLevelsAtThePeak(t *testing.T) {
	var n nearMiss
	noteMarked(&n, wakeNearMissFloor, 0.3, 0.7, 0.93, 0.6, 0.1)
	if n.levels == nil || n.levels.HeadroomDB != 0.93 {
		t.Fatalf("levels %+v, want those of score 0.93", n.levels)
	}
}

// A new attempt starts with its own levels, also when it stays below the
// peak of the attempt before.
func TestNearMissNotesNewAttempt(t *testing.T) {
	var n nearMiss
	noteMarked(&n, wakeNearMissFloor, 0.3, 0.93, 0.1)
	noteMarked(&n, wakeNearMissFloor, 0.6, 0.1)
	if n.levels == nil || n.levels.HeadroomDB != 0.6 {
		t.Fatalf("levels %+v, want those of score 0.6", n.levels)
	}
}

// Scores that are not part of an attempt cost nothing: no levels are taken.
func TestNearMissNotesNothingBelowTheAttemptFloor(t *testing.T) {
	var n nearMiss
	if asked := noteMarked(&n, wakeNearMissFloor, 0, 0.05, 0.19); len(asked) != 0 {
		t.Errorf("levels taken at scores %v", asked)
	}
}

// The history's JSON has no "levels" key for an event without levels.
func TestWakeEventJSONWithoutLevels(t *testing.T) {
	b, err := json.Marshal(wakeEvent{Kind: "near_miss"})
	if err != nil || strings.Contains(string(b), "levels") {
		t.Errorf("%s, err %v", b, err)
	}
}

// The history's JSON holds the levels per signal and the headroom next to
// them, under the names of the reporter's measurements (GitHub #7).
func TestWakeEventJSONWithLevels(t *testing.T) {
	b, err := json.Marshal(wakeEvent{Levels: &wakeLevels{
		Raw: &levelStat{LoudDB: -60.5, MeanDB: -62, FloorDB: -70, SNRDB: 9.5}, HeadroomDB: -3}})
	if err != nil {
		t.Fatal(err)
	}
	var got struct {
		Levels struct {
			Clean    map[string]float64 `json:"clean"`
			Raw      map[string]float64 `json:"raw"`
			Headroom *float64           `json:"headroom_db"`
		} `json:"levels"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	raw := got.Levels.Raw
	if raw["loud_db"] != -60.5 || raw["mean_db"] != -62 || raw["floor_db"] != -70 || raw["snr_db"] != 9.5 {
		t.Errorf("raw %v in %s", raw, b)
	}
	if got.Levels.Clean != nil || got.Levels.Headroom == nil || *got.Levels.Headroom != -3 {
		t.Errorf("clean or headroom wrong in %s", b)
	}
}

// The log line of an attempt holds the same levels (the history keeps 50
// attempts, the log keeps more), and nothing for an attempt without levels.
func TestWakeLevelsOnALogLine(t *testing.T) {
	var b strings.Builder
	log := slog.New(slog.NewTextHandler(&b, nil))
	log.Info("with", "levels", &wakeLevels{Raw: &levelStat{LoudDB: -60.5, SNRDB: 9.5}, HeadroomDB: -3})
	for _, want := range []string{"levels.raw.loud_db=-60.5", "levels.raw.snr_db=9.5", "levels.headroom_db=-3"} {
		if !strings.Contains(b.String(), want) {
			t.Errorf("%q not in %s", want, b.String())
		}
	}
	if strings.Contains(b.String(), "levels.clean") {
		t.Errorf("clean levels in %s", b.String())
	}
	b.Reset()
	var none *wakeLevels
	log.Info("without", "levels", none)
	if strings.Contains(b.String(), "levels") {
		t.Errorf("levels in %s", b.String())
	}
}
