// Package termcaps probes what a terminal can do beyond plain text:
// truecolour, the background colour (OSC 11), the Kitty graphics
// protocol, Sixel (DA1), synchronised output (DECRQM 2026) and the pixel
// size of a cell (CSI 16t / CSI 14t). Probe writes every query at once,
// DA1 last, and reads until the DA1 answer arrives (every terminal answers
// it, so when it arrives the earlier answers have arrived) or the timeout
// passes. It never hangs on a terminal that answers nothing.
//
// The terminal must be in raw mode (term.MakeRaw) when the probe runs:
// a cooked tty echoes the queries and holds the answers until a newline.
//
// Reading model. A blocking terminal read cannot be interrupted, and the
// tty's *os.File does not support deadlines (SetReadDeadline answers
// os.ErrNoDeadline; only a non-blocking tty does, see TtyReader). So the
// bytes come over a channel: a Source reads the terminal in its own
// goroutine and Probe selects on its channel against a timer. When Probe
// is given a plain io.Reader instead, it wraps it in a Source that it then
// abandons: the goroutine stays blocked in Read until the next byte
// arrives, then exits. That costs one goroutine on a dead terminal, and
// the bytes that arrive after the probe are lost to the caller. A program
// that keeps reading the terminal afterwards (the TUI) must therefore
// create the Source itself, pass it to Probe and keep its Chunks(): two
// readers on one tty race for the bytes. A reader with a working
// SetReadDeadline (a pollable tty, a test double) is read in place and
// nothing is left behind.
//
// Bytes that are not answers (keystrokes typed during the probe) are
// returned in Caps.Leftover, in order, for the caller's key decoder.
// Control strings (OSC, DCS, APC, PM, SOS) are never keys: a reply to a
// query that was not ours is dropped. CSI sequences that are not replies
// (arrows, mouse reports, function keys) and ESC-prefixed keys go to
// Leftover untouched, including the start of a sequence that a read cut
// in half.
package termcaps

import (
	"bytes"
	"fmt"
	"image/color"
	"io"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/term"
)

// DefaultTimeout is the probe window for timeout <= 0: a local terminal
// answers within a few milliseconds, ssh adds its round trip.
const DefaultTimeout = 200 * time.Millisecond

// queries is what Probe writes, in this order; DA1 last is the sentinel.
const queries = "\x1b]11;?\x07" + // OSC 11: the background colour (BEL-terminated request)
	"\x1b_Gi=31,s=1,v=1,a=q,t=d,f=24;AAAA\x1b\\" + // Kitty graphics: would a 1x1 RGB image display?
	"\x1b[?2026$p" + // DECRQM: is mode 2026 (synchronised output) known?
	"\x1b[16t\x1b[14t" + // the cell size in pixels; the window size in pixels
	"\x1b[18t" + // the text area in cells (for links that pass no window size: adb without shell v2)
	"\x1b[c" // DA1: every terminal answers, so the earlier answers are in by then

// Answered: the terminal answered DA1, so it is a real terminal (even when
// TERM didn't reach the program: adb shells without shell v2).
func (c Caps) Answered() bool { return c.da1 != "" }

