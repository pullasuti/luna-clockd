package localmic

import (
	"context"
	"log/slog"
	"math"
	"os"
	"slices"
	"strings"
	"testing"
)

// Level gets every block before fn, as the canceller got it: not what the
// helper made of it, and not after the automatic gain.
func TestLevel(t *testing.T) {
	t.Setenv("LOCALMIC_FAKE_HELPER", "1")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// the helper (this test binary) outputs mic - ref; the automatic gain
	// rises 3 dB/s up to 12 dB
	m := &Mic{Helper: os.Args[0], Always: true, AGCMaxDB: 12}
	h, err := m.startHelper(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { cancel(); h.close() }()
	c := m.newChain(h, slog.Default())
	defer c.close()
	hop := m.hop

	const blocks = 150 // 2.4 s
	in := make([]int16, hop*blocks)
	for i := range in {
		in[i] = int16(1000 * math.Sin(float64(i)*0.3))
	}
	var level, out []int16
	var order strings.Builder
	m.Level = func(raw []int16) {
		level = append(level, raw...)
		order.WriteByte('L')
	}
	fn := func(s []int16) {
		order.WriteByte('F')
		out = append(out, s...)
	}
	// no reference for the first half (the helper passes the mic on, the
	// automatic gain raises it); the mic itself as the reference for the
	// second: the helper's output is silence there
	silent := make([]int16, hop)
	for i := 0; i < blocks; i++ {
		blk := block{mono: in[i*hop : (i+1)*hop], ref: silent}
		if i >= blocks/2 {
			blk.ref = blk.mono
		}
		if err := m.runBlock(c, blk, 0, fn); err != nil {
			t.Fatal(err)
		}
	}
	if got := order.String(); got != strings.Repeat("LF", blocks) {
		t.Fatalf("Level and fn ran %q, want Level before fn on every block", got)
	}
	// before the helper (its output is silent in the second half) and
	// before the automatic gain (which raised the output in the first)
	if !slices.Equal(level, in) {
		t.Fatalf("Level got %d samples, want the %d the canceller got, unchanged", len(level), len(in))
	}
	peak := func(s []int16) int16 { return slices.Max(s) }
	a, b := hop*(blocks/2-10), hop*(blocks/2-5)
	if r := float64(peak(out[a:b])) / float64(peak(in[a:b])); r < 1.2 {
		t.Errorf("the automatic gain raised the output by %.2f, want > 1.2: the check above proves little", r)
	}
	if p := peak(out[hop*blocks/2:]); p != 0 {
		t.Errorf("with the mic as the reference the output peaks at %d, want silence", p)
	}
}
