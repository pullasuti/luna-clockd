package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/hw"
)

// The Smart Clock with Alexa's buttons, mute switch and night light, on
// files of its own (irisbuttons.go, hw.IrisKeys, hw.SetIrisNightLight), with
// onKey and the night light's code as on the Essential. The GPIOs are a fake
// /sys/class/gpio in a temporary directory and the night light's write a
// stand-in: nothing under this machine's /sys is read or written.

// irisLightRig stands in for the Smart Clock with Alexa's night light write
// (irisNightLightHW) and keeps the levels it was asked for; fail makes the
// next write answer that error.
type irisLightRig struct {
	mu     sync.Mutex
	levels []int
	fail   error
}

func irisNightLightRig(t *testing.T) *irisLightRig {
	t.Helper()
	r := &irisLightRig{}
	old := irisNightLightHW
	irisNightLightHW = func(level int) error {
		r.mu.Lock()
		defer r.mu.Unlock()
		r.levels = append(r.levels, level)
		err := r.fail
		r.fail = nil
		return err
	}
	t.Cleanup(func() { irisNightLightHW = old })
	return r
}

func (r *irisLightRig) written() []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.levels)
}

// irisGPIORig points the reader at a fake /sys/class/gpio (nothing exported
// until export) and makes it fast: the poll and the retry in milliseconds.
type irisGPIORig struct {
	root string
}

func (r *irisGPIORig) standIn(t *testing.T) {
	t.Helper()
	r.root = t.TempDir()
	oldRoot, oldPoll, oldRetry := irisGPIORoot, irisPollEvery, irisRetryEvery
	irisGPIORoot, irisPollEvery, irisRetryEvery = r.root, 5*time.Millisecond, 20*time.Millisecond
	t.Cleanup(func() { irisGPIORoot, irisPollEvery, irisRetryEvery = oldRoot, oldPoll, oldRetry })
}

// export makes the kernel's lines appear: every button up ("1"), the mute
// switch at level with its direction file as given.
func (r *irisGPIORig) export(t *testing.T, level, direction string) {
	t.Helper()
	for _, g := range []int{hw.IrisGPIOVolumeDown, hw.IrisGPIOVolumeUp, hw.IrisGPIOAction, hw.IrisGPIOAlarm} {
		r.write(t, g, "value", "1\n")
	}
	r.write(t, hw.IrisGPIOMute, "direction", direction+"\n")
	r.write(t, hw.IrisGPIOMute, "value", level+"\n")
}

// set moves a line, in place: a reader must never catch the file empty.
func (r *irisGPIORig) set(t *testing.T, gpio int, level string) {
	t.Helper()
	f, err := os.OpenFile(filepath.Join(r.root, "gpio"+strconv.Itoa(gpio), "value"), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteAt([]byte(level+"\n"), 0); err != nil {
		t.Fatal(err)
	}
}

func (r *irisGPIORig) write(t *testing.T, gpio int, name, content string) {
	t.Helper()
	dir := filepath.Join(r.root, "gpio"+strconv.Itoa(gpio))
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, name), []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}

// linesWith is what a log said that contains text, one entry per line.
func linesWith(s, text string) []string {
	var out []string
	for _, l := range splitLines(s) {
		if strings.Contains(l, text) {
			out = append(out, l)
		}
	}
	return out
}

// noProblems fails on every warning, error or "not supported" line in the log.
func noProblems(t *testing.T, log string) {
	t.Helper()
	for _, l := range splitLines(log) {
		if strings.Contains(l, "level=WARN") || strings.Contains(l, "level=ERROR") || strings.Contains(l, notYet) {
			t.Errorf("logged a problem where none was expected: %s", l)
		}
	}
}

func ke(code uint16, value int32) hw.KeyEvent { return hw.KeyEvent{Code: code, Value: value} }

