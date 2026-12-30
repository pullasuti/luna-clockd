package hw

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// The Smart Clock with Alexa's buttons and mute switch, read from a fake
// /sys/class/gpio. These tests stand where the reader differs from the
// Essential's keypad (TestKeyEventsIn): the poll, the debounce, a button
// held at start, the mute as a level, and the one write clockd makes.

// irisGPIOs: every line the reader opens.
var irisGPIOs = []int{IrisGPIOVolumeDown, IrisGPIOVolumeUp, IrisGPIOAction, IrisGPIOAlarm, IrisGPIOMute}

// irisTree is a fake /sys/class/gpio in a temporary directory: a directory
// per GPIO with its value file (and the mute's direction file), and an
// inotify watch on each (watchDir) that records what is written there. The
// test's own writes are counted, so the reader's show on their own.
type irisTree struct {
	root    string
	watches map[int]*sysfsWatch
	own     map[int]int // the test's writes per GPIO
}

// writeEvents is how many inotify events one write of a file shows as in
// watchDir ("write" is modify and close-write).
const writeEvents = 2

func newIrisTree(t *testing.T) *irisTree {
	t.Helper()
	tr := &irisTree{root: t.TempDir(), watches: map[int]*sysfsWatch{}, own: map[int]int{}}
	for _, g := range irisGPIOs {
		os.MkdirAll(tr.dir(g), 0o755)
		os.WriteFile(filepath.Join(tr.dir(g), "value"), []byte("1\n"), 0o644)
	}
	os.WriteFile(filepath.Join(tr.dir(IrisGPIOMute), "direction"), []byte("in\n"), 0o644)
	for _, g := range irisGPIOs {
		tr.watches[g] = watchDir(t, tr.dir(g))
	}
	return tr
}

func (tr *irisTree) dir(gpio int) string { return filepath.Join(tr.root, "gpio"+strconv.Itoa(gpio)) }

// set moves a line, as a button or the switch would: written in place, as
// sysfs shows a new value (never truncated and refilled, which the reader
// could catch empty).
func (tr *irisTree) set(t *testing.T, gpio int, level string) {
	t.Helper()
	tr.own[gpio] += writeEvents
	f, err := os.OpenFile(filepath.Join(tr.dir(gpio), "value"), os.O_WRONLY, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	if _, err := f.WriteAt([]byte(level+"\n"), 0); err != nil {
		t.Fatal(err)
	}
}

// setDirection writes the mute line's direction file before the reader opens it.
func (tr *irisTree) setDirection(t *testing.T, direction string) {
	t.Helper()
	tr.own[IrisGPIOMute] += writeEvents
	if err := os.WriteFile(filepath.Join(tr.dir(IrisGPIOMute), "direction"), []byte(direction), 0o644); err != nil {
		t.Fatal(err)
	}
}

// readerWrites is what the reader wrote under the GPIOs, in order ("write
// value", "write direction", each with its GPIO): the test's own writes are
// left out. The buttons' directories must never show, and the mute's only
// its direction.
func (tr *irisTree) readerWrites() []string {
	var out []string
	for _, g := range irisGPIOs {
		own := 0
		for _, e := range tr.watches[g].events() {
			if !strings.HasPrefix(e, "write ") {
				continue
			}
			if own < tr.own[g] {
				own++
				continue
			}
			out = append(out, "gpio"+strconv.Itoa(g)+" "+e)
		}
	}
	return out
}

// muteLevel is one report of the mute switch.
type muteLevel struct {
	level string
	muted bool
}

// follower collects what the reader reports.
type follower struct {
	mu    sync.Mutex
	keys  []KeyEvent
	mutes []muteLevel
}

func (f *follower) key(e KeyEvent) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.keys = append(f.keys, e)
}

func (f *follower) mute(level string, muted bool) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.mutes = append(f.mutes, muteLevel{level, muted})
}

func (f *follower) seen() ([]KeyEvent, []muteLevel) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return slices.Clone(f.keys), slices.Clone(f.mutes)
}