// Caps is what the probe found. False, nil and 0 mean "not found";
// String tells "no" (answered) apart from "unknown" (no answer).
type Caps struct {
	TrueColor    bool        // COLORTERM=truecolor|24bit or a known TERM_PROGRAM/TERM; from the environment only
	Background   *color.RGBA // the background colour from OSC 11; nil: unknown
	Dark         bool        // Background's luminance below one half (set with Background; IsDark is the rule)
	Kitty        bool        // the Kitty graphics protocol: the APC query answered OK (TERM=xterm-kitty is a hint only)
	Sixel        bool        // the DA1 answer carries parameter 4
	SyncOutput   bool        // DECRQM 2026 answered set or reset
	CellW, CellH int         // pixels per cell (CSI 16t, or CSI 14t over the cell size); 0: unknown
	Cols, Rows   int         // the text area in cells as the terminal says (CSI 18t); 0: unknown
	Term         string      // TERM and TERM_PROGRAM, for the report
	Leftover     []byte      // bytes read that are not answers (keystrokes): feed them to the key decoder first

	// what answered, for String
	trueSrc  string // the variable that said truecolour
	kittySrc string // "query" or the TERM hint
	kittyRaw string // the APC body after "Gi=31;"
	sawDA1   bool
	da1      string // DA1 parameters after '?'
	decrqm   int    // DECRQM status of mode 2026: -1 unanswered, 0 not recognised, 1-4 recognised
	cellSrc  string // "CSI 16t" or "CSI 14t"
}

// IsDark says whether c is a dark colour: the Rec. 709 luma of the 8-bit
// values (0.2126 R + 0.7152 G + 0.0722 B) below one half.
func IsDark(c color.RGBA) bool {
	return 0.2126*float64(c.R)+0.7152*float64(c.G)+0.0722*float64(c.B) < 127.5
}

// truecolorPrograms: TERM_PROGRAM values of terminals with truecolour
// even when COLORTERM is not set. truecolorTerms: TERM values that say
// it themselves (kitty, ghostty); the others set COLORTERM.
var (
	truecolorPrograms = map[string]bool{"WezTerm": true, "iTerm.app": true, "ghostty": true, "kitty": true}
	truecolorTerms    = map[string]bool{"xterm-kitty": true, "xterm-ghostty": true}
)

// envCaps is the probe's result before any answer: what the environment
// says. env may be nil.
func envCaps(env func(string) string) Caps {
	if env == nil {
		env = func(string) string { return "" }
	}
	t, prog, ct := env("TERM"), env("TERM_PROGRAM"), env("COLORTERM")
	c := Caps{Term: describeTerm(t, prog), decrqm: -1}
	switch {
	case strings.Contains(ct, "truecolor") || strings.Contains(ct, "24bit"):
		c.TrueColor, c.trueSrc = true, "COLORTERM="+ct
	case truecolorPrograms[prog]:
		c.TrueColor, c.trueSrc = true, "TERM_PROGRAM="+prog
	case truecolorTerms[t]:
		c.TrueColor, c.trueSrc = true, "TERM="+t
	}
	if t == "xterm-kitty" {
		c.Kitty, c.kittySrc = true, "TERM=xterm-kitty"
	}
	return c
}

// describeTerm names the terminal: TERM, with TERM_PROGRAM in brackets
// when it adds something.
func describeTerm(t, prog string) string {
	switch {
	case prog == "" || prog == t:
		return t
	case t == "":
		return prog
	}
	return t + " (" + prog + ")"
}

// Chunk is one read from a Source: the bytes and the reader's error, nil
// while the stream goes on. The last Chunk carries the error (io.EOF or
// a read error) and closes the channel.
type Chunk struct {
	Data []byte
	Err  error
}

// A Source reads a blocking terminal in its own goroutine and hands the
// chunks over Chunks, so that a select can stop waiting on time. One
// Source per terminal: NewSource for the tty, Probe over it, then keep
// reading Chunks (or Read) for as long as the program runs. Close ends
// it after the next read; a Source blocked in a dead terminal's Read
// cannot be freed, which is the price of a blocking tty.
type Source struct {
	chunks  chan Chunk
	done    chan struct{}
	once    sync.Once
	mu      sync.Mutex
	pending []byte // Read's part of the current chunk
	perr    error  // Read's pending error
}

// NewSource starts reading r.
func NewSource(r io.Reader) *Source {
	s := &Source{chunks: make(chan Chunk, 4), done: make(chan struct{})}
	go s.read(r)
	return s
}

// Chunks delivers the reads until the reader fails; the channel closes
// after the error.
func (s *Source) Chunks() <-chan Chunk { return s.chunks }

