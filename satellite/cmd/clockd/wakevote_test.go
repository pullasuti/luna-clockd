package main

import (
	"encoding/json"
	"io"
	"log/slog"
	"math"
	"math/rand/v2"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lenovo-satellite/internal/config"
)

// clearer wins; within 0.5 dB the score decides, then the id (the same
// answer on every clock)
func TestVoteClaimBetter(t *testing.T) {
	a := voteClaim{ID: "b", SNR: 20, Score: 0.9}
	if !a.better(voteClaim{ID: "a", SNR: 18, Score: 1}) {
		t.Error("2 dB clearer should win")
	}
	if !(voteClaim{ID: "b", SNR: 20.2, Score: 0.99}).better(voteClaim{ID: "a", SNR: 20, Score: 0.97}) {
		t.Error("near-equal level: higher score should win")
	}
	x, y := voteClaim{ID: "a", SNR: 20, Score: 0.97}, voteClaim{ID: "b", SNR: 20, Score: 0.97}
	if !x.better(y) || y.better(x) {
		t.Error("tie: the smaller id wins, on both sides")
	}
}

// only a clearer claim for the same phrase within the window beats ours
func TestVoteBeaten(t *testing.T) {
	w := newWakeVote("me", slog.New(slog.NewTextHandler(io.Discard, nil)), func() []string { return nil })
	now := time.Now()
	mine := voteClaim{ID: "me", Phrase: "Okay Nabu", SNR: 15, Score: 0.97}
	w.add(voteClaim{ID: "old", Phrase: "Okay Nabu", SNR: 30}, now.Add(-2*time.Second)) // too old
	w.add(voteClaim{ID: "other", Phrase: "Hey Jarvis", SNR: 30}, now)                  // other word
	w.add(voteClaim{ID: "worse", Phrase: "Okay Nabu", SNR: 10}, now)
	if c, lost := w.beaten(mine, now.Add(-voteBefore)); lost {
		t.Fatalf("lost to %+v", c)
	}
	w.add(voteClaim{ID: "near", Phrase: "Okay Nabu", SNR: 22}, now.Add(-500*time.Millisecond)) // before our detection
	w.add(voteClaim{ID: "nearer", Phrase: "Okay Nabu", SNR: 25}, now.Add(100*time.Millisecond))
	c, lost := w.beaten(mine, now.Add(-voteBefore))
	if !lost || c.ID != "nearer" {
		t.Fatalf("got %+v %v, want lost to nearer", c, lost)
	}
}

// a clock alone (no peers, or no socket) answers at once
func TestVoteAlone(t *testing.T) {
	w := newWakeVote("me", slog.New(slog.NewTextHandler(io.Discard, nil)), func() []string { return []string{"192.0.2.7"} })
	start := time.Now()
	if !w.decide("Okay Nabu", 10, 0.97) || time.Since(start) > 50*time.Millisecond {
		t.Error("without a socket the clock should answer at once")
	}
}

