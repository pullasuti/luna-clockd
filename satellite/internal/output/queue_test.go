package output

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// timedProbe is a voice that schedules itself (TimedSource): it records
// when each mix step was asked for and when it was told dst[0] is heard.
// Read is the plain path, which must not be taken.
type timedProbe struct {
	mu      sync.Mutex
	reads   int
	at      []time.Time // when each ReadAt was called
	audible []time.Time // what each was told
}

func (p *timedProbe) Read(dst []float32) (int, bool) {
	p.mu.Lock()
	p.reads++
	p.mu.Unlock()
	clear(dst)
	return len(dst), true
}

func (p *timedProbe) ReadAt(dst []float32, audible time.Time) (int, bool) {
	p.mu.Lock()
	p.at = append(p.at, time.Now())
	p.audible = append(p.audible, audible)
	p.mu.Unlock()
	clear(dst)
	return len(dst), true
}

func (p *timedProbe) told() (at, audible []time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]time.Time(nil), p.at...), append([]time.Time(nil), p.audible...)
}

func (p *timedProbe) plainReads() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.reads
}

// mixPeriod hands a TimedSource the audible time it was given, and reads a
// plain Source as before.
func TestMixPeriodTimedSource(t *testing.T) {
	o := New(slog.New(slog.DiscardHandler))
	o.SetVolume(1)
	o.Play(&constSource{amp: 0.25, left: 3}, 1, "voice")
	probe := &timedProbe{}
	o.Play(probe, 1, "media")
	mix, tmp := make([]float32, period*Channels), make([]float32, period*Channels)
	audible := time.Now().Add(85 * time.Millisecond)
	o.mixPeriod(mix, tmp, audible)
	at, told := probe.told()
	if len(told) != 1 || !told[0].Equal(audible) {
		t.Fatalf("ReadAt was told %v (asked %v), want the audible time %v", told, at, audible)
	}
	for i := range mix {
		if mix[i] != 0.25 {
			t.Fatalf("mix[%d] = %v, want the plain voice alone: the timed one fills silence", i, mix[i])
		}
	}
	if n := probe.plainReads(); n != 0 {
		t.Errorf("the TimedSource's Read was taken %d times", n)
	}
}

// sessionQueue runs a session of o until the voice has been asked for
// steps mix steps, then ends it: when each was asked and what it was told.
func sessionQueue(t *testing.T, o *Output, steps int) (at, audible []time.Time, plain int) {
	t.Helper()
	probe := &timedProbe{}
	v := o.Play(probe, 1, "media")
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- o.session(ctx, func(time.Time, []byte) {}) }()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if at, _ := probe.told(); len(at) >= steps {
			break
		}
		time.Sleep(2 * time.Millisecond)
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("the session ended with %v, want ctx's error", err)
	}
	o.Stop(v)
	at, audible = probe.told()
	if len(at) < steps {
		t.Fatalf("the voice was asked for %d steps, want %d", len(at), steps)
	}
	return at, audible, probe.plainReads()
}

// checkTold checks every step was scheduled the queue's time after it was
// asked for, within the loop's own slack.
func checkTold(t *testing.T, at, audible []time.Time, want time.Duration) {
	t.Helper()
	for i := range at {
		if d := audible[i].Sub(at[i]) - want; d < -3*time.Millisecond || d > 3*time.Millisecond {
			t.Fatalf("step %d: told %v after it was asked, want %v (within 3 ms)", i, audible[i].Sub(at[i]), want)
		}
	}
}

func queued(d, rate int) time.Duration { return time.Duration(d) * time.Second / time.Duration(rate) }

// attr is the value of key in a slog text line, "" without it.
func attr(line, key string) string {
	for _, f := range strings.Fields(line) {
		if v, ok := strings.CutPrefix(f, key+"="); ok {
			return v
		}
	}
	return ""
}

