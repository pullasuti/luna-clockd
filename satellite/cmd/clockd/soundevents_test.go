package main

import (
	"archive/zip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestSoundRulePersistence(t *testing.T) {
	var r soundRule
	snore := map[int]float32{38: 0.7}
	quiet := map[int]float32{}
	// 5 windows over the threshold: not yet
	for i := 0; i < 5; i++ {
		if ev := r.step(snore); len(ev) != 0 {
			t.Fatalf("window %d: %v before 6 of 20", i, ev)
		}
	}
	// the 6th, with quiet ones between, still within 20 windows: an event
	for i := 0; i < 10; i++ {
		r.step(quiet)
	}
	if ev := r.step(snore); len(ev) != 1 || ev[0] != "snoring" {
		t.Fatalf("6 of the last 16 windows: %v, want [snoring]", ev)
	}
	// it goes on: the group rests 60 s (120 windows), then fires again
	n := 0
	for i := 0; i < soundRest+1; i++ {
		n += len(r.step(snore))
	}
	if n != 1 {
		t.Fatalf("a long snore over %d windows gave %d events, want 1 (after the rest)", soundRest+1, n)
	}
}

func TestSoundRuleSpreadOutAndGroups(t *testing.T) {
	var r soundRule
	// one hit every 4 windows: never 6 in 20
	for i := 0; i < 200; i++ {
		s := map[int]float32{}
		if i%4 == 0 {
			s[38] = 0.9
		}
		if ev := r.step(s); len(ev) != 0 {
			t.Fatalf("sparse hits fired %v at %d", ev, i)
		}
	}
	// a far tap scores as Spray: water; under the threshold: nothing
	var r2 soundRule
	var got []string
	for i := 0; i < 6; i++ {
		got = append(got, r2.step(map[int]float32{447: 0.5, 475: soundThresh - 0.01})...)
	}
	if len(got) != 1 || got[0] != "water" {
		t.Fatalf("spray: %v, want [water]", got)
	}
	// a pause forgets the windows: the 6th snore is the first again
	var r3 soundRule
	for i := 0; i < 5; i++ {
		if ev := r3.step(map[int]float32{38: 0.8}); len(ev) != 0 {
			t.Fatalf("before the pause: %v at %d", ev, i)
		}
	}
	r3.reset()
	if ev := r3.step(map[int]float32{38: 0.8}); len(ev) != 0 {
		t.Fatalf("after reset: %v", ev)
	}
}

// Each kind takes its own number of windows, whichever of its classes they
// are in: exactly that many, spread over the 10 s, make the event.
func TestSoundRuleNeeds(t *testing.T) {
	for _, g := range soundGroups {
		if g.need < 2 || g.need > 6 {
			t.Errorf("%s takes %d windows: one is a stray score, over 6 is over 3 s of sound", g.event, g.need)
		}
		var r soundRule
		gap := soundOf/g.need - 1 // quiet windows between the hits: the last still sees the first
		for n := 1; n <= g.need; n++ {
			ev := r.step(map[int]float32{g.classes[n%len(g.classes)].idx: soundThresh})
			if n < g.need && len(ev) != 0 || n == g.need && (len(ev) != 1 || ev[0] != g.event) {
				t.Errorf("%s, window %d of %d: %v", g.event, n, g.need, ev)
			}
			for i := 0; i < gap; i++ {
				if ev := r.step(nil); len(ev) != 0 {
					t.Errorf("%s: %v on a quiet window", g.event, ev)
				}
			}
		}
	}
	// a knock is over in a second; a snore that short is nothing
	need := map[string]int{}
	for _, g := range soundGroups {
		need[g.event] = g.need
	}
	if need["knock"] != 2 || need["snoring"] != 6 {
		t.Errorf("knock takes %d windows, snoring %d; want 2 and 6", need["knock"], need["snoring"])
	}
}

func TestSoundGroupsFitTheRule(t *testing.T) {
	var r soundRule
	if len(soundGroups) != len(r.hist) {
		t.Fatalf("%d groups, the rule keeps %d", len(soundGroups), len(r.hist))
	}
	seen := map[int]bool{}
	for _, g := range soundGroups {
		for _, c := range g.classes {
			if seen[c.idx] {
				t.Fatalf("class %d in two groups", c.idx)
			}
			seen[c.idx] = true
		}
	}
}

func TestParseSoundLine(t *testing.T) {
	m, err := parseSoundLine("12 38:0.738 36:0.410")
	if err != nil || len(m) != 2 || m[38] < 0.73 || m[38] > 0.74 {
		t.Fatalf("parse: %v %v", m, err)
	}
	if m, err := parseSoundLine("3"); err != nil || len(m) != 0 {
		t.Fatalf("a window with nothing over --min: %v %v", m, err)
	}
	for _, bad := range []string{"", "x 1:0.5", "1 1-0.5", "1 a:0.5", "1 2:zz"} {
		if _, err := parseSoundLine(bad); err == nil {
			t.Fatalf("%q parsed", bad)
		}
	}
}

// writeModel writes a stand-in model: some bytes, then a zip with the label list.
func writeModel(t *testing.T, labels []string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "yamnet.tflite")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	f.Write([]byte("TFL3 not a real model"))
	zw := zip.NewWriter(f)
	zw.SetOffset(21)
	w, _ := zw.Create("yamnet_label_list.txt")
	w.Write([]byte(strings.Join(labels, "\n") + "\n"))
	zw.Close()
	f.Close()
	return p
}

func TestCheckSoundModel(t *testing.T) {
	labels := make([]string, 521)
	for i := range labels {
		labels[i] = "x"
	}
	for _, g := range soundGroups {
		for _, c := range g.classes {
			labels[c.idx] = c.name
		}
	}
	if err := checkSoundModel(writeModel(t, labels)); err != nil {
		t.Fatalf("the right labels: %v", err)
	}
	labels[38] = "Speech"
	if err := checkSoundModel(writeModel(t, labels)); err == nil {
		t.Fatal("a model whose class 38 is not Snoring passed")
	}
	if err := checkSoundModel(writeModel(t, labels[:30])); err == nil {
		t.Fatal("a short label list passed")
	}
	// the real model, when the test data is there
	if _, err := os.Stat("../../../test/soundevents/dl/yamnet.tflite"); err == nil {
		if err := checkSoundModel("../../../test/soundevents/dl/yamnet.tflite"); err != nil {
			t.Fatalf("the real YAMNet: %v", err)
		}
	}
}

func TestSoundFeedRing(t *testing.T) {
	var s soundEvents
	s.init()
	s.feed([]int16{1, 2}) // off: nothing kept
	if b := s.take(nil); len(b) != 0 {
		t.Fatalf("off kept %d bytes", len(b))
	}
	s.setOn(true)
	s.feed([]int16{1, -2})
	if b := s.take(nil); len(b) != 4 || b[0] != 1 || b[2] != 0xfe || b[3] != 0xff {
		t.Fatalf("take: %v", b)
	}
	// more than the ring holds: the newest second stays
	blk := make([]int16, 160)
	for i := 0; i < 120; i++ {
		for j := range blk {
			blk[j] = int16(i)
		}
		s.feed(blk)
	}
	b := s.take(nil)
	if len(b) != 2*len(s.ring) || int16(uint16(b[len(b)-2])|uint16(b[len(b)-1])<<8) != 119 {
		t.Fatalf("overflow: %d bytes", len(b))
	}
}