// startFollower opens the lines under the tree and runs the reader at every
// until stop; what it reported is in the follower.
func startFollower(t *testing.T, tr *irisTree, every time.Duration) (f *follower, stop func()) {
	t.Helper()
	k, err := OpenIrisKeys(tr.root)
	if err != nil {
		t.Fatal(err)
	}
	f = &follower{}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); k.Run(ctx, every, f.key, f.mute) }()
	var once sync.Once
	stop = func() {
		once.Do(func() {
			cancel()
			<-done
		})
	}
	t.Cleanup(stop)
	return f, stop
}

// untilKeys waits for n key events and returns them (all failure after a
// while says what came).
func (f *follower) untilKeys(t *testing.T, n int) []KeyEvent {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(time.Millisecond) {
		keys, _ := f.seen()
		if len(keys) >= n || time.Now().After(deadline) {
			return keys
		}
	}
}

const testPoll = 20 * time.Millisecond

// A press is one event once two reads agree, a release one more, with the
// clock's codes and Value 1 and 0: onKey needs no translation and gets no
// repeat from here. Two buttons that move together are reported in the
// order they are read. The reader writes nothing.
func TestIrisKeysPressRelease(t *testing.T) {
	tr := newIrisTree(t)
	f, stop := startFollower(t, tr, testPoll)
	defer stop()
	ke := func(code uint16, value int32) KeyEvent { return KeyEvent{Code: code, Value: value} }

	tr.set(t, IrisGPIOVolumeUp, "0")
	if got := f.untilKeys(t, 1); !slices.Equal(got, []KeyEvent{ke(KeyVolumeUp, 1)}) {
		t.Fatalf("volume up pressed: %v", got)
	}
	tr.set(t, IrisGPIOVolumeUp, "1")
	if got := f.untilKeys(t, 2); !slices.Equal(got, []KeyEvent{ke(KeyVolumeUp, 1), ke(KeyVolumeUp, 0)}) {
		t.Fatalf("volume up released: %v", got)
	}
	// action and alarm in one poll: the read order, not the order they moved
	tr.set(t, IrisGPIOAlarm, "0")
	tr.set(t, IrisGPIOAction, "0")
	if got := f.untilKeys(t, 4); !slices.Equal(got[2:], []KeyEvent{ke(KeyPlay, 1), ke(KeyAlarm, 1)}) {
		t.Fatalf("action and alarm pressed: %v", got)
	}
	tr.set(t, IrisGPIOAlarm, "1")
	tr.set(t, IrisGPIOAction, "1")
	if got := f.untilKeys(t, 6); !slices.Equal(got[4:], []KeyEvent{ke(KeyPlay, 0), ke(KeyAlarm, 0)}) {
		t.Fatalf("action and alarm released: %v", got)
	}
	// both volume buttons at once (the Essential's setup hotspot pair)
	tr.set(t, IrisGPIOVolumeDown, "0")
	tr.set(t, IrisGPIOVolumeUp, "0")
	if got := f.untilKeys(t, 8); !slices.Equal(got[6:], []KeyEvent{ke(KeyVolumeDown, 1), ke(KeyVolumeUp, 1)}) {
		t.Fatalf("both volume buttons pressed: %v", got)
	}
	tr.set(t, IrisGPIOVolumeUp, "1")
	tr.set(t, IrisGPIOVolumeDown, "1")
	if got := f.untilKeys(t, 10); !slices.Equal(got[8:], []KeyEvent{ke(KeyVolumeDown, 0), ke(KeyVolumeUp, 0)}) {
		t.Fatalf("both volume buttons released: %v", got)
	}
	// held: no repeat, no second event
	time.Sleep(10 * testPoll)
	if got, mutes := f.seen(); len(got) != 10 || len(mutes) != 0 {
		t.Errorf("held buttons reported more (%d events, %d mute changes)", len(got), len(mutes))
	}
	if w := tr.readerWrites(); len(w) != 0 {
		t.Errorf("the reader wrote %q", w)
	}
	stop()
	if w := tr.readerWrites(); len(w) != 0 {
		t.Errorf("the reader wrote %q", w)
	}
}

