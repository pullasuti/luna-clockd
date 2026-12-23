package localmic

import (
	"log/slog"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func put24(b []byte, v int32) {
	b[0], b[1], b[2] = byte(v), byte(v>>8), byte(v>>16)
}

func TestS24(t *testing.T) {
	for _, v := range []int32{0, 1, -1, 127, 128, -128, -129, 0x7fffff, -0x800000, 0x123456, -0x123456} {
		b := make([]byte, 3)
		put24(b, v)
		if got := s24(b); got != v {
			t.Errorf("s24(%06x) = %d, want %d", uint32(v)&0xffffff, got, v)
		}
	}
}

// The loopback is channels 7 and 8 averaged, the top 16 bits, rounded, and
// never past full scale.
func TestLoopback(t *testing.T) {
	b := make([]byte, 6)
	for _, c := range []struct{ l, r int32 }{{0, 0}, {1 << 22, 1 << 22}, {1 << 22, -1 << 22}, {0x7fffff, 0x7fffff}, {-0x800000, -0x800000}, {300, 300}} {
		put24(b, c.l)
		put24(b[3:], c.r)
		want := int16(max(-32768, min(32767, (c.l+c.r+256)>>9)))
		if got := loopback(b); got != want {
			t.Errorf("loopback(%d, %d) = %d, want %d", c.l, c.r, got, want)
		}
	}
}

// Dot #1's idme values: a gain per mic, 16384 = 1.0.
func TestReadMicCal(t *testing.T) {
	dot1 := []int{15434, 16247, 17749, 17389, 17100, 15421, 15843}
	dir := t.TempDir()
	for i, v := range dot1 {
		os.WriteFile(filepath.Join(dir, "miccal."+strconv.Itoa(i)), []byte(strconv.Itoa(v)+"\x00"), 0o644)
	}
	cal, err := ReadMicCal(dir)
	if err != nil {
		t.Fatal(err)
	}
	for i, v := range dot1 {
		if math.Abs(cal[i]-float64(v)/16384) > 1e-12 {
			t.Errorf("mic %d: gain %.6f, want %.6f", i, cal[i], float64(v)/16384)
		}
	}
	if got := MicCal(cal).String(); got != "-0.5 -0.1 +0.7 +0.5 +0.4 -0.5 -0.3" {
		t.Errorf("Dot #1's gains %s dB", got)
	}
	// the same with one mic reading twice another: the ratio is kept
	os.WriteFile(filepath.Join(dir, "miccal.6"), []byte("30868\x00"), 0o644)
	if cal, err = ReadMicCal(dir); err != nil {
		t.Fatal(err)
	}
	if cal[6]/cal[0] < 1.99 || cal[6]/cal[0] > 2.01 {
		t.Errorf("miccal 30868 vs 15434: ratio %.4f, want 2", cal[6]/cal[0])
	}

	// missing values: 1.0, the first missing file reported
	dir = t.TempDir()
	os.WriteFile(filepath.Join(dir, "miccal.3"), []byte("16384\x00"), 0o644)
	cal, err = ReadMicCal(dir)
	if err == nil || !strings.HasPrefix(err.Error(), "miccal.0") {
		t.Fatalf("missing miccal.0 not reported first: %v", err)
	}
	if cal != (MicCal{1, 1, 1, 1, 1, 1, 1}) {
		t.Errorf("gains with one value: %v", cal)
	}
	if cal, err := ReadMicCal(t.TempDir()); err == nil || cal != (MicCal{1, 1, 1, 1, 1, 1, 1}) {
		t.Errorf("nothing to read: %v %v", cal, err)
	}
	// zero, no number, and a value no capsule can be: 1.0, reported
	for i, v := range []string{"16384", "16384", "16384", "16384", "0", "abc", "999999999"} {
		os.WriteFile(filepath.Join(dir, "miccal."+strconv.Itoa(i)), []byte(v+"\x00"), 0o644)
	}
	if cal, err = ReadMicCal(dir); err == nil || !strings.HasPrefix(err.Error(), "miccal.4") || !strings.Contains(err.Error(), "no gain") {
		t.Fatalf("zero miccal.4 not reported: %v", err)
	}
	if cal != (MicCal{1, 1, 1, 1, 1, 1, 1}) {
		t.Errorf("gains with bad values: %v", cal)
	}
}

// One frame: the seven mics (a 1 kHz tone at -18 dBFS in 24 bits) averaged
// with the pre-gain, and the loopback beside them as the reference.
func TestArrayFrame(t *testing.T) {
	var dc [dotMics]dcBlocker
	cal := MicCal{1, 1, 1, 1, 1, 1, 1}
	var peak float64
	const A = 1 << 20 // 24-bit: -18 dBFS
	frame := make([]byte, DotFrameBytes)
	for n := 0; n < 1600; n++ {
		for mic := 0; mic < dotMics; mic++ {
			put24(frame[mic*3:], int32(A*math.Sin(2*math.Pi*1000*float64(n)/Rate)))
		}
		put24(frame[21:], int32(A/4))
		put24(frame[24:], -int32(A/4))
		mono, ref := arrayFrame(frame, &dc, cal, arrayGain())
		if n > 800 {
			peak = max(peak, math.Abs(float64(mono)))
		}
		// L and R cancel: the clock plays the same on both, so this is the
		// check that they are really averaged (and rounded)
		if ref != 0 {
			t.Fatalf("ref = %d, want 0", ref)
		}
	}
	want := A * arrayGain() // +6 dB, then 24 -> 16 bit: x2 / 256
	if peak < want*0.97 || peak > want*1.03 {
		t.Errorf("peak %v, want %v (the 1 kHz tone passes at the pre-gain)", peak, want)
	}
	// a microphone with its own calibration counts for it: mic 0 alone at x2
	cal = MicCal{2}
	var dc2 [dotMics]dcBlocker
	peak = 0
	for n := 0; n < 1600; n++ {
		for i := range frame {
			frame[i] = 0
		}
		put24(frame, int32(A*math.Sin(2*math.Pi*1000*float64(n)/Rate)))
		mono, _ := arrayFrame(frame, &dc2, cal, arrayGain())
		if n > 800 {
			peak = max(peak, math.Abs(float64(mono)))
		}
	}
	want = A * arrayGain() * 2 / dotMics
	if peak < want*0.95 || peak > want*1.05 {
		t.Errorf("one mic at x2: peak %v, want %v", peak, want)
	}
	// the loopback alone: the top 16 bits of either channel's average
	put24(frame[21:], 1<<22)
	put24(frame[24:], 1<<22)
	if _, ref := arrayFrame(frame, &dc2, cal, arrayGain()); ref != 1<<14 {
		t.Errorf("ref = %d, want %d", ref, 1<<14)
	}
}

// The Dot's chain: no helper, the null with the playback loopback as its
// second input. The echo (the loopback 40 and 60 samples late, inverted, as
// the speaker has it) is learned and removed; a voice on top stays; with
// the reference silent the plain average goes on.
func TestArrayChain(t *testing.T) {
	rnd := rand.New(rand.NewSource(7))
	m := &Mic{Array: true, NullOn: func() bool { return true }}
	m.hop = plainHop
	c := m.newChain(nil, slog.Default())

	const seconds = 7
	ref := make([]int16, seconds*Rate)
	var lp float64
	for i := range ref { // the "speaker": low-passed noise, about -34 dBFS
		lp += 0.05 * (rnd.NormFloat64()*0.1 - lp)
		ref[i] = int16(lp * 32768)
	}
	voice := make([]int16, len(ref))
	for i := range voice {
		voice[i] = int16(rnd.NormFloat64() * 3000)
	}
	mic := make([]int16, len(ref))
	for i := range mic {
		e := 0.0
		if i >= 40 {
			e -= 0.3 * float64(ref[i-40])
		}
		if i >= 60 {
			e += 0.1 * float64(ref[i-60])
		}
		mic[i] = int16(e)
	}
	run := func(from, to int) []int16 { // the chain over mic[from:to]
		out := make([]int16, 0, to-from)
		for i := from; i+m.hop <= to; i += m.hop {
			blk := block{mono: mic[i : i+m.hop], left: mic[i : i+m.hop], right: ref[i : i+m.hop], ref: ref[i : i+m.hop]}
			copy(c.ref, blk.ref) // Run's: the block's loopback is the reference
			if _, err := c.step(blk); err != nil {
				t.Fatal(err)
			}
			out = append(out, c.clean...)
		}
		return out
	}
	out := run(0, 5*Rate)
	// 4-5 s: the echo alone, learned by then
	red := 20 * math.Log10(rms(mic[4*Rate:5*Rate])/rms(out[4*Rate:5*Rate]))
	if red < 15 {
		t.Fatalf("echo reduced by %.1f dB, want >= 15", red)
	}
	if st := c.null.Stats(); !st.Active || st.Reduction < 15 || st.Learned < 4 {
		t.Fatalf("stats %+v", st)
	}

	// a voice joins: the mic keeps it, the output is mostly the voice
	for i := 5 * Rate; i < len(mic); i++ {
		mic[i] += voice[i]
	}
	out = run(5*Rate, 7*Rate)
	v, ov := voice[6*Rate:], out[Rate:] // the last second, nullN late
	loss := 20 * math.Log10(rms(v)/rms(ov))
	if loss > 3 {
		t.Fatalf("voice lost %.1f dB", loss)
	}

	// the reference goes silent: after a while the microphone itself goes on
	// (not the average of it and a silent reference), not filtering
	c.quiet = tailSamples // as if nothing had played for a while
	silent := make([]int16, m.hop)
	var last bool
	out = out[:0]
	for i := 0; i < Rate; i += m.hop { // a second: past the null's fade and frame
		blk := block{mono: voice[i : i+m.hop], left: voice[i : i+m.hop], right: silent, ref: silent}
		copy(c.ref, blk.ref)
		last, _ = c.step(blk)
		out = append(out, c.clean...)
	}
	if last {
		t.Error("filtering with a silent reference")
	}
	for i := nullN + nullHop; i < len(out); i++ {
		if want := int(voice[i-nullN]); math.Abs(float64(out[i])-float64(want)) > 1.5 {
			t.Fatalf("silent reference: sample %d is %d, want the microphone %d", i, out[i], want)
		}
	}
	// the taps see the loopback as the reference and the average as both mics
	var gotRef, gotRight []int16
	m.SetTap(func(mono, left, right, ref, out []int16) {
		gotRef, gotRight = append(gotRef, ref...), append(gotRight, right...)
	})
	blk := block{mono: voice[:m.hop], left: voice[:m.hop], right: ref[:m.hop], ref: ref[:m.hop]}
	m.tap(blk.mono, blk.left, blk.right, blk.ref, c.clean)
	m.SetTap(nil)
	if !slices.Equal(gotRef, ref[:m.hop]) || !slices.Equal(gotRight, ref[:m.hop]) {
		t.Error("the tap does not carry the block's reference")
	}
}

// Run without a helper is the array's; the clock's sources name one.
func TestNoHelperIsTheArray(t *testing.T) {
	if err := (&Mic{}).Run(t.Context(), func([]int16) {}); err == nil || err.Error() != "localmic: no canceller helper" {
		t.Errorf("a Mic without a helper: %v", err)
	}
	m := &Mic{Array: true}
	if m.NullWanted() {
		t.Error("no NullOn: not wanted")
	}
	m.NullOn = func() bool { return true }
	if !m.NullWanted() {
		t.Error("NullOn: wanted")
	}
}
