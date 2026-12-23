package hw

import (
	"encoding/binary"
	"slices"
	"testing"
)

// Both kernel layouts of input_event must decode: the 64-bit one (16-byte
// timeval) and the 32-bit one of the Echo Dot (8-byte timeval).
func TestKeyEventsIn(t *testing.T) {
	for _, tv := range []int{8, 16} {
		var buf []byte
		ev := func(typ, code uint16, val uint32) {
			b := make([]byte, tv+8)
			binary.LittleEndian.PutUint16(b[tv:], typ)
			binary.LittleEndian.PutUint16(b[tv+2:], code)
			binary.LittleEndian.PutUint32(b[tv+4:], val)
			buf = append(buf, b...)
		}
		ev(1, KeyMute, 1)
		ev(3, 0, 0) // EV_SYN: skipped
		ev(1, KeyVolumeUp, 2)
		buf = append(buf, 1, 2, 3) // a torn record: ignored
		var got []KeyEvent
		keyEventsIn(tv, buf, func(k KeyEvent) { got = append(got, k) })
		want := []KeyEvent{{KeyMute, 1}, {KeyVolumeUp, 2}}
		if !slices.Equal(got, want) {
			t.Errorf("timeval %d bytes: got %v, want %v", tv, got, want)
		}
	}
}

// The native layout is one of the two.
func TestEventSize(t *testing.T) {
	if eventSize != 16 && eventSize != 24 {
		t.Fatalf("input_event size %d: neither the 32- nor the 64-bit layout", eventSize)
	}
}
