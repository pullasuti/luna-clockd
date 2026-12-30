package main

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/output"
)

// The Echo Dot 3 (board.Donut) is a Dot on the platform (names, Wi-Fi, the
// reset, the line out, the microphones: its own TDM capture through the Dot
// 2's loop) but not all of the hardware clockd drives yet: no clock's radio
// (its speaker and jack are output's, tested there). These tests stand
// where the board keeps each of the clock's and the Dot 2's paths from it.

// pathRig stands in for a board's three microphone loops (the Dot's, the
// clock's, the Smart Clock with Alexa's) and its two button readers, and
// notes which ran; like the real ones they run until ctx ends.
type pathRig struct {
	mu  sync.Mutex
	ran []string
}

func (r *pathRig) standIn(t *testing.T) {
	t.Helper()
	od, oc, op, bd, bc := dotMics, clockMics, pdmMics, dotButtons, clockButtons
	wait := func(which string, ctx context.Context) {
		r.mu.Lock()
		r.ran = append(r.ran, which)
		r.mu.Unlock()
		<-ctx.Done()
	}
	dotMics = func(_ *micSource, ctx context.Context) { wait("array", ctx) }
	clockMics = func(_ *micSource, ctx context.Context) { wait("clock mics", ctx) }
	pdmMics = func(_ *micSource, ctx context.Context) { wait("PDM pair", ctx) }
	dotButtons = func(_ *daemon, ctx context.Context) { wait("Dot buttons", ctx) }
	clockButtons = func(_ *daemon, ctx context.Context) { wait("keypad", ctx) }
	t.Cleanup(func() { dotMics, clockMics, pdmMics, dotButtons, clockButtons = od, oc, op, bd, bc })
}

// paths is what ran so far, in order.
func (r *pathRig) paths() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.ran...)
}

// untilPaths waits for n paths to have run, or says what ran after 2 s.
func (r *pathRig) untilPaths(t *testing.T, n int) []string {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(5 * time.Millisecond) {
		if got := r.paths(); len(got) >= n || time.Now().After(deadline) {
			return got
		}
	}
}

// The three boards, by name.
var donutBoards = []struct {
	why  string
	kind board.Kind
}{
	{"the clock", board.Luna},
	{"the Dot 2", board.Biscuit},
	{"the Dot 3", board.Donut},
}

// The microphone source by board: the Echo Dot 3 runs the Dot 2's loop (its
// own capture through runArray: mute, retries), the Dot 2 its array only,
// the clock its own only; no vendor service is started on a Dot, and
// nothing is logged about microphones that are not clockd's.
func TestMicSourceOnDonut(t *testing.T) {
	want := map[board.Kind]string{board.Luna: "clock mics", board.Biscuit: "array", board.Donut: "array"}
	for _, b := range donutBoards {
		t.Run(b.why, func(t *testing.T) {
			var r pathRig
			r.standIn(t)
			var buf syncBuf
			d := statusDaemon(t, b.kind)
			d.log = quietLog(&buf)
			ms := &micSource{d: d, aecDir: t.TempDir()}
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan struct{})
			go func() { ms.run(ctx); close(done) }()

			got := r.untilPaths(t, 1)
			select {
			case <-done:
				t.Fatal("run returned while the daemon runs")
			default:
			}
			cancel()
			<-done

			if len(got) != 1 || got[0] != want[b.kind] {
				t.Fatalf("ran %q, want %q", got, want[b.kind])
			}
			if strings.Contains(buf.String(), "not yet") {
				t.Errorf("logged %q, want nothing about microphones that are not clockd's", strings.TrimSpace(buf.String()))
			}
			if b.kind != board.Luna {
				if ms.vendorOn {
					t.Error("a Dot believes it started iot_audio_capture")
				}
				if act, err, filt, _, _ := ms.status(); act != "" || err != "" || filt {
					t.Errorf("a source shows as running: %q %q %v", act, err, filt)
				}
			}
		})
	}
}

// The Dot's buttons reader runs on both Echo Dots (the Dot 2's and, for the
// Dot 3, with the same key codes and its own mute file: dotbuttons.go) and
// the clock's keypad never there; it reads until ctx ends. The clock reads
// its keypad only.
func TestButtonsOnDonut(t *testing.T) {
	for _, b := range donutBoards {
		t.Run(b.why, func(t *testing.T) {
			var r pathRig
			r.standIn(t)
			var buf syncBuf
			d := statusDaemon(t, b.kind)
			d.log = quietLog(&buf)
			ctx, cancel := context.WithCancel(context.Background())
			defer cancel()
			done := make(chan struct{})
			go func() { d.runButtons(ctx); close(done) }()

			got := r.untilPaths(t, 1)
			select {
			case <-done:
				t.Fatal("runButtons returned while the keys are read")
			default:
			}
			cancel()
			<-done

			want := map[board.Kind]string{board.Luna: "keypad", board.Biscuit: "Dot buttons", board.Donut: "Dot buttons"}[b.kind]
			if len(got) != 1 || got[0] != want {
				t.Fatalf("ran %q, want %q", got, want)
			}
			if strings.Contains(buf.String(), "not yet") {
				t.Errorf("logged %q, want nothing about buttons that are not clockd's yet", strings.TrimSpace(buf.String()))
			}
		})
	}
}

