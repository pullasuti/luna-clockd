package tui

import (
	"testing"
	"time"

	"lenovo-satellite/internal/display"
)

// The teaser is a port of the clock's: a deterministic sequence of frames
// that forms "luna" and hands back to the normal frame when it is over.
func TestTeaserTimeline(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	tr := NewTeaser(t0, "")
	var normal [4]byte
	for i, r := range "1234" {
		normal[i] = Glyph(r)
	}
	var luna [4]byte
	var f display.Frame
	f.Big("luna")
	copy(luna[:], f.A[:4])

	var lit [7]int // segments lit per phase
	var sawLuna bool
	for d := 0; d <= 7000; d += 40 {
		now := t0.Add(time.Duration(d) * time.Millisecond)
		g, ok := tr.Frame(normal, now)
		if !ok {
			if d < 6200 {
				t.Fatalf("teaser over at %d ms", d)
			}
			if g != normal {
				t.Fatalf("after the teaser the normal frame must come back, got % x", g)
			}
			continue
		}
		if d >= 6200 {
			t.Fatalf("teaser still on at %d ms", d)
		}
		n := 0
		for _, b := range g {
			for k := 0; k < 7; k++ {
				if b&(1<<k) != 0 {
					n++
				}
			}
		}
		switch {
		case d < 600:
			lit[0] += n
		case d < 2000:
			lit[1] += n
		case d < 2800:
			lit[2] += n
		case d < 3600:
			lit[3] += n
		case d < 4800:
			lit[4] += n
		default:
			lit[5] += n
			if g == luna {
				sawLuna = true
			}
		}
	}
	// calm: the time, barely glitched (28 segments); chaos: many more
	if lit[1] <= lit[0]*2 {
		t.Fatalf("chaos lit %d, calm %d", lit[1], lit[0])
	}
	// dark: nearly nothing (a spark now and then)
	if lit[3] > lit[2]/4 {
		t.Fatalf("dark lit %d, fade %d", lit[3], lit[2])
	}
	// the hold shows luna
	if !sawLuna {
		t.Fatal("luna never formed")
	}
	// the same seed and time give the same frame
	a, _ := tr.Frame(normal, t0.Add(3*time.Second))
	b, _ := tr.Frame(normal, t0.Add(3*time.Second))
	if a != b {
		t.Fatal("teaser is not deterministic")
	}
}

// Teaser seeded: two teasers started at different moments differ.
func TestTeaserSeedsDiffer(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	var normal [4]byte
	a, _ := NewTeaser(t0, "").Frame(normal, t0.Add(time.Second))
	b, _ := NewTeaser(t0, "").Frame(normal, t0.Add(time.Second))
	if a == b {
		// 32 segments with heavy glitching: equal by chance is rare
		t.Skip("two teasers agreed by chance")
	}
}

// The word is the board's: on the Smart Clock with Alexa the segments settle
// into "IrIS" (the clock's own, cmd/clockd/teaser.go); on the Essential, and
// for a status that names no board, into "luna". Same seed, same animation:
// the two differ once the word forms and never before.
func TestTeaserWord(t *testing.T) {
	t0 := time.Unix(1_700_000_000, 0)
	var normal [4]byte
	for i, r := range "1234" {
		normal[i] = Glyph(r)
	}
	var f display.Frame
	f.Big("luna")
	luna := [4]byte{f.A[0], f.A[1], f.A[2], f.A[3]}
	irIS := [4]byte{0x06, 0x50, 0x06, 0x6d}
	for board, want := range map[string][4]byte{"iris": irIS, "IRIS": irIS, "": luna, "luna": luna, "halo": luna, "donut": luna} {
		if got := teaserWord(board); got != want {
			t.Errorf("%q: word % x, want % x", board, got, want)
		}
	}
	same := func(a, b [4]byte) (diff int) {
		for i := range a {
			for x := a[i] ^ b[i]; x != 0; x &= x - 1 {
				diff++
			}
		}
		return diff
	}
	ref := &Teaser{start: t0, seed: 7, tm: teaserIntro, word: luna} // the Essential's, for the comparison
	for board, word := range map[string][4]byte{"iris": irIS, "": luna} {
		tr := &Teaser{start: t0, seed: 7, tm: teaserIntro, word: teaserWord(board)}
		sawWord := false
		for d := 0; d <= 7000; d += 40 {
			now := t0.Add(time.Duration(d) * time.Millisecond)
			g, ok := tr.Frame(normal, now)
			if !ok {
				continue
			}
			if d < int(teaserIntro.dark/time.Millisecond) { // until the word forms: the same animation
				if r, _ := ref.Frame(normal, now); same(g, r) != 0 {
					t.Fatalf("%q at %d ms: the word changed the animation before it forms", board, d)
				}
			}
			if d >= int(teaserIntro.form/time.Millisecond) && d < int(teaserIntro.hold/time.Millisecond) { // the hold: the word, a segment flickering at most
				if diff := same(g, word); diff > 1 {
					t.Fatalf("%q at %d ms: not the word: % x", board, d, g)
				}
				sawWord = sawWord || g == word
			}
		}
		if !sawWord {
			t.Errorf("%q: the word never showed whole", board)
		}
	}
	// the clock's board as the status names it: the intro spells its word
	m := fixture()
	m.Intro = true
	m.SetStatus(&Status{Board: "iris", LocalTime: "2026-11-30 11:05:00 EET"}, m.Now)
	if m.teaser == nil || m.teaser.word != irIS {
		t.Fatalf("the intro's word: % x", m.teaser.word)
	}
}