// A level that does not hold for two reads is noise (a bounce, a press
// shorter than the poll): nothing is reported, and the button is where it
// was. A real press counts, but not before the second read.
func TestIrisKeysDebounce(t *testing.T) {
	tr := newIrisTree(t)
	f, stop := startFollower(t, tr, testPoll)
	defer stop()
	for i := 0; i < 3; i++ { // glitches inside one poll interval
		tr.set(t, IrisGPIOVolumeDown, "0")
		time.Sleep(2 * time.Millisecond)
		tr.set(t, IrisGPIOVolumeDown, "1")
		time.Sleep(testPoll)
	}
	time.Sleep(5 * testPoll)
	if got, _ := f.seen(); len(got) != 0 {
		t.Fatalf("a glitch between two reads was reported: %v", got)
	}
	at := time.Now()
	tr.set(t, IrisGPIOVolumeDown, "0")
	got := f.untilKeys(t, 1)
	if len(got) != 1 || got[0] != (KeyEvent{Code: KeyVolumeDown, Value: 1}) {
		t.Fatalf("volume down pressed: %v", got)
	}
	if took := time.Since(at); took < testPoll {
		t.Errorf("the press was reported %v after the level moved, before two reads could agree (poll %v)", took, testPoll)
	}
}

// A button that is down when the files are opened is left alone until it is
// released: that release is no event either (the press was never clockd's),
// and the next press counts.
func TestIrisKeysHeldAtStart(t *testing.T) {
	tr := newIrisTree(t)
	tr.set(t, IrisGPIOAction, "0")
	tr.set(t, IrisGPIOVolumeDown, "0")
	f, stop := startFollower(t, tr, testPoll)
	defer stop()
	time.Sleep(10 * testPoll)
	if got, _ := f.seen(); len(got) != 0 {
		t.Fatalf("buttons held at start were reported: %v", got)
	}
	tr.set(t, IrisGPIOAction, "1")
	tr.set(t, IrisGPIOVolumeDown, "1")
	time.Sleep(10 * testPoll)
	if got, _ := f.seen(); len(got) != 0 {
		t.Fatalf("the release of a button held at start was reported: %v", got)
	}
	tr.set(t, IrisGPIOAction, "0")
	if got := f.untilKeys(t, 1); !slices.Equal(got, []KeyEvent{{Code: KeyPlay, Value: 1}}) {
		t.Fatalf("the next press: %v", got)
	}
	tr.set(t, IrisGPIOAction, "1")
	if got := f.untilKeys(t, 2); !slices.Equal(got, []KeyEvent{{Code: KeyPlay, Value: 1}, {Code: KeyPlay, Value: 0}}) {
		t.Fatalf("its release: %v", got)
	}
}

// The mute is a level, not a key: its position at open is the mute at start
// (a switch held at open counts, unlike a button), and each change after
// two reads is reported with the raw level. "0" counts as muted
// (IrisMutedLevel, not verified on a device); a level that does not hold is
// noise, as for the buttons.
func TestIrisKeysMuteLevel(t *testing.T) {
	for _, c := range []struct {
		atStart string
		muted   bool
	}{{"1", false}, {"0", true}} {
		t.Run("level "+c.atStart+" at start", func(t *testing.T) {
			tr := newIrisTree(t)
			tr.set(t, IrisGPIOMute, c.atStart)
			f, stop := startFollower(t, tr, testPoll)
			defer stop()
			time.Sleep(5 * testPoll)
			if _, mutes := f.seen(); len(mutes) != 0 {
				t.Fatalf("Run reported the level at start (%v): Mute has it", mutes)
			}
			// the other position counts, with its raw level
			other := "0"
			if c.atStart == "0" {
				other = "1"
			}
			tr.set(t, IrisGPIOMute, other)
			mutes := f.untilMutes(t, 1)
			want := muteLevel{other, other == IrisMutedLevel}
			if len(mutes) != 1 || mutes[0] != want {
				t.Fatalf("the change was reported as %v, want %v", mutes, want)
			}
			// a glitch is noise
			tr.set(t, IrisGPIOMute, c.atStart)
			time.Sleep(2 * time.Millisecond)
			tr.set(t, IrisGPIOMute, other)
			time.Sleep(5 * testPoll)
			if _, mutes := f.seen(); len(mutes) != 1 {
				t.Fatalf("a glitch of the switch was reported: %v", mutes)
			}
			if w := tr.readerWrites(); len(w) != 0 {
				t.Errorf("the reader wrote %q", w)
			}
		})
	}
	// Mute at open says the same as the reader's reports
	tr := newIrisTree(t)
	k, err := OpenIrisKeys(tr.root)
	if err != nil {
		t.Fatal(err)
	}
	defer k.Close()
	if level, muted := k.Mute(); level != "1" || muted {
		t.Errorf("at start: level %q muted %v, want 1 and live", level, muted)
	}
}