// claims are version 3 (the level above 150 Hz, before any processing):
// what we send is what the others keep; versions 1 and 2, another version
// and a stranger's packet are ignored
func TestVoteClaimVersion(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	peers := func() []string { return []string{"192.0.2.7"} }
	now := time.Now()
	other := newWakeVote("other", log, peers)
	mine := voteClaim{ID: "other", Phrase: "Okay Nabu", SNR: 20, Score: 0.97}

	sent, err := json.Marshal(newWakeVote("me", log, peers).claim("Okay Nabu", 25, 0.97))
	if err != nil || !strings.Contains(string(sent), `"v":3`) {
		t.Fatalf("our claim is %s (%v), want version 3", sent, err)
	}
	other.take(sent, "192.0.2.7", now)
	if c, lost := other.beaten(mine, now.Add(-voteBefore)); !lost || c.ID != "me" {
		t.Fatalf("a version 3 claim from a known clock: got %+v %v, want it to beat ours", c, lost)
	}

	packet := func(v int) []byte {
		b, _ := json.Marshal(voteClaim{V: v, ID: "me", Phrase: "Okay Nabu", SNR: 25, Score: 0.97})
		return b
	}
	for _, tc := range []struct {
		name string
		data []byte
		from string
		self string // the receiving clock
	}{
		{"version 1: the level after the processing", packet(1), "192.0.2.7", "other"},
		{"version 2: the level over the full band", packet(2), "192.0.2.7", "other"},
		{"a version to come", packet(4), "192.0.2.7", "other"},
		{"no version", packet(0), "192.0.2.7", "other"},
		{"a clock mDNS did not find", sent, "192.0.2.9", "other"},
		{"our own claim, back", sent, "192.0.2.7", "me"},
	} {
		w := newWakeVote(tc.self, log, peers)
		w.take(tc.data, tc.from, now)
		if c, lost := w.beaten(mine, now.Add(-voteBefore)); lost {
			t.Errorf("%s: kept as %+v", tc.name, c)
		}
	}
}

