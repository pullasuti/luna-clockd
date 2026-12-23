package localmic

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// HelperGainDB scales what the helper gets, not what the tap sees (the
// canceller's input, c.raw: the wake vote's level comes from there).
func TestMicHelperGain(t *testing.T) {
	t.Setenv("LOCALMIC_FAKE_HELPER", "1")
	n := 4 * 160
	l := make([]int16, n)
	for i := range l {
		l[i] = int16(i%200 - 100)
	}
	l[7] = 20000 // clips at +6 dB
	ref := make([]int16, n)
	m := &Mic{Helper: os.Args[0], Always: true, HelperGainDB: 6.020599913279624} // x2
	in, _, out := replayOnce(t, m, l, l, ref)
	for i := range out {
		want := clip16(2 * float64(l[i]))
		if in[i] != l[i] || out[i] != want {
			t.Fatalf("sample %d: in %d out %d, want %d %d", i, in[i], out[i], l[i], want)
		}
	}
}

// A helper that is missing or dies is a helper error (the Echo Dot 2 then
// goes on without it); other errors are not.
func TestMicHelperError(t *testing.T) {
	n := 4 * 160
	l, ref := make([]int16, n), make([]int16, n)
	m := &Mic{Helper: filepath.Join(t.TempDir(), "apmd"), Always: true}
	err := m.Replay(context.Background(), l, l, ref, func(_, _, _ []int16) {})
	if err == nil || !IsHelperError(err) {
		t.Fatalf("missing helper: %v (helper error %v)", err, IsHelperError(err))
	}
	t.Setenv("LOCALMIC_FAKE_HELPER", "die")
	m = &Mic{Helper: os.Args[0], Always: true}
	err = m.Replay(context.Background(), l, l, ref, func(_, _, _ []int16) {})
	if err == nil || !IsHelperError(err) {
		t.Fatalf("dying helper: %v (helper error %v)", err, IsHelperError(err))
	}
	if IsHelperError(errors.New("capture: EIO")) || IsHelperError(nil) {
		t.Fatal("a capture error counts as a helper error")
	}
}