// The reader: with no GPIOs exported it says so once and tries again; once
// they appear, the buttons act through onKey as the Essential's do (a volume
// step, its repeat until the release), the mute's level at start is the
// hardware mute, and every change of it follows, each logged with the raw
// level and the direction the mute's line was found in.
func TestIrisButtonsReader(t *testing.T) {
	irisNightLightRig(t) // heroDaemon builds the entities, which restore the light
	var r irisGPIORig
	r.standIn(t)
	d, _, buf, _ := heroDaemon(t, board.Iris)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	done := make(chan struct{})
	go func() { d.runButtons(ctx); close(done) }()

	// nothing exported: one line naming the first line missing, no more per try
	time.Sleep(6 * irisRetryEvery)
	if lines := linesWith(buf.String(), "cannot be read"); len(lines) != 1 || !strings.Contains(lines[0], "gpio 417") {
		t.Errorf("nothing exported: logged %q, want one line naming gpio 417", lines)
	}
	if linesWith(buf.String(), "mute switch") != nil {
		t.Error("a mute was read from nothing")
	}

	// the lines appear (the kernel exports them late): picked up at the next try
	r.export(t, "1", "out")
	waitFor(t, "the reader to pick the lines up", 2*time.Second, func() bool { return len(linesWith(buf.String(), "mute switch at start")) == 1 })
	d.mu.Lock()
	hwMuted := d.hwMuted
	d.mu.Unlock()
	if hwMuted {
		t.Error("muted at start with the switch at \"1\" (live)")
	}
	log := buf.String()
	if l := linesWith(log, "msg=buttons"); len(l) != 1 || !strings.Contains(l[0], "gpios=\"gpio417 volume down, gpio418 volume up, gpio504 action, gpio411 alarm; mute switch gpio500\"") {
		t.Errorf("the lines are not named: %q", l)
	}
	if l := linesWith(log, `msg="mute switch at start"`); len(l) != 1 || !strings.Contains(l[0], "level=1") || !strings.Contains(l[0], "muted=false") || !strings.Contains(l[0], "direction_before=out") {
		t.Errorf("the mute at start: %q, want the raw level, live, and the direction it was set from", l)
	}
	if n := len(linesWith(log, "cannot be read")); n != 1 {
		t.Errorf("%d lines about the failure, want the one from before the lines appeared", n)
	}

	// volume up: one step when pressed, the repeat until the release
	d.setVolume(0.5)
	r.set(t, hw.IrisGPIOVolumeUp, "0")
	waitFor(t, "the volume step", 2*time.Second, func() bool { return d.player.Volume() > 0.5 })
	if v := d.player.Volume(); v != 0.55 {
		t.Errorf("volume %v after the press, want one step to 0.55", v)
	}
	r.set(t, hw.IrisGPIOVolumeUp, "1")
	waitFor(t, "the release to stop the repeat", 2*time.Second, func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.volStop == nil
	})
	d.mu.Lock()
	down := d.volUpDown || d.volDnDown
	d.mu.Unlock()
	if down {
		t.Error("the release left volume up down")
	}

	// the mute switch moves: "0" counts as muted (hw.IrisMutedLevel, not
	// verified on a device), "1" as live, each change logged with its level
	muted := func(want bool) func() bool {
		return func() bool {
			d.mu.Lock()
			defer d.mu.Unlock()
			return d.hwMuted == want && d.muted == want
		}
	}
	r.set(t, hw.IrisGPIOMute, "0")
	waitFor(t, "the switch to mute", 2*time.Second, muted(true))
	r.set(t, hw.IrisGPIOMute, "1")
	waitFor(t, "the switch to release", 2*time.Second, muted(false))
	log = buf.String()
	if l := linesWith(log, `msg="mute switch"`); len(l) != 2 || !strings.Contains(l[0], "level=0") || !strings.Contains(l[0], "muted=true") || !strings.Contains(l[1], "level=1") || !strings.Contains(l[1], "muted=false") {
		t.Errorf("the switch's changes: %q, want 0 as muted and 1 as live, with the levels", l)
	}

	cancel()
	<-done
	// the one warning is the line from before the GPIOs appeared
	for _, l := range splitLines(buf.String()) {
		if (strings.Contains(l, "level=WARN") || strings.Contains(l, "level=ERROR") || strings.Contains(l, notYet)) && !strings.Contains(l, "cannot be read") {
			t.Errorf("logged a problem where none was expected: %s", l)
		}
	}
}

