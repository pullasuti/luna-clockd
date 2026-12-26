package main

import (
	"bytes"
	"context"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/hw"
)

// The Echo Dot 3 reads its buttons with the Dot's reader, as the Dot 2 does.
// These tests stand where the two differ: the file the mute is read from,
// and that nothing is written to it (the hardware file itself is
// internal/hw's, TestDonutPrivacyState). The face loop's log line, which
// names the board's product, is tested here too: this task's new tests of
// cmd/clockd live in this file.

// muteRig stands in for the two Dots' mute files (dotPrivacyState,
// donutPrivacyState) and notes which was read. It answers what the hardware
// is said to do: after press the latch acts only once lag has passed, as
// the Dot 3's may take 500 ms and the Dot 2's driver 300 ms.
type muteRig struct {
	mu        sync.Mutex
	reads     []string // "Dot 2" | "Dot 3", one a read
	lag       time.Duration
	cut       atomic.Bool  // what the latch is set to
	was       atomic.Bool  // what it was before the press
	pressedAt atomic.Int64 // when the button toggled it (0: never)
}

func (m *muteRig) standIn(t *testing.T, lag time.Duration) {
	t.Helper()
	d2, d3 := dotPrivacyState, donutPrivacyState
	m.lag = lag
	read := func(which string) (bool, error) {
		m.mu.Lock()
		m.reads = append(m.reads, which)
		m.mu.Unlock()
		if at := m.pressedAt.Load(); at != 0 && time.Since(time.Unix(0, at)) < m.lag {
			return m.was.Load(), nil // the hardware has not acted on the press yet
		}
		return m.cut.Load(), nil
	}
	dotPrivacyState = func() (bool, error) { return read("Dot 2") }
	donutPrivacyState = func() (bool, error) { return read("Dot 3") }
	t.Cleanup(func() { dotPrivacyState, donutPrivacyState = d2, d3 })
}

// press is the mute button toggling the latch: when the key event arrives.
func (m *muteRig) press() time.Time {
	was := m.cut.Load()
	m.was.Store(was)
	m.cut.Store(!was)
	at := time.Now()
	m.pressedAt.Store(at.UnixNano())
	return at
}

// readsSoFar is which file was read, per read, in order.
func (m *muteRig) readsSoFar() []string {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]string(nil), m.reads...)
}

// Both Echo Dots read the mute where their own driver reports it: the Dot 2
// its amz_privacy, the Dot 3 its gpio-privacy, never the other's. The file
// is read once at start and its cut is clockd's mute from then on. A press
// of the mute button is followed until the hardware has acted, which on the
// Dot 3 may take 500 ms after the key event: muteFollow covers both.
func TestDotButtonsMutePerBoard(t *testing.T) {
	for _, b := range []struct {
		why  string
		kind board.Kind
		file string
		lag  time.Duration
	}{{"the Dot 2", board.Biscuit, "Dot 2", 300 * time.Millisecond}, {"the Dot 3", board.Donut, "Dot 3", 500 * time.Millisecond}} {
		t.Run(b.why, func(t *testing.T) {
			var m muteRig
			m.standIn(t, b.lag)
			if muteFollow <= b.lag {
				t.Fatalf("a press is followed for %v, less than the %v the mute may take", muteFollow, b.lag)
			}
			var buf syncBuf
			d := statusDaemon(t, b.kind)
			d.log = quietLog(&buf)
			d.hw.muteSensor = &esphome.BinarySensor{}
			m.cut.Store(true) // the hardware cut the microphones before clockd started
			ctx, cancel := context.WithCancel(context.Background())
			done := make(chan struct{})
			go func() { d.runDotButtons(ctx); close(done) }()
			stopped := false
			stop := func() { // the reader ends after its look for keys (there are none here)
				if !stopped {
					cancel()
					<-done
					stopped = true
				}
			}
			defer stop()

			// the hardware's cut and clockd's effective mute, as the daemon sees them
			muted := func(want bool) func() bool {
				return func() bool {
					d.mu.Lock()
					defer d.mu.Unlock()
					return d.hwMuted == want && d.muted == want
				}
			}

			waitFor(t, "the microphone cut at start to be read", 2*time.Second, muted(true))
			if got := m.readsSoFar(); len(got) != 1 || got[0] != b.file {
				t.Fatalf("read %q at start, want the %s's file once", got, b.why)
			}
			cancel()

			// the button releases the latch; its key event arrives at once
			at := m.press()
			k := &dotKeys{d: d, onKey: d.onKey, down: map[uint16]bool{}}
			k.event(hw.KeyEvent{Code: hw.KeyDotMute, Value: 1})
			k.event(hw.KeyEvent{Code: hw.KeyDotMute, Value: 0})
			waitFor(t, "the press to be followed", 2*time.Second, muted(false))
			if followed := time.Since(at); followed < b.lag {
				t.Errorf("clockd believed the release %v after the press, before the hardware could have acted (%v)", followed, b.lag)
			}
			stop()

			for _, r := range m.readsSoFar() {
				if r != b.file {
					t.Fatalf("read %q: the %s's mute is not read from its own file", m.readsSoFar(), b.why)
				}
			}
			if l := buf.String(); !strings.Contains(l, `msg="microphone cut at start" muted=true`) || !strings.Contains(l, `msg="mic mute switch" muted=false`) {
				t.Errorf("logged %q, want the cut at start and the button's release", strings.TrimSpace(l))
			}
		})
	}
}