// The vote's level has one source per microphone source: on the vendor
// stream onMic's packet; on a localmic source the raw block through
// feedRaw (before the helper and the automatic gain), with onMic not
// adding its processed packet on top.
func TestWakeLevelSource(t *testing.T) {
	dir := t.TempDir()
	cfg, err := config.Load(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	d := &daemon{log: slog.New(slog.NewTextHandler(io.Discard, nil)), cfg: cfg, clips: newAttemptClips(nil, dir)}
	packet := func(amp float64) []int16 { // one 50 ms frame
		s := make([]int16, wakeFrame)
		for i := range s {
			s[i] = int16(math.Round(amp * math.Sin(float64(i)*0.3)))
		}
		return s
	}
	last := func() float64 { // the mean square of the last frame
		l := &d.wakeLvl
		return l.ring[(l.pos-1+len(l.ring))%len(l.ring)]
	}
	check := func(where string, got, amp float64) {
		t.Helper()
		if want := amp * amp / 2; math.Abs(got-want) > 0.01*want {
			t.Errorf("%s: frame %.0f, want %.0f (amplitude %.0f)", where, got, want, amp)
		}
	}

	d.onMic(packet(1000))
	check("vendor stream: onMic feeds", last(), 1000)

	// a localmic source: its raw blocks are a tenth of what onMic gets
	// after the chain's gain
	d.wakeLvl = wakeLevel{}
	d.lvlRaw.Store(true)
	for i := 0; i < 3; i++ {
		d.feedRaw(packet(100))
		d.onMic(packet(1000))
	}
	check("localmic source: the raw block feeds, onMic does not add", last(), 100)

	d.lvlRaw.Store(false) // the source ended: the vendor stream is back
	d.onMic(packet(1000))
	check("vendor stream again: onMic feeds", last(), 1000)
}

// quiet room then a word 20 dB louder: about 20 dB
func TestWakeLevelSNR(t *testing.T) {
	var l wakeLevel
	if l.snr() != 0 {
		t.Error("nothing heard yet should be 0")
	}
	tone := func(amp float64, n int) []int16 {
		s := make([]int16, n)
		for i := range s {
			s[i] = int16(amp * math.Sin(float64(i)*0.3))
		}
		return s
	}
	l.feed(tone(100, 16000*3))     // 3 s of room
	l.feed(tone(1000, 16000*7/10)) // 0.7 s of wake word, 10x the amplitude
	if got := l.snr(); math.Abs(got-20) > 1.5 {
		t.Errorf("snr %.1f dB, want about 20", got)
	}
}

// A mains line is not room noise (the measurement in wakeLevel's comment):
// 4 s of a 50 Hz line at -59 dBFS RMS over white noise, then 0.6 s of an
// 800 Hz tone at -45 dBFS RMS. Above 150 Hz the tone stands about 28 dB
// over that room, nearly as much as over the noise alone; over the full
// band the line is the floor and the tone stands out about 14 dB. The
// noise sits at -75 dBFS RMS, the quiet Dot's floor: with it at -80 the
// line, 19 dB down after the high-pass, would still be 2 dB over the
// noise and cost the tone 4 dB.
func TestWakeLevelHum(t *testing.T) {
	const fs = 16000
	rms := func(dbfs float64) float64 { // RMS at dBFS, in sample units (a full-scale sine is 0 dBFS)
		return math.MaxInt16 / math.Sqrt2 * math.Pow(10, dbfs/20)
	}
	humAmp := rms(-59) * math.Sqrt2     // the 50 Hz line
	noiseRMS := rms(-75)                // the white noise
	toneAmp := rms(-45) * math.Sqrt2    // the 800 Hz tone
	room := func(hum float64) []int16 { // 4 s of room, then 0.6 s of the tone; the same noise either way
		r := rand.New(rand.NewPCG(1, 2))
		s := make([]int16, fs*46/10)
		for i := range s {
			v := r.NormFloat64()*noiseRMS + hum*math.Sin(2*math.Pi*50*float64(i)/fs)
			if i >= fs*4 {
				v += toneAmp * math.Sin(2*math.Pi*800*float64(i)/fs)
			}
			s[i] = int16(math.Round(v))
		}
		return s
	}
	level := func(s []int16) float64 { // fed in 50 ms blocks, as the microphone's come
		var l wakeLevel
		for i := 0; i < len(s); i += wakeFrame {
			l.feed(s[i : i+wakeFrame])
		}
		return l.snr()
	}
	withHum, noHum := level(room(humAmp)), level(room(0))
	if withHum < 25 {
		t.Errorf("over a mains line: snr %.1f dB, want at least 25", withHum)
	}
	if before := rawSNR(room(humAmp)); math.Abs(before-14) > 1.5 {
		t.Errorf("over the full band the tone stands out %.1f dB, want about 14", before)
	}
	if d := withHum - noHum; math.Abs(d) > 2 {
		t.Errorf("the line costs the tone %.1f dB (with %.1f, without %.1f), want at most 2", d, withHum, noHum)
	}
}

// rawSNR is wakeLevel's measure on the samples as they came, without the
// high-pass: the same frames into the same ring.
func rawSNR(s []int16) float64 {
	var l wakeLevel
	for i := 0; i+wakeFrame <= len(s); i += wakeFrame {
		var acc float64
		for _, v := range s[i : i+wakeFrame] {
			acc += float64(v) * float64(v)
		}
		l.ring[l.pos] = acc / wakeFrame
		l.pos = (l.pos + 1) % len(l.ring)
		l.count = min(l.count+1, len(l.ring))
	}
	return l.snr()
}

// the high-pass is the one it says: 3 dB down at 150 Hz, flat in the
// speech band, a mains line far down
func TestWakeHPResponse(t *testing.T) {
	gainDB := func(f float64) float64 { // the filter's power gain at f over 1 s
		var h wakeHP
		var in, out float64
		for i := 0; i < 16000; i++ {
			x := math.Sin(2 * math.Pi * f * float64(i) / 16000)
			y := h.filter(x)
			if i >= wakeFrame { // past the start
				in += x * x
				out += y * y
			}
		}
		return 10 * math.Log10(out/in)
	}
	if g := gainDB(50); g > -15 {
		t.Errorf("50 Hz: %.1f dB, want at least 15 dB down", g)
	}
	if g := gainDB(150); math.Abs(g+3) > 0.1 {
		t.Errorf("150 Hz: %.2f dB, want -3 (the cutoff)", g)
	}
	if g := gainDB(1000); math.Abs(g) > 0.5 {
		t.Errorf("1 kHz: %.2f dB, want within 0.5 dB", g)
	}
}
