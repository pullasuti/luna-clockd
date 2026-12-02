package termcaps

import (
	"bytes"
	"reflect"
	"strconv"
	"strings"
	"testing"
)

// The probe's parser on any byte stream, fed in one read or in chunks of
// any size (an answer the tty cut in half, keystrokes between the answers):
// no panic, no hang, the same Caps either way, and Leftover is exactly
// the input minus the control strings and the CSI replies to our queries
// (computed again here, apart from the parser, by keyBytes) — so every
// byte a key sent comes through, in order, and nothing else does.
func FuzzProbeFeed(f *testing.F) {
	f.Add([]byte("\x1b]11;rgb:0000/0000/0000\x07\x1b_Gi=31;OK\x1b\\\x1b[?2026;1$y\x1b[6;20;10t\x1b[?1;2c"), uint16(1))
	f.Add([]byte("a\x1b[A\x1b]11;rgb:ffff/ffff/ffff\x1b\\b\x1b[<0;3;4M\x1b[?4;2c\x1b[D"), uint16(3))
	f.Add([]byte("\x1b]11;rgb:1/2/3"), uint16(2))
	f.Add([]byte("\x1b[\x1b]\x07\x1bP\x1b\\\x1bX\x1b^"), uint16(5))
	f.Add([]byte("\x1b[6;0;0t\x1b[4;5000;1t\x1b[8;24;80t\x1b[999999999999999999999;1;1t"), uint16(4))
	f.Add([]byte("\x1b[?2026;0$y\x1b[?2026;5$y\x1b[?1$y\x1b[2026;1$y"), uint16(1))
	f.Add([]byte("\x1b_Gi=32;OK\x1b\\\x1b_Gi=31;ERR\x07"), uint16(7))
	f.Add([]byte("ab\x1bO\x1bO"), uint16(1))
	f.Add([]byte("\x1b[?65;1;2;3;4;7c\x1b[>1;10;0c\x1b[=1;2c"), uint16(9))
	f.Fuzz(func(t *testing.T, data []byte, chunk uint16) {
		env := func(string) string { return "" }
		whole := &probe{c: envCaps(env), env: env}
		whole.feed(data)
		whole.finish()
		if want := keyBytes(data); !bytes.Equal(whole.c.Leftover, want) {
			t.Fatalf("leftover %q, want %q (input %q)", whole.c.Leftover, want, data)
		}
		_ = whole.c.String() // the report of whatever was parsed

		split := &probe{c: envCaps(env), env: env}
		n := int(chunk%23) + 1
		for i := 0; i < len(data); i += n {
			split.feed(data[i:min(i+n, len(data))])
		}
		split.finish()
		if !reflect.DeepEqual(whole.c, split.c) {
			t.Errorf("fed in chunks of %d the caps differ:\n whole %+v\n split %+v", n, whole.c, split.c)
		}
	})
}

// keyBytes is what has to come back in Caps.Leftover for input b: every
// byte except control strings (OSC, DCS, SOS, PM, APC) and the CSI replies
// to the probe's queries (DA, DECRQM, a window-size report with sane
// numbers). Written apart from the parser, from the package comment.
func keyBytes(b []byte) []byte {
	var out []byte
	for len(b) > 0 {
		if b[0] != 0x1b {
			i := bytes.IndexByte(b, 0x1b)
			if i < 0 {
				return append(out, b...)
			}
			out, b = append(out, b[:i]...), b[i:]
			continue
		}
		if len(b) < 2 {
			return append(out, b...) // incomplete at the end: input
		}
		switch b[1] {
		case '[':
			i := 2
			for i < len(b) && (b[i] < 0x40 || b[i] > 0x7e) {
				i++
			}
			if i >= len(b) {
				return append(out, b...)
			}
			if !replyCSI(string(b[2:i]), b[i]) {
				out = append(out, b[:i+1]...)
			}
			b = b[i+1:]
		case ']', 'P', 'X', '^', '_':
			i, done := 2, false
			for i < len(b) && !done {
				switch b[i] {
				case 0x07:
					i, done = i+1, true
				case 0x1b:
					if i+1 >= len(b) {
						i = len(b) + 1 // unterminated: the ESC is the last byte
					} else if b[i+1] == '\\' {
						i, done = i+2, true
					} else {
						done = true // cut short: the ESC starts the next sequence
					}
				default:
					i++
				}
			}
			if !done {
				return append(out, b...) // unterminated at the end: the incomplete tail is input
			}
			b = b[i:]
		default:
			out, b = append(out, b[0], b[1]), b[2:]
		}
	}
	return out
}

// replyCSI: a CSI body and final byte that answers one of the probe's
// queries (so it is not a key).
func replyCSI(body string, final byte) bool {
	switch final {
	case 'c':
		return true
	case 'y':
		return strings.ContainsRune(body, '$')
	case 't':
		f := strings.Split(body, ";")
		if len(f) != 3 || (f[0] != "6" && f[0] != "4" && f[0] != "8") {
			return false
		}
		h, e1 := strconv.Atoi(f[1])
		w, e2 := strconv.Atoi(f[2])
		return e1 == nil && e2 == nil && h >= 1 && h <= 4096 && w >= 1 && w <= 4096
	}
	return false
}
