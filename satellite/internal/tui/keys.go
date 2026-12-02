package tui

import (
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Keys: the terminal's escape sequences (arrows, Home/End, function-free)
// and plain characters. Control characters arrive as KeyCtrl with the
// letter (Ctrl-C = KeyCtrl 'c'), because raw mode delivers them as bytes.
type Key int

const (
	KeyRune Key = iota
	KeyUp
	KeyDown
	KeyLeft
	KeyRight
	KeyHome
	KeyEnd
	KeyPgUp
	KeyPgDn
	KeyEnter
	KeyEsc
	KeyTab
	KeyBacktab
	KeyBackspace
	KeyDelete
	KeyCtrl
	// EventResize, EventSignal and EventEOF are not keys but travel on the
	// same channel: W/H are the new size, R the signal number. EventMouse is
	// an SGR mouse report: X/Y the cell (Wheel 0), or a wheel step (Wheel
	// +1 up, -1 down, X/Y where it happened).
	EventResize
	EventSignal
	EventEOF
	EventMouse
)

// Event is one key press, resize, signal or end of input.
type Event struct {
	Kind   Key
	R      rune
	W, H   int
	X, Y   int // EventMouse
	Button int // EventMouse: 0 left, 1 middle, 2 right, 3 release
	Wheel  int // EventMouse: +1 up, -1 down, 0 a click
}

// escWait: how long a lone ESC may take to be followed by the rest of an
// escape sequence before it counts as the Esc key (xterm sends sequences in
// one piece; a user pressing Alt+x is not supported and reads as Esc, x).
const escWait = 40 * time.Millisecond

// decode reads chunks from the terminal and turns them into events.
func (t *Terminal) decode() {
	var (
		buf     []byte
		timer   *time.Timer
		timeout <-chan time.Time
	)
	emit := func(e Event) { t.send(e) }
	for {
		// everything that's in, not one key per read (a read with several
		// keys once left the rest behind: each later key brought out an
		// older one, 13 behind over ssh from Termux)
		var partial bool
		for len(buf) > 0 && !partial {
			buf, partial = decodeKeys(buf, emit)
		}
		if partial && timer == nil {
			timer = time.NewTimer(escWait)
			timeout = timer.C
		} else if !partial && timer != nil {
			timer.Stop()
			timer, timeout = nil, nil
		}
		select {
		case <-t.stop:
			if timer != nil {
				timer.Stop()
			}
			return
		case chunk, ok := <-t.raw:
			if !ok {
				emit(Event{Kind: EventEOF})
				return
			}
			buf = append(buf, chunk...)
		case <-timeout:
			timer, timeout = nil, nil
			// nothing completed the start of a sequence in time: a lone ESC
			// is the Esc key; a broken first byte is dropped; the rest
			// starts fresh
			if buf[0] == 0x1b {
				emit(Event{Kind: KeyEsc})
			}
			buf = buf[1:]
		}
	}
}

// decodeKeys turns the key press at the front of buf into an event and
// returns the rest. waiting is true when the rest is the start of an escape
// sequence or a character that more input may complete.
func decodeKeys(buf []byte, emit func(Event)) (rest []byte, waiting bool) {
	if len(buf) == 0 {
		return buf, false
	}
	b := buf[0]
	switch {
	case b == 0x1b:
		switch {
		case len(buf) == 1:
			return buf, true
		case buf[1] == '[':
			// CSI: parameters, then a final byte 0x40-0x7e
			i := 2
			for i < len(buf) && (buf[i] < 0x40 || buf[i] > 0x7e) {
				i++
			}
			if i >= len(buf) {
				return buf, true
			}
			if buf[2] == '<' { // an SGR mouse report: \x1b[<b;x;yM (press) or m (release)
				if e, ok := sgrMouse(string(buf[3:i]), buf[i] == 'm'); ok {
					emit(e)
				}
				return buf[i+1:], false
			}
			if k, ok := csiKey(string(buf[2:i]), buf[i]); ok {
				emit(k)
			}
			return buf[i+1:], false
		case buf[1] == 'O':
			if len(buf) < 3 {
				return buf, true
			}
			if k, ok := csiKey("", buf[2]); ok {
				emit(k)
			}
			return buf[3:], false
		default:
			emit(Event{Kind: KeyEsc})
			return buf[1:], false
		}
	case b == '\r' || b == '\n':
		emit(Event{Kind: KeyEnter})
		return buf[1:], false
	case b == '\t':
		emit(Event{Kind: KeyTab})
		return buf[1:], false
	case b == 0x7f || b == 0x08:
		emit(Event{Kind: KeyBackspace})
		return buf[1:], false
	case b < 0x20:
		emit(Event{Kind: KeyCtrl, R: rune('a' + b - 1)})
		return buf[1:], false
	}
	r, n := utf8.DecodeRune(buf)
	if r == utf8.RuneError && n <= 1 {
		if utf8.FullRune(buf) {
			return buf[1:], false // a stray byte: skip it
		}
		return buf, true // the first bytes of a character: wait for the rest
	}
	emit(Event{Kind: KeyRune, R: r})
	return buf[n:], false
}

// csiKey maps a CSI sequence (ESC [ params final) to a key; ok is false
// for sequences we don't use (function keys, mouse reports).
// sgrMouse decodes "b;x;y" (1-based cells): 64/65 are the wheel, 0-2 the
// buttons, a release is the button with 3 in xterm's encoding.
func sgrMouse(params string, release bool) (Event, bool) {
	f := strings.Split(params, ";")
	if len(f) != 3 {
		return Event{}, false
	}
	b, e1 := strconv.Atoi(f[0])
	x, e2 := strconv.Atoi(f[1])
	y, e3 := strconv.Atoi(f[2])
	if e1 != nil || e2 != nil || e3 != nil {
		return Event{}, false
	}
	e := Event{Kind: EventMouse, X: x - 1, Y: y - 1}
	switch b & 3 {
	case 0:
		e.Button = 0
	case 1:
		e.Button = 1
	case 2:
		e.Button = 2
	case 3:
		e.Button = 3
	}
	if release && e.Button != 3 {
		e.Button = 3 // xterm marks the release with 3 in the low bits
	}
	if b&64 != 0 { // the wheel: 64 up, 65 down
		e.Wheel, e.Button = 1, 0
		if b&1 != 0 {
			e.Wheel = -1
		}
	}
	return e, true
}

func csiKey(params string, final byte) (Event, bool) {
	n := 1
	if i := strings.IndexByte(params, ';'); i >= 0 {
		params = params[:i]
	}
	if params != "" {
		if v, err := strconv.Atoi(params); err == nil {
			n = v
		} else {
			return Event{}, false // "<0;...M": an SGR mouse report
		}
	}
	switch final {
	case 'A':
		return Event{Kind: KeyUp}, true
	case 'B':
		return Event{Kind: KeyDown}, true
	case 'C':
		return Event{Kind: KeyRight}, true
	case 'D':
		return Event{Kind: KeyLeft}, true
	case 'H':
		return Event{Kind: KeyHome}, true
	case 'F':
		return Event{Kind: KeyEnd}, true
	case 'Z':
		return Event{Kind: KeyBacktab}, true
	case '~':
		switch n {
		case 1, 7:
			return Event{Kind: KeyHome}, true
		case 4, 8:
			return Event{Kind: KeyEnd}, true
		case 3:
			return Event{Kind: KeyDelete}, true
		case 5:
			return Event{Kind: KeyPgUp}, true
		case 6:
			return Event{Kind: KeyPgDn}, true
		}
	}
	return Event{}, false
}
