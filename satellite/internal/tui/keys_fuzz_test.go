package tui

import (
	"bytes"
	"testing"
	"unicode/utf8"
)

// The key decoder on any byte stream: every event is well-formed, nothing
// is emitted twice or lost, what is left over is the input's tail, and a
// read that cut the stream anywhere (byte by byte is the worst case) gives
// the same events as one read with everything, as long as the ESC timeout
// does not fire in between (the terminal's loop keeps the partial bytes).
func FuzzDecodeKeys(f *testing.F) {
	f.Add([]byte("abc\x1b[B\x1b[Ad"))
	f.Add([]byte("\x1b[<0;10;20M\x1b[<64;5;5M\x1b[<0;3;4m"))
	f.Add([]byte("\x1b[1;5A\x1bOA\xc3\xa4\xf0\x9f\x98\x80"))
	f.Add([]byte("\x1b[1;"))
	f.Add([]byte("\xc3"))
	f.Add([]byte("\x1b"))
	f.Add([]byte("\x1b[<-5;-3;-1M\x1b[<0;3;4M"))
	f.Add([]byte("\x00\x1f\x7f\x08\r\n\t"))
	f.Add([]byte("\x1b[\x1b[\x1bO\x1bO"))
	f.Add([]byte("\xff\xfe\x80\xbf\xc0\xc1\xf5\xed\xa0\x80\xef\xbf\xbd"))
	f.Add([]byte("\x1b[99999999999999999999;5A\x1b[<1;2M\x1b[<;1;2M"))
	f.Fuzz(func(t *testing.T, data []byte) {
		data = append([]byte(nil), data...)
		var whole []Event
		rest, partial := decodeAll(data, func(e Event) { whole = append(whole, e) })
		checkEvents(t, data, whole)
		if len(rest) > len(data) || (len(rest) > 0 && !bytes.HasSuffix(data, rest)) {
			t.Errorf("leftover %q is not the tail of %q", rest, data)
		}
		if partial && len(rest) == 0 {
			t.Errorf("waiting with nothing left")
		}

		// the same bytes one per read, as the terminal's loop buffers them
		var split []Event
		buf := []byte(nil)
		for i := 0; i < len(data); i++ {
			buf = append(buf, data[i])
			var p bool
			for len(buf) > 0 && !p {
				buf, p = decodeKeys(buf, func(e Event) { split = append(split, e) })
			}
		}
		if !bytes.Equal(buf, rest) {
			t.Errorf("byte by byte leaves %q, one read leaves %q", buf, rest)
		}
		if len(split) != len(whole) {
			t.Errorf("byte by byte gives %d events, one read %d", len(split), len(whole))
		}
		for i := range split {
			if i >= len(whole) || split[i] != whole[i] {
				t.Errorf("event %d: byte by byte %+v, one read %+v", i, split[i], whole[i])
				break
			}
		}
	})
}

// checkEvents: every event the decoder emits is one a view can act on:
// a known kind, a real character, a Ctrl letter in the decoder's range
// ('`' for NUL to 0x7f for Ctrl-_), a mouse event with its fields in range,
// and nothing but the key for the other kinds. A key takes at least one
// byte, so there can never be more events than bytes.
func checkEvents(t *testing.T, data []byte, evs []Event) {
	t.Helper()
	for i, e := range evs {
		if e.Kind < KeyRune || e.Kind > EventMouse {
			t.Errorf("event %d: kind %d is not a key", i, e.Kind)
			continue
		}
		switch e.Kind {
		case KeyRune:
			if e.R < 0 || e.R > utf8.MaxRune || (e.R >= 0xD800 && e.R < 0xE000) || e.W != 0 || e.H != 0 || e.X != 0 || e.Y != 0 || e.Button != 0 || e.Wheel != 0 {
				t.Errorf("event %d: bad rune event %+v", i, e)
			}
		case KeyCtrl:
			if e.R < '`' || e.R > 0x7f {
				t.Errorf("event %d: ctrl rune %q out of range", i, e.R)
			}
		case EventMouse:
			if e.Button < 0 || e.Button > 3 || e.Wheel < -1 || e.Wheel > 1 || e.R != 0 {
				t.Errorf("event %d: bad mouse event %+v", i, e)
			}
		default:
			if e.R != 0 || e.W != 0 || e.H != 0 || e.X != 0 || e.Y != 0 || e.Button != 0 || e.Wheel != 0 {
				t.Errorf("event %d: kind %d carries %+v", i, e.Kind, e)
			}
		}
	}
	if len(evs) > len(data) {
		t.Errorf("%d events from %d bytes: a key was emitted twice", len(evs), len(data))
	}
}
