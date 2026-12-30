package sendspin

import (
	"context"
	"io"
	"log/slog"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Sendspin/sendspin-go/pkg/protocol"
)

func ramp(n int, v float32) []float32 {
	s := make([]float32, n*channels)
	for i := range s {
		s[i] = v
	}
	return s
}

func TestSchedSourceTiming(t *testing.T) {
	now := time.Now()
	s := &schedSource{gain: 1, now: func() time.Time { return now }}
	// a 20 ms chunk due 5 ms from now
	s.push(now.Add(5*time.Millisecond), ramp(rate/50, 0.5))
	dst := make([]float32, (rate/100)*channels) // 10 ms
	s.Read(dst)
	silent := 0
	for i := 0; i < len(dst); i += channels {
		if dst[i] != 0 {
			break
		}
		silent++
	}
	// ~5 ms (240 frames) of silence before the chunk starts; allow scheduling slack
	if silent != 240 {
		t.Fatalf("silence before the chunk: %d frames, want ~240", silent)
	}
	if dst[len(dst)-1] != 0.5 {
		t.Fatal("chunk audio missing at the end of the first read")
	}
}

func TestSchedSourceDropsLateAndContinues(t *testing.T) {
	now := time.Now()
	s := &schedSource{gain: 0.5, now: func() time.Time { return now }}
	s.push(now.Add(-time.Second), ramp(rate/50, 1))        // long past: dropped
	s.push(now.Add(-5*time.Millisecond), ramp(rate/50, 1)) // half played already
	dst := make([]float32, (rate/100)*channels)
	s.Read(dst)
	if s.late != 1 {
		t.Fatalf("late chunks %d, want 1", s.late)
	}
	if dst[0] != 0.5 {
		t.Fatalf("expected gain-scaled audio at once, got %v", dst[0])
	}
	// 10 ms later: the remaining 5 ms plays, then silence
	now = now.Add(10 * time.Millisecond)
	s.Read(dst)
	if dst[0] != 0.5 || dst[len(dst)-1] != 0 {
		t.Fatalf("continuation: first %v last %v", dst[0], dst[len(dst)-1])
	}
}

func TestPCM16(t *testing.T) {
	got := pcm16([]byte{0x00, 0x80, 0xff, 0x7f, 0, 0})
	if got[0] != -1 || got[1] < 0.9999 || got[2] != 0 {
		t.Fatalf("%v", got)
	}
}

// The server sends ~5.4 s ahead (1 MB buffer_capacity of PCM); the chunk due
// next must survive until it plays.
func TestQueueKeepsServerLead(t *testing.T) {
	now := time.Now()
	s := &schedSource{gain: 1, now: func() time.Time { return now }}
	for i := 0; i < 300; i++ { // 6 s of 20 ms chunks, the first due in 10 ms
		s.push(now.Add(10*time.Millisecond+time.Duration(i)*20*time.Millisecond), ramp(rate/50, 0.25))
	}
	dst := make([]float32, (rate/50)*channels)
	s.Read(dst)
	if dst[len(dst)-1] != 0.25 {
		t.Fatal("the next chunk was dropped from the queue")
	}
}

// With a few ms of jitter in when Read is called, a continuous stream must come
// out continuous: every sample exactly once, in order.
func TestContinuousUnderJitter(t *testing.T) {
	now := time.Now()
	s := &schedSource{gain: 1, now: func() time.Time { return now }}
	n := 0
	for i := 0; i < 100; i++ { // 2 s of 20 ms chunks with a sample counter
		c := make([]float32, (rate/50)*channels)
		for k := 0; k < len(c); k += channels {
			c[k], c[k+1] = float32(n), float32(n)
			n++
		}
		s.push(now.Add(time.Duration(i)*20*time.Millisecond), c)
	}
	dst := make([]float32, (rate/100)*channels) // 10 ms reads
	jitter := []time.Duration{0, 3 * time.Millisecond, -2 * time.Millisecond, 4 * time.Millisecond, -3 * time.Millisecond}
	want := float32(0)
	base := now
	for r := 0; r < 150; r++ {
		now = base.Add(time.Duration(r)*10*time.Millisecond + jitter[r%len(jitter)])
		s.Read(dst)
		for k := 0; k < len(dst); k += channels {
			if r == 0 && k == 0 {
				want = dst[0] // start wherever the first read lands
			}
			if dst[k] != want {
				t.Fatalf("read %d frame %d: got sample %v, want %v (skip or repeat)", r, k/channels, dst[k], want)
			}
			want++
		}
	}
}

