package web

import (
	"math"
	"testing"
)

// 48 -> 24 kHz: the count is right (half the inputs, rounded up), the audio
// band passes at full level, what would fold back from above 14 kHz is gone,
// and the pieces the input comes in make no difference.
func TestHalfBand24(t *testing.T) {
	tone := func(f float64, n int) []float32 {
		x := make([]float32, n)
		for i := range x {
			x[i] = float32(16000.0 / 32768 * math.Sin(2*math.Pi*f*float64(i)/48000))
		}
		return x
	}
	in := 20 * math.Log10(16000.0/32768)
	for _, c := range []struct {
		in, out  float64 // Hz: the tone, where it lands at 24 kHz
		min, max float64 // dB relative to the input
	}{
		{1000, 1000, -0.5, 0.5}, {10000, 10000, -0.5, 0.5}, {11000, 11000, -1.5, 0.5},
		{11500, 11500, -6, 0.5}, // into the transition band (12 kHz itself is a zero of the even samples)
		{18000, 6000, -200, -60}, {20000, 4000, -200, -60}, {23000, 1000, -200, -60},
	} {
		hb := NewHalfBand24()
		var out []int16
		x := tone(c.in, 48000)
		for i := 0; i < len(x); i += 3264 {
			out = hb.Process(x[i:min(i+3264, len(x))], out)
		}
		out = hb.Flush(out)
		if len(out) != 24000 {
			t.Fatalf("%.0f Hz: %d samples out of 1 s", c.in, len(out))
		}
		if lv := toneLevel(out[2000:], c.out, 24000) - in; lv < c.min || lv > c.max {
			t.Errorf("%.0f Hz -> %.0f Hz: %.1f dB, want %.1f..%.1f", c.in, c.out, lv, c.min, c.max)
		}
	}
	// DC passes at unity, odd lengths round up, and the chunking doesn't matter
	x := make([]float32, 48001)
	for i := range x {
		x[i] = 0.5
	}
	var whole, pieces []int16
	hb := NewHalfBand24()
	whole = hb.Flush(hb.Process(x, whole))
	hb = NewHalfBand24()
	for i := 0; i < len(x); i += 777 {
		pieces = hb.Process(x[i:min(i+777, len(x))], pieces)
	}
	pieces = hb.Flush(pieces)
	if len(whole) != 24001 || len(pieces) != 24001 {
		t.Fatalf("%d / %d samples out of 48001", len(whole), len(pieces))
	}
	var dc int64
	for _, v := range whole[100:] {
		dc += int64(v)
	}
	if lv := float64(dc)/float64(len(whole)-100) - 0.5*32768; math.Abs(lv) > 1 {
		t.Errorf("DC: off by %.1f", lv)
	}
	for i := range whole {
		if whole[i] != pieces[i] {
			t.Fatalf("sample %d differs with the chunking: %d vs %d", i, whole[i], pieces[i])
		}
	}
}