// untilMutes waits for n reports of the mute and returns them.
func (f *follower) untilMutes(t *testing.T, n int) []muteLevel {
	t.Helper()
	for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(time.Millisecond) {
		_, mutes := f.seen()
		if len(mutes) >= n || time.Now().After(deadline) {
			return mutes
		}
	}
}

// The mute line's direction: "in" is left alone; anything else is set to
// "in" (the stock's g-sensor driver leaves it as an output), read back, and
// remembered as what it was. That is the only write the reader ever makes:
// no value file is written, in any case. A line that will not become an
// input is an error, so the value is never taken for the switch's position.
func TestIrisMuteDirection(t *testing.T) {
	for _, c := range []struct{ before, was string }{
		{"in\n", "in"}, {"in", "in"}, {"out\n", "out"}, {"high\n", "high"}, {" low\n", "low"},
	} {
		t.Run("direction "+strings.TrimSpace(c.before), func(t *testing.T) {
			tr := newIrisTree(t)
			tr.setDirection(t, c.before)
			k, err := OpenIrisKeys(tr.root)
			if err != nil {
				t.Fatal(err)
			}
			defer k.Close()
			if was := k.MuteDirection(); was != c.was {
				t.Errorf("direction before: %q, want %q", was, c.was)
			}
			b, err := os.ReadFile(filepath.Join(tr.dir(IrisGPIOMute), "direction"))
			if err != nil {
				t.Fatal(err)
			}
			want := c.before
			var writes []string
			if c.was != "in" {
				want, writes = "in\n", slices.Repeat([]string{"gpio500 write direction"}, writeEvents)
			}
			if string(b) != want {
				t.Errorf("direction file %q, want %q", b, want)
			}
			if got := tr.readerWrites(); !slices.Equal(got, writes) {
				t.Errorf("the reader wrote %q, want %v", got, writes)
			}
		})
	}
	// without a direction file: an error naming the line
	tr := newIrisTree(t)
	os.Remove(filepath.Join(tr.dir(IrisGPIOMute), "direction"))
	if _, err := OpenIrisKeys(tr.root); err == nil || !strings.Contains(err.Error(), "gpio 500") || !strings.Contains(err.Error(), "direction") {
		t.Errorf("without the direction file: %v, want an error naming gpio 500", err)
	}
	// a direction file that will not change (read-only to us): an error, and
	// the value is not read as the switch's
	if os.Geteuid() == 0 {
		t.Log("root writes through the mode: the read-only case is not run")
		return
	}
	tr = newIrisTree(t)
	tr.setDirection(t, "out\n")
	os.Chmod(filepath.Join(tr.dir(IrisGPIOMute), "direction"), 0o444)
	t.Cleanup(func() { os.Chmod(filepath.Join(tr.dir(IrisGPIOMute), "direction"), 0o644) })
	if _, err := OpenIrisKeys(tr.root); err == nil || !strings.Contains(err.Error(), "gpio 500") {
		t.Errorf("a direction that stays an output: %v, want an error naming gpio 500", err)
	}
}