// mixStep is the frames a mix step hands the source: the Dot 3's, 1024.
const mixStep = 1024

// counterQueue fills s with a sample-counter stream: chunks of 20 ms from
// base on, every frame numbered from first on, both channels.
func counterQueue(s *schedSource, base time.Time, chunks, first int) {
	n := first
	for i := 0; i < chunks; i++ {
		c := make([]float32, (rate/50)*channels)
		for k := 0; k < len(c); k += channels {
			c[k], c[k+1] = float32(n), float32(n)
			n++
		}
		s.push(base.Add(time.Duration(i)*20*time.Millisecond), c)
	}
}

// counterFrom checks dst is the counter from want on, every frame exactly
// once in order, and hands back the number of the frame after it.
func counterFrom(t *testing.T, dst []float32, want int) int {
	t.Helper()
	for k := 0; k < len(dst); k += channels {
		if int(dst[k]) != want {
			t.Fatalf("frame %d: sample %v, want %d (silence, skip or repeat)", k/channels, dst[k], want)
		}
		want++
	}
	return want
}

// The Dot 3's writes return twice back to back, then wait two periods, and
// the mixer's reads follow: paired on the wall clock (1 ms apart, every
// two steps), while every step is heard one step after the one before.
// Scheduled by the device's queue (ReadAt), the stream is continuous: by
// the wall clock (Read, as before), the second read of a pair is told its
// samples are heard 1 ms after the first one's, finds the next chunk not
// due yet, and the read after it finds chunks late: silence and skips.
func TestPairedReadsStayContinuous(t *testing.T) {
	const first, reads = 1000, 100        // 2.13 s
	chunks := reads*mixStep/(rate/50) + 2 // the stream runs past the last read
	base := time.Now()
	dur := time.Duration(mixStep) * time.Second / rate
	now := base
	s := &schedSource{gain: 1, ahead: 128 * time.Millisecond, now: func() time.Time { return now }}
	counterQueue(s, base, chunks, first)
	dst := make([]float32, mixStep*channels)
	wall := func(r int) time.Time { // the pairs: 1 ms apart, every two steps
		return base.Add(time.Duration(r/2)*2*dur + time.Duration(r%2)*time.Millisecond)
	}

	for r := 0; r < reads; r++ {
		now = wall(r)
		s.ReadAt(dst, base.Add(time.Duration(r)*dur)) // heard one step after the one before
		counterFrom(t, dst, first+r*mixStep)
	}
	if s.bunched != reads/2 || !s.timed || s.late != 0 {
		t.Fatalf("by the queue: bunched %d (want %d: the pairs), timed %v, late %d", s.bunched, reads/2, s.timed, s.late)
	}

	// the same calls by the clock alone
	now = base
	s = &schedSource{gain: 1, ahead: 128 * time.Millisecond, now: func() time.Time { return now }}
	counterQueue(s, base, chunks, first)
	silent, skipped, prev := 0, 0, -1
	for r := 0; r < reads; r++ {
		now = wall(r)
		s.Read(dst)
		for k := 0; k < len(dst); k += channels {
			v := int(dst[k])
			if v == 0 {
				silent++
				continue
			}
			if prev >= 0 && v > prev+1 {
				skipped += v - prev - 1
			}
			prev = v
		}
	}
	if silent == 0 || skipped == 0 || s.late == 0 {
		t.Fatalf("by the clock: silent frames %d, skipped samples %d, late %d: the pairs must lose audio", silent, skipped, s.late)
	}
	if s.bunched != 0 || s.timed {
		t.Fatalf("by the clock: bunched %d, timed %v: only ReadAt is counted", s.bunched, s.timed)
	}
}