// Close stops the goroutine after its current Read returns. Safe more
// than once; Chunks is not closed by it (the goroutine may be blocked
// in a send), readers stop on their own.
func (s *Source) Close() { s.once.Do(func() { close(s.done) }) }

func (s *Source) read(r io.Reader) {
	buf := make([]byte, 4096)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			select {
			case s.chunks <- Chunk{Data: append([]byte(nil), buf[:n]...)}:
			case <-s.done:
				return
			}
		}
		if err != nil {
			select {
			case s.chunks <- Chunk{Err: err}:
			case <-s.done:
			}
			close(s.chunks)
			return
		}
	}
}

// Read is the same stream as a plain io.Reader: a Source can stand in for
// the terminal file in code that blocks on Read.
func (s *Source) Read(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for len(s.pending) == 0 {
		if s.perr != nil {
			return 0, s.perr
		}
		select {
		case c, ok := <-s.chunks:
			if !ok {
				s.perr = io.EOF
				return 0, io.EOF
			}
			s.pending, s.perr = c.Data, c.Err
		case <-s.done:
			s.perr = io.EOF
			return 0, io.EOF
		}
	}
	n := copy(p, s.pending)
	s.pending = s.pending[n:]
	return n, nil
}

// Probe asks the terminal behind r and w what it can do and returns the
// answer within timeout (DefaultTimeout for <= 0). env is os.Getenv (or a
// test's); nil means an empty environment. r should be a *Source made over
// the tty when the program reads the terminal afterwards (see the package
// comment); a reader with a working SetReadDeadline is read in place.
func Probe(r io.Reader, w io.Writer, env func(string) string, timeout time.Duration) Caps {
	if timeout <= 0 {
		timeout = DefaultTimeout
	}
	if env == nil {
		env = func(string) string { return "" }
	}
	p := &probe{c: envCaps(env), env: env, w: w}
	if r != nil && w != nil {
		if _, err := io.WriteString(w, queries); err == nil {
			switch rd := r.(type) {
			case interface {
				io.Reader
				SetReadDeadline(time.Time) error
			}:
				if rd.SetReadDeadline(time.Now().Add(timeout)) == nil {
					p.readWithDeadline(rd)
					rd.SetReadDeadline(time.Time{})
					break
				}
				p.readChunks(NewSource(rd).Chunks(), timeout)
			case *Source:
				p.readChunks(rd.Chunks(), timeout)
			default:
				p.readChunks(NewSource(r).Chunks(), timeout)
			}
		}
	}
	p.finish()
	return p.c
}

// TtyReader opens the terminal of fd for reading with deadline support:
// os.Stdin's *os.File is not registered with the runtime poller, so its
// SetReadDeadline answers os.ErrNoDeadline; a fresh open of the same tty
// is (Go runs it non-blocking), and Probe over it leaves no goroutine
// behind. The caller then reads that file instead of os.Stdin; the tty's
// modes (term.MakeRaw, term.Restore) are shared either way, but take
// their fd from os.Stdin.Fd(), never from this file's Fd(): Fd() puts a
// pollable file back into blocking mode and its deadlines stop working.
// Linux: the tty is reopened through /proc/self/fd.
func TtyReader(fd int) (*os.File, error) {
	return os.Open("/proc/self/fd/" + strconv.Itoa(fd))
}

// probe is Caps plus what the parser needs between reads.
type probe struct {
	c          Caps
	env        func(string) string
	w          io.Writer // for its Fd, at finish: the cell size from CSI 14t needs the size in cells
	buf        []byte    // the start of a sequence that a read cut in half
	winW, winH int       // CSI 14t: the window in pixels
}

type seqKind int

const (
	seqCSI    seqKind = iota
	seqString         // OSC, DCS, SOS, PM, APC: ends at BEL or ST (ESC \)
	seqOther          // ESC plus one byte: ESC O A (an arrow), ESC 7, a lone ESC and a key
)

