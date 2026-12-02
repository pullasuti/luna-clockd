package tui

import (
	"testing"
	"time"
)

// Several keys in one read all come out at once (it was one key per read).
func TestDecodeAllKeysInARead(t *testing.T) {
	tm := &Terminal{events: make(chan Event, 64), raw: make(chan []byte, 4), stop: make(chan struct{})}
	go tm.decode()
	defer close(tm.stop)
	tm.raw <- []byte("abc\x1b[B\x1b[Ad")
	want := []Event{{Kind: KeyRune, R: 'a'}, {Kind: KeyRune, R: 'b'}, {Kind: KeyRune, R: 'c'}, {Kind: KeyDown}, {Kind: KeyUp}, {Kind: KeyRune, R: 'd'}}
	for i, w := range want {
		select {
		case e := <-tm.events:
			if e.Kind != w.Kind || e.R != w.R {
				t.Fatalf("event %d: %+v, want %+v", i, e, w)
			}
		case <-time.After(time.Second):
			t.Fatalf("event %d never came: keys held back", i)
		}
	}
}