// The Echo Dot 3's gpio-privacy may report the mute button's presses without
// their releases. Every press is followed all the same, on both Dots: the
// mute is read from the hardware, so a press that looks like a key still
// down is not dropped (the reader's de-duplication is for the keys that two
// devices report, which the mute is not).
func TestDotMuteFollowsPressesWithoutRelease(t *testing.T) {
	for _, kind := range []board.Kind{board.Biscuit, board.Donut} {
		t.Run(kind.Product(), func(t *testing.T) {
			var m muteRig
			m.standIn(t, 50*time.Millisecond)
			var buf syncBuf
			d := statusDaemon(t, kind)
			d.log = quietLog(&buf)
			d.hw.muteSensor = &esphome.BinarySensor{}
			muted := func(want bool) func() bool {
				return func() bool {
					d.mu.Lock()
					defer d.mu.Unlock()
					return d.hwMuted == want && d.muted == want
				}
			}
			k := &dotKeys{d: d, onKey: d.onKey, down: map[uint16]bool{}}
			m.press() // live -> cut
			k.event(hw.KeyEvent{Code: hw.KeyDotMute, Value: 1})
			waitFor(t, "the first press to be followed", 2*time.Second, muted(true))
			m.press() // cut -> live, with no release reported in between
			k.event(hw.KeyEvent{Code: hw.KeyDotMute, Value: 1})
			waitFor(t, "the second press to be followed", 2*time.Second, muted(false))
		})
	}
}

// Home Assistant's and the web UI's mute is clockd's software mute on the
// Echo Dot 3, as on the Dot 2: setting it reads or writes no hardware file.
// The hardware's cut wins while it lasts: the mute sensor shows the
// effective mute, the mute switch the software one.
func TestSoftMuteStaysSoftwareOnDonut(t *testing.T) {
	var m muteRig
	m.standIn(t, 500*time.Millisecond)
	d := statusDaemon(t, board.Donut)
	d.log = quietLog(&syncBuf{})
	d.hw.muteSensor = &esphome.BinarySensor{}
	d.hw.muteSwitch = &esphome.Switch{}
	d.sw = newSwitchSavers(d) // the software mute is saved 2 s later: not in this test
	t.Cleanup(d.sw.drop)
	read := func() int { return len(m.readsSoFar()) }

	if n := read(); n != 0 {
		t.Fatalf("the mute's file was read %d time(s) on a daemon that reads no buttons", n)
	}
	d.setMuted(true)
	d.setSoftMuted(true) // the switch in Home Assistant, the page's button
	if n := read(); n != 0 {
		t.Fatalf("the software mute read a mute file (%d read(s))", n)
	}
	if !d.isMuted() || !d.hwMuted || !d.softMuted || !d.hw.muteSensor.Get() || !d.hw.muteSwitch.Get() {
		t.Errorf("muted %v: hardware %v, software %v (sensor %v, switch %v)", d.isMuted(), d.hwMuted, d.softMuted, d.hw.muteSensor.Get(), d.hw.muteSwitch.Get())
	}
	// the button releases the hardware's cut: the software mute keeps the mic muted
	d.setMuted(false)
	if !d.isMuted() || d.hwMuted || !d.softMuted || !d.hw.muteSensor.Get() || !d.hw.muteSwitch.Get() {
		t.Errorf("after the button's release: muted %v, hardware %v, software %v (sensor %v, switch %v)", d.isMuted(), d.hwMuted, d.softMuted, d.hw.muteSensor.Get(), d.hw.muteSwitch.Get())
	}
	// Home Assistant releases its mute: live, and still no hardware file touched
	d.setSoftMuted(false)
	if d.isMuted() || d.softMuted || d.hw.muteSensor.Get() || d.hw.muteSwitch.Get() {
		t.Errorf("after the switch's release: muted %v, software %v (sensor %v, switch %v)", d.isMuted(), d.softMuted, d.hw.muteSensor.Get(), d.hw.muteSwitch.Get())
	}
	if n := read(); n != 0 {
		t.Fatalf("the software mute read or wrote a mute file (%d read(s))", n)
	}
}

// The face loop's one line on a device without a display names that device
// (board.Kind.Product): on the Echo Dot 3 it is the Echo Dot 3 that has no
// display, not the Echo Dot 2.
func TestFaceHeadlessNamesTheProduct(t *testing.T) {
	for _, c := range []struct {
		kind    board.Kind
		product string
	}{{board.Biscuit, "Echo Dot 2"}, {board.Donut, "Echo Dot 3"}} {
		var buf bytes.Buffer
		f := newFace(t, &buf, c.kind)
		if started := runFace(t, f, true); started {
			t.Fatalf("%v: the headless face loop started", c.kind)
		}
		lines := logLines(&buf)
		if len(lines) != 1 || !strings.Contains(lines[0], "clock face: none on this device (the "+c.product+" has no display)") || !strings.Contains(lines[0], "board=halo") {
			t.Errorf("%s: logged %q, want one line naming it as the device without a display", c.product, lines)
		}
	}
}