// feed parses one read; it keeps the start of an incomplete sequence for
// the next one. Plain bytes and keys go to Leftover at once, so the order
// of the TUI's input survives; the incomplete tail follows at finish.
func (p *probe) feed(b []byte) {
	p.buf = append(p.buf, b...)
	for len(p.buf) > 0 {
		i := bytes.IndexByte(p.buf, 0x1b)
		if i < 0 {
			p.leftover(p.buf)
			p.buf = nil
			return
		}
		if i > 0 {
			p.leftover(p.buf[:i])
			p.buf = p.buf[i:]
		}
		n, kind := sequence(p.buf)
		if n == 0 {
			return
		}
		p.sequence(p.buf[:n], kind)
		p.buf = p.buf[n:]
	}
}

// sequence measures the sequence at the start of b (b[0] is ESC): its
// length and kind, or 0 while it is incomplete.
func sequence(b []byte) (int, seqKind) {
	if len(b) < 2 {
		return 0, seqOther
	}
	switch b[1] {
	case '[': // CSI: parameters and intermediates, then a final byte 0x40-0x7e
		for i := 2; i < len(b); i++ {
			if c := b[i]; c >= 0x40 && c <= 0x7e {
				return i + 1, seqCSI
			}
		}
		return 0, seqCSI
	case ']', 'P', 'X', '^', '_': // a control string: BEL or ST ends it
		for i := 2; i < len(b); i++ {
			switch b[i] {
			case 0x07:
				return i + 1, seqString
			case 0x1b:
				if i+1 >= len(b) {
					return 0, seqString
				}
				if b[i+1] == '\\' {
					return i + 2, seqString
				}
				return i, seqString // cut short: the ESC starts something else
			}
		}
		return 0, seqString
	}
	return 2, seqOther
}

// sequence (the method) takes one complete sequence and sorts it: a reply
// to one of our queries updates the Caps, anything a key could have sent
// goes to Leftover, other control strings are dropped.
func (p *probe) sequence(s []byte, kind seqKind) {
	switch kind {
	case seqOther:
		p.leftover(s)
	case seqCSI:
		body, final := string(s[2:len(s)-1]), s[len(s)-1]
		switch {
		case final == 'c': // device attributes; a key never ends in c
			p.deviceAttributes(body)
		case final == 'y' && strings.ContainsRune(body, '$'):
			p.decrqmReply(body)
		case final == 't' && p.windowOp(body):
		default:
			p.leftover(s)
		}
	default:
		body := stringBody(s)
		switch s[1] {
		case ']':
			if bg, ok := parseBackground(body); ok {
				p.c.Background, p.c.Dark = &bg, IsDark(bg)
			}
		case '_':
			// our query's id is 31; a reply with another id is not ours
			if id, reply, ok := strings.Cut(strings.TrimPrefix(body, "Gi="), ";"); ok && id == "31" {
				p.c.kittySrc, p.c.kittyRaw = "query", reply
				p.c.Kitty = reply == "OK"
			}
		}
		// DCS, SOS, PM (XTVERSION and the like): never a key, dropped
	}
}

// stringBody is a control string without its terminator: BEL, ST (ESC \)
// or nothing (a string cut short by another ESC, which is not part of s).
func stringBody(s []byte) string {
	body := s[2:]
	if n := len(body); n > 0 && body[n-1] == 0x07 {
		return string(body[:n-1])
	} else if n > 1 && body[n-2] == 0x1b && body[n-1] == '\\' {
		return string(body[:n-2])
	}
	return string(body)
}

