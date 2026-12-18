package localmic

import (
	"math/rand"
	"os"
	"slices"
	"testing"
)

// RawFn gets every hop the canceller gets, before the canceller changes it.
func TestReplayRawFn(t *testing.T) {
	t.Setenv("LOCALMIC_FAKE_HELPER", "1")
	rnd := rand.New(rand.NewSource(2))
	l, r, ref := noise(Rate, rnd), noise(Rate, rnd), noise(Rate, rnd)

	var raw []int16
	m := &Mic{Helper: os.Args[0], Always: true, RawFn: func(s []int16) { raw = append(raw, s...) }}
	in, _, out := replayOnce(t, m, l, r, ref)
	if len(raw) == 0 || !slices.Equal(raw, in) {
		t.Fatalf("RawFn got %d samples, the canceller got %d; they should be the same", len(raw), len(in))
	}
	if slices.Equal(raw, out) {
		t.Fatal("the helper changed nothing: this test can't tell its input from its output")
	}
}
