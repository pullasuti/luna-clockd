package main

import "testing"

// The 2026-11-30 stuck stick: every station 10 kHz off and no RDS. A real
// crystal error (under 2 kHz), an empty channel (near 0) or a station with
// RDS must not reset the stick.
func TestRadioStickBad(t *testing.T) {
	for _, c := range []struct {
		off  float64
		name string
		want bool
	}{
		{10050, "", true},
		{-10050, "", true},
		{1800, "", false},
		{-300, "", false},
		{10050, "POOKI", false},
		{5000, "", false},
	} {
		if got := radioStickBad(c.off, c.name); got != c.want {
			t.Errorf("radioStickBad(%v, %q) = %v, want %v", c.off, c.name, got, c.want)
		}
	}
}

// The first three steps of a search: the stuck stick (one tone on every
// frequency, no station) is reset; nothing a healthy stick shows is.
func TestRadioScanStuck(t *testing.T) {
	tone := func(off float64) []radioHit {
		return []radioHit{{87_500_000, 0.5, off}, {87_600_000, -2, off + 100}, {87_700_000, 1, off - 50}}
	}
	for name, hits := range map[string][]radioHit{
		"+10 kHz": tone(10050),
		"-10 kHz": tone(-10050),
	} {
		if !radioScanStuck(hits) {
			t.Errorf("%s: a stick on one tone is not caught", name)
		}
	}
	for name, hits := range map[string][]radioHit{
		"two steps":      tone(10050)[:2],
		"empty channels": {{87_500_000, 0.8, 800}, {87_600_000, 12.3, -1200}, {87_700_000, 3, 3200}},
		"one of them 0":  {{87_500_000, 0.5, 9000}, {87_600_000, -5, -1200}, {87_700_000, 3, 9000}},
		"a loud station": {{87_500_000, 40, 9000}, {87_600_000, 41, -8000}, {87_700_000, 0.5, 9000}}, // far off, but a pilot
		"its leak + 0":   {{87_500_000, 40, 9000}, {87_600_000, 38, -8000}, {87_700_000, 0.5, 1200}},
	} {
		if radioScanStuck(hits) {
			t.Errorf("%s: reset", name)
		}
	}
}