// deviceAttributes: a DA reply. Only DA1 (parameters after '?') is the
// sentinel; DA2 (>) and DA3 (=) answers, which we did not ask for, are
// consumed without ending the probe.
func (p *probe) deviceAttributes(body string) {
	if !strings.HasPrefix(body, "?") {
		return
	}
	p.c.sawDA1, p.c.da1 = true, body[1:]
	for _, f := range strings.Split(p.c.da1, ";") {
		if f == "4" || strings.HasPrefix(f, "4:") {
			p.c.Sixel = true
		}
	}
}

// decrqmReply: "2026;1$" is mode 2026, status 1 (set); 2 is reset, 3 and 4
// the permanent forms, 0 not recognised.
func (p *probe) decrqmReply(body string) {
	body, ok := strings.CutPrefix(body, "?") // a DEC mode's reply carries the '?', as its query did
	if !ok {
		return
	}
	mode, status, ok := strings.Cut(body, ";")
	if !ok || mode != "2026" {
		return
	}
	st, err := strconv.Atoi(strings.TrimSuffix(status, "$"))
	if err != nil {
		return
	}
	p.c.decrqm, p.c.SyncOutput = st, st != 0
}

// windowOp: "6;20;10" is the cell size in pixels (CSI 16t), "4;600;800"
// the window in pixels (CSI 14t). It reports whether the reply is one of
// ours; anything else is left for the caller.
func (p *probe) windowOp(body string) bool {
	f := strings.Split(body, ";")
	if len(f) != 3 {
		return false
	}
	h, err1 := strconv.Atoi(f[1])
	w, err2 := strconv.Atoi(f[2])
	if err1 != nil || err2 != nil || h <= 0 || w <= 0 || h > 4096 || w > 4096 {
		return false
	}
	switch f[0] {
	case "6":
		p.c.CellH, p.c.CellW, p.c.cellSrc = h, w, "CSI 16t"
	case "4":
		p.winH, p.winW = h, w
	case "8":
		p.c.Rows, p.c.Cols = h, w
	default:
		return false
	}
	return true
}

// finish ends the probe: the incomplete tail is input, and without a
// CSI 16t answer the cell size comes from the window (CSI 14t) over the
// window in cells: term.GetSize on w's fd when it has one, else LINES
// and COLUMNS.
func (p *probe) finish() {
	p.leftover(p.buf)
	p.buf = nil
	if p.c.CellW != 0 || p.winW == 0 {
		return
	}
	var cols, rows int
	if s, ok := p.w.(interface{ Fd() uintptr }); ok {
		cols, rows, _ = term.GetSize(int(s.Fd()))
	}
	if cols == 0 {
		cols, _ = strconv.Atoi(p.env("COLUMNS"))
		rows, _ = strconv.Atoi(p.env("LINES"))
	}
	if cols > 0 && rows > 0 && p.winW/cols > 0 && p.winH/rows > 0 {
		p.c.CellW, p.c.CellH, p.c.cellSrc = p.winW/cols, p.winH/rows, "CSI 14t"
	}
}

func (p *probe) leftover(b []byte) { p.c.Leftover = append(p.c.Leftover, b...) }

// readWithDeadline: the reader stops itself at the deadline.
func (p *probe) readWithDeadline(r interface{ Read([]byte) (int, error) }) {
	buf := make([]byte, 4096)
	for !p.c.sawDA1 {
		n, err := r.Read(buf)
		if n > 0 {
			p.feed(buf[:n])
		}
		if err != nil {
			return
		}
	}
}

// readChunks: a blocking reader over its channel, against the timeout.
func (p *probe) readChunks(ch <-chan Chunk, timeout time.Duration) {
	timer := time.NewTimer(timeout)
	defer timer.Stop()
	for !p.c.sawDA1 {
		select {
		case c, ok := <-ch:
			if !ok {
				return
			}
			if len(c.Data) > 0 {
				p.feed(c.Data)
			}
			if c.Err != nil {
				return
			}
		case <-timer.C:
			return
		}
	}
}