// The page's status reports the Dot 3 as a Dot with the Dot 2's line out:
// the xruns (0: no microphones yet on the Dot 3, so nothing recovers) and
// audio_output, which tells a Dot's speaker from its jack. The clock has
// neither.
func TestStatusOnDonut(t *testing.T) {
	for _, c := range []struct {
		kind           board.Kind
		xruns, lineOut bool
	}{{board.Luna, false, false}, {board.Biscuit, true, true}, {board.Donut, true, true}} {
		d := statusDaemon(t, c.kind)
		d.out = output.New(quietLog(&syncBuf{}))
		s := (&webBackend{d: d, tk: d.tk, usb: &usbSock{}}).Status()
		if _, ok := s["out_xruns"]; ok != c.xruns {
			t.Errorf("%v: out_xruns reported %v, want %v", c.kind, ok, c.xruns)
		}
		if c.xruns && s["out_xruns"] != uint64(0) {
			t.Errorf("%v: out_xruns %v without a stream", c.kind, s["out_xruns"])
		}
		if _, ok := s["audio_output"]; ok != c.lineOut {
			t.Errorf("%v: audio_output reported %v, want %v", c.kind, ok, c.lineOut)
		}
	}
}

// The settings reset is a Dot's: on the Echo Dot 3 the page's reset clears
// the settings and asks for the restart, as on the Dot 2.
func TestResetSettingsOnDonut(t *testing.T) {
	dir := t.TempDir()
	cfg := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfg, []byte("{}"), 0o644); err != nil {
		t.Fatal(err)
	}
	d := &daemon{log: quietLog(&syncBuf{}), board: board.Donut, stateDir: dir, out: output.New(quietLog(&syncBuf{}))}
	d.initSavers()
	restarts := make(chan struct{}, 1)
	d.restart = func() { restarts <- struct{}{} }
	if err := (&webBackend{d: d}).ResetSettings(); err != nil {
		t.Fatalf("the Dot 3's page refused its settings reset: %v", err)
	}
	if exists(cfg) {
		t.Error("config.json is still there on the Dot 3")
	}
	select {
	case <-restarts:
	case <-time.After(2 * time.Second):
		t.Error("no restart asked")
	}
}

// The line out's channel test is the Dots' jack: on the Echo Dot 3, as on
// the Dot 2, it needs something plugged in (the playback then opens the
// device in the jack's format), and nothing plays before that; the clock
// keeps its own refusal.
func TestLineOutTestOnDonut(t *testing.T) {
	d := statusDaemon(t, board.Donut)
	d.out = output.New(quietLog(&syncBuf{}))
	for _, err := range []error{d.lineOutTest(), (&webBackend{d: d}).Action("line_out_test", 0)} {
		if err == nil || !strings.Contains(err.Error(), "plugged") {
			t.Errorf("the Dot 3: %v, want the test to wait for something plugged in", err)
		}
	}
	if d.lineTest != nil {
		t.Error("a channel test plays on the Dot 3 with nothing plugged in")
	}
	d.board = board.Luna
	if err := d.lineOutTest(); err == nil || !strings.Contains(err.Error(), "the clock has none") {
		t.Errorf("the clock: %v", err)
	}
}

// A base image is refused on the Echo Dot 3 before anything is read from the
// store: a bundle doesn't say its board, and the Dot 2's would break its boot.
func TestBaseUpdateNotOnDonut(t *testing.T) {
	b, _, _, key := baseRig(t)
	b.d = statusDaemon(t, board.Donut)
	bundle := testBaseBundle(t, "0.1.1", key)
	if _, err := b.UpdateUpload(bytes.NewReader(bundle), int64(len(bundle))); err == nil || !strings.Contains(err.Error(), "Echo Dot 3") {
		t.Errorf("the Dot 3: %v, want the base image refused for it", err)
	}
	if _, ok := b.UpdateStatus()["base"]; ok {
		t.Error("the update view shows a base on the Dot 3")
	}
}

// The Bluetooth proxy brings up the clock's radio (its rfkill switch, its
// UART, its firmware). On the Echo Dot 3 the setting starts nothing: it
// shows as refused while it is on, and as off when it is off.
func TestBluetoothNotOnDonut(t *testing.T) {
	var radios atomic.Int32
	oldBringUp := btBringUp
	btBringUp = func(s *btSession) error { radios.Add(1); return errors.New("stopped") }
	t.Cleanup(func() { btBringUp = oldBringUp })

	var buf syncBuf
	d := &daemon{log: quietLog(&buf), board: board.Donut}
	b := newBluetooth(d)
	b.setConfig(true)
	b.mu.Lock()
	session := b.session
	b.mu.Unlock()
	st := b.status()
	if session != nil || st.State != "failed" || !strings.Contains(st.Err, "not yet on the Echo Dot 3") {
		t.Errorf("the Dot 3: session started %v, state %q %q", session != nil, st.State, st.Err)
	}
	if strings.Contains(buf.String(), "bringing up") {
		t.Errorf("a radio was brought up on the Dot 3:\n%s", buf.String())
	}
	b.setConfig(false)
	if st := b.status(); st.State != "off" || st.Err != "" {
		t.Errorf("off: state %q %q", st.State, st.Err)
	}
	// a board with the radio still brings it up (the seam stands where the
	// hardware is)
	b.d.board = board.Luna
	b.setConfig(true)
	deadline := time.Now().Add(2 * time.Second)
	for radios.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	b.setConfig(false)
	if radios.Load() == 0 {
		t.Error("the clock's proxy no longer brings its radio up")
	}
}