// The session schedules each mix step by the device's queue: a voice that
// schedules itself is told the queued frames at the device's rate after it
// was asked, on the Dot 3's 96 kHz speaker and its 48 kHz jack, and on the
// clock's 48 kHz device. The queue is reported once, ~2 s in, against the
// ring's latency.
func TestSessionQueue(t *testing.T) {
	t.Run("Dot 3 speaker", func(t *testing.T) {
		r := newRig(t)
		var buf bytes.Buffer
		r.o.Log = slog.New(slog.NewTextHandler(&buf, nil))
		f := donut.devFormat()
		r.setQueue(8192, nil)                           // five periods at 96 kHz
		at, audible, plain := sessionQueue(t, r.o, 100) // past the report (~2 s of steps)
		checkTold(t, at, audible, queued(8192, f.rate))
		if plain != 0 {
			t.Errorf("the voice's Read was taken %d times", plain)
		}
		if s := r.streams()[0]; s.f != f {
			t.Errorf("opened in %+v, want the speaker's %+v", s.f, f)
		}
		log := buf.String()
		if !strings.Contains(log, `msg="playback queue" queue_ms=85 latency_ms=128 fallbacks=0`) {
			t.Errorf("the queue report:\n%s", log)
		}
		if strings.Contains(log, "level=WARN") {
			t.Errorf("a measured queue is no fallback:\n%s", log)
		}
	})

	t.Run("Dot 3 jack", func(t *testing.T) {
		r := newRig(t)
		r.plug(true)
		f := donut.jack.dev
		r.setQueue(2048, nil) // two periods at 48 kHz
		at, audible, plain := sessionQueue(t, r.o, 10)
		checkTold(t, at, audible, queued(2048, f.rate))
		if plain != 0 {
			t.Errorf("the voice's Read was taken %d times", plain)
		}
		if s := r.streams()[0]; s.f != f {
			t.Errorf("opened in %+v, want the jack's %+v", s.f, f)
		}
	})

	t.Run("the clock", func(t *testing.T) {
		r := newRig(t) // its open fakes the PCM in any format it is given
		r.o.prof = luna
		f := luna.devFormat()
		r.setQueue(f.buffer/2, nil)
		at, audible, plain := sessionQueue(t, r.o, 10)
		checkTold(t, at, audible, f.latency()/2)
		if plain != 0 {
			t.Errorf("the voice's Read was taken %d times", plain)
		}
		if s := r.streams()[0]; s.f != f {
			t.Errorf("opened in %+v, want %+v", s.f, f)
		}
	})
}

// Without a measurement the ring is taken as full, as before: the device
// not answering, or answering with a value that is not the queue. One
// Warn per session with what the device said, never one per period.
func TestSessionQueueFallback(t *testing.T) {
	r := newRig(t)
	var buf bytes.Buffer
	r.o.Log = slog.New(slog.NewTextHandler(&buf, nil))
	f := donut.devFormat()
	for _, c := range []struct {
		name   string
		frames int
		err    error
	}{
		{"error", 0, errors.New("refused")},
		{"over the ring", f.buffer + f.period + 1, nil},
		{"negative", -1, nil},
	} {
		r.setQueue(c.frames, c.err)
		at, audible, _ := sessionQueue(t, r.o, 20) // many periods
		checkTold(t, at, audible, f.latency())
	}
	log := buf.String()
	if n := strings.Count(log, `level=WARN msg="playback queue`); n != 3 {
		t.Errorf("%d fallback lines over three sessions of 20 steps, want 3 (one per session):\n%s", n, log)
	}
	for _, want := range []string{"err=refused", "frames=" + strconv.Itoa(f.buffer+f.period+1), "frames=-1"} {
		if !strings.Contains(log, want) {
			t.Errorf("the fallback lines lack %q:\n%s", want, log)
		}
	}

	// reported as none measured, with the count
	buf.Reset()
	r.setQueue(-1, nil)
	sessionQueue(t, r.o, 100)
	line := ""
	for _, l := range strings.Split(buf.String(), "\n") {
		if strings.Contains(l, `msg="playback queue" queue_ms=-1`) {
			line = l
		}
	}
	if line == "" || attr(line, "latency_ms") != "128" || attr(line, "fallbacks") == "" || attr(line, "fallbacks") == "0" {
		t.Errorf("the fallback's queue report:\n%s", buf.String())
	}
}