// ReadAt adds the static delay alone to the time the mixer gives: a chunk
// due at T plays from its first sample when told T - static, where Read at
// that moment, the ring ahead of now, finds it late. Beyond lockTolerance
// the queue's time re-aligns as Read does: 40 ms ahead skips 40 ms (two
// chunks late), 40 ms back is silence until the audio is due again, and it
// continues from where it was.
func TestReadAtStaticDelayAndRealign(t *testing.T) {
	now := time.Now()
	const static = 50 * time.Millisecond
	due := now.Add(100 * time.Millisecond) // when the chunk's first sample is heard
	fresh := func() *schedSource {
		s := &schedSource{gain: 1, ahead: 128 * time.Millisecond, static: static, now: func() time.Time { return now }}
		s.push(due, ramp(rate/50, 0.5))
		return s
	}
	dst := make([]float32, (rate/100)*channels) // 10 ms

	s := fresh()
	s.Read(dst)
	if s.late != 1 || dst[0] != 0 {
		t.Fatalf("by Read: late %d, first %v: the chunk due 100 ms out, 128 ms ahead of now, must be late", s.late, dst[0])
	}
	s = fresh()
	s.ReadAt(dst, due.Add(-static))
	if dst[0] != 0.5 || dst[len(dst)-1] != 0.5 {
		t.Fatalf("by ReadAt at T - static: first %v, last %v, want the chunk from its first sample", dst[0], dst[len(dst)-1])
	}
	s = fresh()
	s.ReadAt(dst, due.Add(-static-5*time.Millisecond))
	if dst[0] != 0 || dst[240*channels] != 0.5 || dst[239*channels] != 0 {
		t.Fatalf("told 5 ms early: %v ... %v %v, want 5 ms of silence, then the chunk's first sample",
			dst[0], dst[239*channels], dst[240*channels])
	}

	// continuous in step, then the queue's time jumps
	s = &schedSource{gain: 1, now: func() time.Time { return now }}
	counterQueue(s, now, 40, 1000) // 800 ms
	want := 1000
	for k := 0; k < 10; k++ { // 100 ms
		s.ReadAt(dst, now.Add(time.Duration(k)*10*time.Millisecond))
		want = counterFrom(t, dst, want)
	}
	s.ReadAt(dst, now.Add(140*time.Millisecond))
	if first := int(dst[0]); first != want+1920 || s.late != 2 {
		t.Fatalf("40 ms ahead: from sample %d, want %d; late %d, want 2", first, want+1920, s.late)
	}
	want = counterFrom(t, dst, want+1920)
	s.ReadAt(dst, now.Add(150*time.Millisecond))
	want = counterFrom(t, dst, want)
	for k := 0; k < 4; k++ { // 40 ms back: not due yet
		s.ReadAt(dst, now.Add(time.Duration(120+k*10)*time.Millisecond))
		if dst[0] != 0 || dst[len(dst)-1] != 0 {
			t.Fatalf("40 ms back, %d ms in: %v, want silence until the audio is due again", 10*k, dst[0])
		}
	}
	s.ReadAt(dst, now.Add(160*time.Millisecond))
	counterFrom(t, dst, want)
}

// Time stamps come from the other end: chunks that all claim the same far-off
// moment are never due and never out of the time window, so size bounds them.
func TestQueueBoundedBySize(t *testing.T) {
	now := time.Now()
	s := &schedSource{gain: 1, now: func() time.Time { return now }}
	at := now.Add(24 * time.Hour)
	for i := 0; i < 200; i++ { // 200 s of audio, all "due" at the same moment
		s.push(at, ramp(rate, 0.25))
	}
	n := 0
	for _, c := range s.q {
		n += len(c.s)
	}
	if n > frames(maxQueue)*channels {
		t.Fatalf("queue holds %d samples, limit %d", n, frames(maxQueue)*channels)
	}
}

func TestNowPlayingCapped(t *testing.T) {
	long := strings.Repeat("ä", 5000)
	np := nowPlaying(&protocol.MetadataState{Title: &long})
	if len([]rune(np)) != maxNowPlaying {
		t.Fatalf("%d characters", len([]rune(np)))
	}
}

// The volume the last run ended with is the one the player starts and tells
// the server with (0 too), and each change is reported once.
func TestVolumeKept(t *testing.T) {
	start := func(v *int) *Player {
		p := &Player{Addr: "127.0.0.1:0", StartVolume: v, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
		ctx, cancel := context.WithCancel(context.Background())
		cancel() // Run sets up and leaves
		p.Run(ctx)
		return p
	}
	n := func(v int) *int { return &v }
	for _, c := range []struct {
		start *int
		want  int
	}{{nil, 100}, {n(78), 78}, {n(0), 0}, {n(300), 100}, {n(-1), 0}} {
		if p := start(c.start); p.volume != c.want {
			t.Errorf("start %v: volume %d, want %d", c.start, p.volume, c.want)
		}
	}
	p := start(n(78))
	var got []int
	p.OnVolume = func(v int) { got = append(got, v) }
	for _, v := range []int{78, 60, 60, 0} {
		p.command(protocol.PlayerCommand{Command: "volume", Volume: v})
	}
	p.command(protocol.PlayerCommand{Command: "mute", Mute: true})
	if !slices.Equal(got, []int{60, 0}) {
		t.Errorf("reported %v, want [60 0]", got)
	}
}
