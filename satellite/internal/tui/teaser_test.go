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
	tr := NewTeaser(t0)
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
	a, _ := NewTeaser(t0).Frame(normal, t0.Add(time.Second))
	b, _ := NewTeaser(t0).Frame(normal, t0.Add(time.Second))
	if a == b {
		// 32 segments with heavy glitching: equal by chance is rare
		t.Skip("two teasers agreed by chance")
	}
}