// The back-to-stock hold (alarm and volume down held for 12 s: the Essential's
// Cast wrapper, a restart into its stock software) never starts on the Smart
// Clock with Alexa, from the buttons or from any other route to the key
// handler (the page's remote goes through the same onKey): stockCombo refuses
// every event of the pair, and the two buttons act on their own. On the
// Essential the same presses start the hold as before.
func TestIrisNoBackToStock(t *testing.T) {
	irisNightLightRig(t)
	d, b, buf, _ := heroDaemon(t, board.Iris)
	d.setVolume(0.5)

	// volume down, then alarm: the Essential's order starts its hold
	d.onKey(ke(hw.KeyVolumeDown, 1))
	if v := d.player.Volume(); v != 0.45 {
		t.Errorf("volume %v after volume down, want its own step to 0.45", v)
	}
	d.onKey(ke(hw.KeyAlarm, 1))
	if held := d.stockHeld(); held != 0 {
		t.Fatalf("a back-to-stock hold runs on the Smart Clock with Alexa (%v)", held)
	}
	d.mu.Lock()
	on, alarm, volDn := d.comboOn, d.stockAlarm, d.stockVolDn
	d.mu.Unlock()
	if on || alarm || volDn {
		t.Errorf("a hold or a combo is on: hotspot %v, stock alarm %v, stock volume down %v", on, alarm, volDn)
	}
	// the page's remote presses volume down: the same handler, still no hold
	if err := b.Action("volume_down", 0); err != nil {
		t.Fatal(err)
	}
	if held := d.stockHeld(); held != 0 {
		t.Fatalf("the page's remote started the hold (%v)", held)
	}
	// and stockCombo itself refuses each of the pair's events
	for _, e := range []hw.KeyEvent{ke(hw.KeyAlarm, 1), ke(hw.KeyAlarm, 2), ke(hw.KeyAlarm, 0), ke(hw.KeyVolumeDown, 1), ke(hw.KeyVolumeDown, 2), ke(hw.KeyVolumeDown, 0)} {
		if d.stockCombo(e) {
			t.Errorf("stockCombo used %v", e)
		}
	}
	d.onKey(ke(hw.KeyAlarm, 0))
	d.onKey(ke(hw.KeyVolumeDown, 0))
	held := d.stockHeld()
	d.mu.Lock()
	down := d.volUpDown || d.volDnDown || d.stockAlarm || d.stockVolDn || held != 0
	d.mu.Unlock()
	if down {
		t.Error("a button is left down after the releases")
	}
	if linesWith(buf.String(), "back-to-stock") != nil {
		t.Errorf("the hold was logged: %q", linesWith(buf.String(), "back-to-stock"))
	}

	// the Essential: the pair is the hold, and letting go ends it
	d.board = board.Luna
	d.onKey(ke(hw.KeyVolumeDown, 1))
	d.onKey(ke(hw.KeyAlarm, 1))
	if d.stockHeld() == 0 {
		t.Fatal("the Essential no longer starts its back-to-stock hold")
	}
	d.onKey(ke(hw.KeyAlarm, 0))
	if d.stockHeld() != 0 {
		t.Error("the Essential's hold goes on after the release")
	}
}

