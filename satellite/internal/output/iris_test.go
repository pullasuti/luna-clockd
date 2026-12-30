package output

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/yobert/alsa"

	"lenovo-satellite/internal/board"
)

// The Smart Clock with Alexa's speaker is not driven yet: the board gets the
// profile without a device (TestNoneProfile), so nothing of the Essential's
// playback path runs there: no ALSA open, no mixer socket, no amp gate, and
// every voice ends at once instead of waiting for a mixer. The other boards
// keep their profiles.
func TestIrisProfile(t *testing.T) {
	var opens atomic.Int32
	oldCards := openCards
	openCards = func() ([]*alsa.Card, error) { opens.Add(1); return nil, errors.New("no cards on this machine") }
	t.Cleanup(func() { openCards = oldCards })

	if p := profileFor(board.Iris); !p.none() || p.latency() != 0 || p.gate || p.jack != nil || p.encode != nil {
		t.Errorf("the Smart Clock with Alexa's profile is not the one without a device: %+v", p)
	}
	if profileFor(board.Luna).name != "hw:0,2" || profileFor(board.Biscuit).name != "hw:0,23" || profileFor(board.Donut).name != "hw:0,6" || profileFor(board.Kind(9)).name != "hw:0,2" {
		t.Error("the Essential's, a Dot's or an unknown board's profile changed")
	}

	var buf bytes.Buffer
	o := New(slog.New(slog.NewTextHandler(&buf, nil)))
	o.prof = profileFor(board.Iris)
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := o.Run(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run without a device: %v, want ctx's error", err)
	}
	if opens.Load() != 0 {
		t.Fatalf("Run went to the ALSA open path %d time(s)", opens.Load())
	}
	if lines := strings.Split(strings.TrimSpace(buf.String()), "\n"); len(lines) != 1 || !strings.Contains(lines[0], "speaker: this board has no playback device") {
		t.Errorf("Run without a device logged %q, want one line saying so", lines)
	}
	if o.Open() || o.OnJack() || o.Xruns() != 0 {
		t.Error("a stream that was never opened shows as open, on the jack or xrunned")
	}

	v := o.Play(NewSamples(make([]float32, 480), 0), 1, "alert")
	select {
	case <-v.Done():
	default:
		t.Fatal("a voice is playing on a board that cannot play")
	}
	if !v.stopped || o.Busy("alert") || len(o.voices) != 0 {
		t.Errorf("the dropped voice is kept: stopped %v, busy %v, %d voices", v.stopped, o.Busy("alert"), len(o.voices))
	}
	// a stream fed into the mixer is aborted too, so its writer returns at
	// once instead of blocking on a full buffer
	b := NewBuffer(0.01)
	v2 := o.Play(b, 1, "voice")
	if !v2.stopped {
		t.Error("a buffered voice did not end at once on a board that cannot play")
	}
	done := make(chan bool, 1)
	go func() {
		b.Write(make([]float32, 48000*2)) // far more than the buffer holds
		done <- true
	}()
	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Error("a writer blocked on a buffer nobody plays")
	}
}