// parseBackground: an OSC 11 reply body, "11;rgb:RRRR/GGGG/BBBB" with
// 1 to 4 hex digits per channel (xterm's XParseColor scaling: f, ff,
// fff and ffff are all white).
func parseBackground(body string) (color.RGBA, bool) {
	var out color.RGBA
	rest, ok := strings.CutPrefix(body, "11;")
	if !ok {
		return out, false
	}
	rgb, ok := strings.CutPrefix(rest, "rgb:")
	if !ok {
		return out, false
	}
	parts := strings.Split(rgb, "/")
	if len(parts) != 3 {
		return out, false
	}
	out.A = 0xff
	for i, part := range parts {
		if len(part) < 1 || len(part) > 4 {
			return out, false
		}
		v, err := strconv.ParseUint(part, 16, 32)
		if err != nil {
			return out, false
		}
		max := uint64(1)<<(4*len(part)) - 1
		b := uint8((float64(v)*255 + float64(max)/2) / float64(max))
		switch i {
		case 0:
			out.R = b
		case 1:
			out.G = b
		case 2:
			out.B = b
		}
	}
	return out, true
}

// String is the report of clocktui -caps: one capability per line, yes,
// no or unknown, with the raw answer.
func (c Caps) String() string {
	var b strings.Builder
	name := c.Term
	if name == "" {
		name = "unknown (no TERM)"
	}
	fmt.Fprintf(&b, "terminal: %s\n", name)
	switch {
	case c.TrueColor:
		fmt.Fprintf(&b, "truecolour: yes (%s)\n", c.trueSrc)
	default:
		b.WriteString("truecolour: no (nothing in TERM, COLORTERM or TERM_PROGRAM says so)\n")
	}
	if c.Background != nil {
		mood := "light"
		if c.Dark {
			mood = "dark"
		}
		fmt.Fprintf(&b, "background: #%02x%02x%02x, %s (OSC 11)\n", c.Background.R, c.Background.G, c.Background.B, mood)
	} else {
		b.WriteString("background: unknown (no OSC 11 answer)\n")
	}
	switch {
	case c.kittySrc == "query":
		fmt.Fprintf(&b, "kitty graphics: %s (query: Gi=31;%s)\n", yesNo(c.Kitty), c.kittyRaw)
	case c.kittySrc != "":
		fmt.Fprintf(&b, "kitty graphics: yes (%s, no answer)\n", c.kittySrc)
	default:
		b.WriteString("kitty graphics: unknown (no answer)\n")
	}
	if c.sawDA1 {
		fmt.Fprintf(&b, "sixel: %s (DA1: ?%sc)\n", yesNo(c.Sixel), c.da1)
	} else {
		b.WriteString("sixel: unknown (no DA1 answer)\n")
	}
	if c.decrqm >= 0 {
		fmt.Fprintf(&b, "sync output: %s (DECRQM 2026: %s)\n", yesNo(c.SyncOutput), decrqmName(c.decrqm))
	} else {
		b.WriteString("sync output: unknown (no DECRQM answer)\n")
	}
	if c.CellW > 0 {
		fmt.Fprintf(&b, "cell size: %dx%d px (%s)\n", c.CellW, c.CellH, c.cellSrc)
	} else {
		b.WriteString("cell size: unknown (no CSI 16t or 14t answer)\n")
	}
	if c.Cols > 0 {
		fmt.Fprintf(&b, "text area: %dx%d cells (CSI 18t)\n", c.Cols, c.Rows)
	} else {
		b.WriteString("text area: unknown (no CSI 18t answer)\n")
	}
	return b.String()
}

var decrqmStatus = [...]string{"not recognised", "set", "reset", "permanently set", "permanently reset"}

func decrqmName(st int) string {
	if st >= 0 && st < len(decrqmStatus) {
		return decrqmStatus[st]
	}
	return strconv.Itoa(st)
}

func yesNo(b bool) string {
	if b {
		return "yes"
	}
	return "no"
}
