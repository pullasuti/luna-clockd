package output

import (
	"io"
	"log/slog"
	"testing"
)

// A finished or stopped voice is not kept: its source (a 1.9 MB buffer for an
// announcement) must be free for the GC once the voice is gone, not held in
// the voices array past its length until the next sound.
func TestRemovedVoiceReleased(t *testing.T) {
	o := New(slog.New(slog.NewTextHandler(io.Discard, nil)))
	a := o.Play(NewBuffer(0.1), 1, "voice")
	b := o.Play(NewBuffer(0.1), 1, "media")
	o.Stop(a)
	o.Stop(b)
	if len(o.voices) != 0 {
		t.Fatalf("%d voices left", len(o.voices))
	}
	for i, v := range o.voices[:cap(o.voices)] {
		if v != nil {
			t.Errorf("slot %d past len still holds a voice (%s)", i, v.group)
		}
	}
	// a source that ends by itself goes the same way (the mixer removes it)
	c := NewBuffer(0.1)
	c.Close(nil)
	o.Play(c, 1, "voice")
	o.Mix(make([]float32, 2*480))
	for i, v := range o.voices[:cap(o.voices)] {
		if v != nil {
			t.Errorf("after the mixer: slot %d still holds a voice", i)
		}
	}
}