// Lines the kernel has not exported yet: an error naming the first one that
// is missing (so the log says which), nothing left open, and once they are
// there the reader opens them. A value that is not 0 or 1 is an error too.
func TestIrisKeysMissing(t *testing.T) {
	root := t.TempDir()
	if _, err := OpenIrisKeys(root); err == nil || !strings.Contains(err.Error(), "gpio 417") {
		t.Errorf("nothing exported: %v, want an error naming gpio 417", err)
	}
	// the buttons, not the mute: named, and the buttons' files are closed again
	for _, g := range irisGPIOs[:4] {
		os.MkdirAll(filepath.Join(root, "gpio"+strconv.Itoa(g)), 0o755)
		os.WriteFile(filepath.Join(root, "gpio"+strconv.Itoa(g), "value"), []byte("1\n"), 0o644)
	}
	if _, err := OpenIrisKeys(root); err == nil || !strings.Contains(err.Error(), "gpio 500") {
		t.Errorf("the mute missing: %v, want an error naming gpio 500", err)
	}
	if n := openIn(t, root); n != 0 {
		t.Errorf("%d file descriptors into the tree left open by a failed open", n)
	}
	// a line whose value is not a level
	os.MkdirAll(filepath.Join(root, "gpio500"), 0o755)
	os.WriteFile(filepath.Join(root, "gpio500", "direction"), []byte("in\n"), 0o644)
	os.WriteFile(filepath.Join(root, "gpio500", "value"), []byte("x\n"), 0o644)
	if _, err := OpenIrisKeys(root); err == nil || !strings.Contains(err.Error(), `gpio 500: value "x"`) {
		t.Errorf("a value that is not a level: %v, want an error naming gpio 500 and the value", err)
	}
	// appearing: opened, and closed again by Close
	os.WriteFile(filepath.Join(root, "gpio500", "value"), []byte("1\n"), 0o644)
	k, err := OpenIrisKeys(root)
	if err != nil {
		t.Fatal(err)
	}
	if n := openIn(t, root); n != len(irisGPIOs) {
		t.Errorf("%d file descriptors into the tree while open, want %d", n, len(irisGPIOs))
	}
	k.Close()
	if n := openIn(t, root); n != 0 {
		t.Errorf("%d file descriptors into the tree after Close", n)
	}
	// the log's description names every line
	if d := k.Describe(); !strings.Contains(d, "gpio417 volume down") || !strings.Contains(d, "gpio504 action") || !strings.Contains(d, "mute switch gpio500") {
		t.Errorf("described as %q", d)
	}
}

// openIn is how many file descriptors this process has open on files under
// dir (by the symlinks in /proc/self/fd; skipped without it).
func openIn(t *testing.T, dir string) int {
	t.Helper()
	ents, err := os.ReadDir("/proc/self/fd")
	if err != nil {
		t.Skipf("no /proc/self/fd: %v", err)
	}
	n := 0
	for _, e := range ents {
		if target, err := os.Readlink(filepath.Join("/proc/self/fd", e.Name())); err == nil && strings.HasPrefix(target, dir) {
			n++
		}
	}
	return n
}

// The night light's file is the Smart Clock with Alexa's own, written as the
// Essential's is (a level and a newline, clamped to 0-255).
func TestSetIrisNightLight(t *testing.T) {
	old := irisNightLight
	irisNightLight = filepath.Join(t.TempDir(), "brightness")
	os.WriteFile(irisNightLight, []byte("212\n"), 0o644) // the file exists on the device; the write never creates it
	t.Cleanup(func() { irisNightLight = old })
	if irisNightLight == nightLight {
		t.Fatal("the same file as the Essential's night light")
	}
	for level, want := range map[int]string{0: "0\n", 64: "64\n", 255: "255\n", 300: "255\n", -1: "0\n"} {
		if err := SetIrisNightLight(level); err != nil {
			t.Fatal(err)
		}
		if b, err := os.ReadFile(irisNightLight); err != nil || string(b) != want {
			t.Errorf("level %d: file %q, %v; want %q", level, b, err, want)
		}
	}
}

// BenchmarkIrisPoll is one poll of the five lines (what the reader does every
// 20 ms): the read cost of the loop is this times 50 a second.
func BenchmarkIrisPoll(b *testing.B) {
	tr := &irisTree{root: b.TempDir(), watches: map[int]*sysfsWatch{}, own: map[int]int{}}
	for _, g := range irisGPIOs {
		os.MkdirAll(tr.dir(g), 0o755)
		os.WriteFile(filepath.Join(tr.dir(g), "value"), []byte("1\n"), 0o644)
	}
	os.WriteFile(filepath.Join(tr.dir(IrisGPIOMute), "direction"), []byte("in\n"), 0o644)
	k, err := OpenIrisKeys(tr.root)
	if err != nil {
		b.Fatal(err)
	}
	defer k.Close()
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, _, err := k.Poll(); err != nil {
			b.Fatal(err)
		}
	}
}
