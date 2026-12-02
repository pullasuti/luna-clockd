package tui

import (
	"errors"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"golang.org/x/term"

	"lenovo-satellite/internal/termcaps"
)

// Mouse: whether the terminal's mouse reporting is switched on (the
// program's -no-mouse flag turns it off; dumb terminals get none).
var Mouse = true

// Terminal puts the tty into raw mode and the alternate screen and always
// puts it back: on return, on a panic (main defers Close) and on signals
// (Ctrl-C is a key in raw mode; SIGHUP is a dropped adb or ssh session).
// Keys and resizes arrive on Events until Close.
type Terminal struct {
	in, out *os.File
	state   *term.State
	events  chan Event
	raw     chan []byte
	stop    chan struct{}
	sigs    chan os.Signal
	once    sync.Once
	err     error
	src     *termcaps.Source
	// Caps: what the terminal said it can do (asked once at Open)
	Caps termcaps.Caps
}

// ErrNotTerminal: stdin is not a tty (adb shell without -t, a pipe).
var ErrNotTerminal = errors.New("not a terminal: run me in a terminal (adb shell -t, ssh -t)")

// Open switches to the alternate screen and raw mode.
func Open() (*Terminal, error) {
	in, out := os.Stdin, os.Stdout
	fd := int(in.Fd())
	if !term.IsTerminal(fd) {
		return nil, ErrNotTerminal
	}
	state, err := term.MakeRaw(fd)
	if err != nil {
		return nil, err
	}
	t := &Terminal{in: in, out: out, state: state,
		events: make(chan Event, 16), raw: make(chan []byte, 4),
		stop: make(chan struct{}), sigs: make(chan os.Signal, 4)}
	// alternate screen, no autowrap (a full last column must not scroll),
	// cursor hidden
	t.out.WriteString("\x1b[?1049h\x1b[?7l\x1b[?25l")
	if Mouse {
		// press and release reports, SGR encoded (\x1b[<b;x;yM), so a click
		// on a tab or a row is one event with its cell
		t.out.WriteString("\x1b[?1000h\x1b[?1006h")
	}
	signal.Notify(t.sigs, syscall.SIGWINCH, syscall.SIGINT, syscall.SIGTERM, syscall.SIGHUP)
	// one reader for the tty: the probe's Source, then the keys from it
	t.src = termcaps.NewSource(in)
	t.Caps = termcaps.Probe(t.src, out, os.Getenv, ProbeTimeout)
	go t.read()
	go t.decode()
	go t.watchSignals()
	return t, nil
}

// Events delivers keys and resizes.
func (t *Terminal) Events() <-chan Event { return t.events }

// Size is the terminal size in cells: the tty's, else what the terminal
// said at start (an adb shell without shell v2 passes no window size: 0x0),
// else 80x24.
func (t *Terminal) Size() (w, h int) {
	w, h, err := term.GetSize(int(t.out.Fd()))
	if err == nil && w > 0 && h > 0 {
		return w, h
	}
	if t.Caps.Cols > 0 && t.Caps.Rows > 0 {
		return t.Caps.Cols, t.Caps.Rows
	}
	return 80, 24
}

// SetTitle names the window (where the terminal supports it).
func (t *Terminal) SetTitle(title string) {
	t.out.WriteString("\x1b]0;" + title + "\x07")
}

// Close shows the cursor, leaves the alternate screen and restores the
// terminal modes. Safe to call more than once.
func (t *Terminal) Close() error {
	t.once.Do(func() {
		close(t.stop)
		signal.Stop(t.sigs)
		if t.src != nil {
			t.src.Close()
		}
		if Mouse {
			t.out.WriteString("\x1b[?1006l\x1b[?1000l")
		}
		t.out.WriteString("\x1b[?25h\x1b[?7h\x1b[?1049l")
		if t.state != nil {
			t.err = term.Restore(int(t.in.Fd()), t.state)
			t.state = nil
		}
	})
	return t.err
}

// ProbeTimeout: how long Open waits for the terminal's answers (one that
// answers nothing costs this once at start).
var ProbeTimeout = 200 * time.Millisecond

// read passes the Source's reads on, after the keys typed during the probe.
func (t *Terminal) read() {
	if len(t.Caps.Leftover) > 0 {
		select {
		case t.raw <- t.Caps.Leftover:
		case <-t.stop:
			return
		}
	}
	for {
		var c termcaps.Chunk
		select {
		case c = <-t.src.Chunks():
		case <-t.stop:
			return
		}
		if len(c.Data) > 0 {
			select {
			case t.raw <- c.Data:
			case <-t.stop:
				return
			}
		}
		if c.Err != nil {
			close(t.raw)
			return
		}
	}
}

// watchSignals: a resize is an event; a signal that would end the process
// restores the terminal first (the loop then ends through EventSignal).
func (t *Terminal) watchSignals() {
	for {
		select {
		case <-t.stop:
			return
		case s := <-t.sigs:
			if s == syscall.SIGWINCH {
				w, h := t.Size()
				t.send(Event{Kind: EventResize, W: w, H: h})
				continue
			}
			t.Close()
			t.send(Event{Kind: EventSignal, R: rune(s.(syscall.Signal))})
			return
		}
	}
}

func (t *Terminal) send(e Event) {
	select {
	case t.events <- e:
	case <-t.stop:
	}
}