// Both volume buttons held for 5 s ask for the setup hotspot (volCombo) on
// every clock: the pair is recognised here as on the Essential, the first
// button's step undone. The hotspot's script is not installed on the Smart
// Clock with Alexa, so what the timer asks for (Toggle) fails cleanly: no
// hotspot, "err" on the face, nothing run. Released, the pair is nothing
// to the timer.
func TestIrisHotspotPairFailsCleanly(t *testing.T) {
	irisNightLightRig(t)
	d, _, buf, _ := heroDaemon(t, board.Iris)
	d.setup = newSetupMode(d, nil, filepath.Join(t.TempDir(), "setup-ap.sh"), "LenovoClock-0000")
	if d.setup.available() {
		t.Fatal("the hotspot's script is installed in this test")
	}
	d.setVolume(0.5)
	d.onKey(ke(hw.KeyVolumeUp, 1))
	if v := d.player.Volume(); v != 0.55 {
		t.Errorf("volume %v after volume up, want 0.55", v)
	}
	d.onKey(ke(hw.KeyVolumeDown, 1))
	d.mu.Lock()
	on, both := d.comboOn, d.volUpDown && d.volDnDown
	d.mu.Unlock()
	if !on || !both {
		t.Fatalf("the pair is not the hotspot combo: on %v, both %v", on, both)
	}
	if v := d.player.Volume(); v != 0.5 {
		t.Errorf("volume %v with both buttons down, want the first step undone (0.5)", v)
	}
	// what the 5 s timer asks for: the hotspot, which is not installed here
	d.setup.Toggle()
	if d.setup.Active() {
		t.Fatal("a hotspot is on without its script")
	}
	d.face.mu.Lock()
	shown := d.face.overlay
	d.face.mu.Unlock()
	if shown != "err" {
		t.Errorf("the face shows %q, want err", shown)
	}
	// let go: the combo ends, so the timer finds nothing to do
	d.onKey(ke(hw.KeyVolumeUp, 0))
	d.onKey(ke(hw.KeyVolumeDown, 0))
	d.mu.Lock()
	on = d.comboOn
	d.mu.Unlock()
	if on {
		t.Error("the combo goes on after both releases")
	}
	noProblems(t, buf.String())
	if linesWith(buf.String(), "setup hotspot") != nil {
		t.Errorf("the hotspot was logged as started: %q", linesWith(buf.String(), "setup hotspot"))
	}
}

// The night light's write is the board's own: on the Smart Clock with Alexa
// every write (the restored level, a change by hand, the speaking pulse,
// identify, the write itself) goes to its file through
// hw.SetIrisNightLight and never to the Essential's, which the Essential's
// writes reach as before. A write that fails is logged and the light keeps
// its state. Nothing says "not supported" any more.
func TestIrisNightLightPath(t *testing.T) {
	light := irisNightLightRig(t)
	var luna []int
	oldLuna := nightLightHW
	nightLightHW = func(l int) error { luna = append(luna, l); return nil }
	t.Cleanup(func() { nightLightHW = oldLuna })

	d, _, buf, _ := heroDaemon(t, board.Iris)
	// buildPeripherals restored the saved level (0): the first write was this board's
	if got := light.written(); !slices.Equal(got, []int{0}) {
		t.Fatalf("the restored level went to %v, want one write of 0 to this board", got)
	}
	d.setNightLightByHand(100)
	d.pulseNightLight(0.5)
	d.endNightLightPulse()
	if err := d.identifyLight(64); err != nil {
		t.Error(err)
	}
	if err := d.writeNightLight(255); err != nil {
		t.Error(err)
	}
	// the pulse: the level plus half its depth (110), back to the level after
	want := []int{0, 100, 155, 100, 64, 255}
	if got := light.written(); !slices.Equal(got, want) {
		t.Errorf("this board's light got %v, want %v", got, want)
	}
	if len(luna) != 0 {
		t.Errorf("the Essential's light was written %v from the Smart Clock with Alexa", luna)
	}

	// a write that fails: logged once per write, the state kept
	light.mu.Lock()
	light.fail = errors.New("no such LED")
	light.mu.Unlock()
	d.setNightLight(40)
	if l := linesWith(buf.String(), `msg="night light"`); len(l) != 1 || !strings.Contains(l[0], "no such LED") {
		t.Errorf("a failed write logged %q, want one line with the error", l)
	}
	if s := d.hw.nightLight.Get(); !s.On || int(s.Brightness*255+0.5) != 40 {
		t.Errorf("the entity shows %+v after a failed write, want the level kept", s)
	}

	// the Essential's write is its own, and nothing is "not supported"
	d.board = board.Luna
	d.setNightLight(40)
	if !slices.Equal(luna, []int{40}) {
		t.Errorf("the Essential's light got %v, want 40", luna)
	}
	if got := light.written(); len(got) != len(want)+1 {
		t.Errorf("this board's light got %v after the Essential's write", got)
	}
	if linesWith(buf.String(), notYet) != nil {
		t.Errorf("a part of this board says it is not driven: %q", linesWith(buf.String(), notYet))
	}
}
