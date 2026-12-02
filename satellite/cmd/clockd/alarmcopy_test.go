package main

import (
	"bytes"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/mewkiz/flac"

	"lenovo-satellite/internal/alarms"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/output"
)

// fakeDrive is a directory standing in for the mounted USB drive: its root
// holds the tracks at their alarm paths. fail refuses every open (the drive
// is gone); failAfter opens succeeds that many times first.
type fakeDrive struct {
	dir       string
	mu        sync.Mutex
	opens     map[string]int
	fail      bool
	failAfter int
}

func newFakeDrive(t *testing.T) *fakeDrive {
	d := &fakeDrive{dir: t.TempDir(), opens: map[string]int{}}
	for name, data := range map[string][]byte{
		"a.mp3":   mustRead(filepath.Join("..", "..", "internal", "output", "testdata", "tone44s2.mp3")),
		"b.flac":  mustRead(filepath.Join("..", "..", "internal", "output", "testdata", "tone44s2.flac")),
		"c.wav":   testWAV(0.5),
		"bad.mp3": []byte("this is not music, not at all"),
	} {
		if err := os.WriteFile(filepath.Join(d.dir, name), data, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func (d *fakeDrive) open(p string) (*os.File, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.opens[p]++
	if d.fail || (d.failAfter > 0 && d.opens[p] > d.failAfter) {
		return nil, errors.New("no drive mounted")
	}
	return os.Open(filepath.Join(d.dir, p))
}

// setFail: the drive is gone (every open fails) or back.
func (d *fakeDrive) setFail(gone bool) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.fail = gone
}

// setFailAfter: the first n opens of each path work, then the drive is gone;
// the open counters start over.
func (d *fakeDrive) setFailAfter(n int) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.opens, d.failAfter = map[string]int{}, n
}

func (d *fakeDrive) count(p string) int {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.opens[p]
}

// set replaces a track on the drive in one step (written beside it, then
// renamed over it with its new mtime), so a plan still running from an
// earlier sync (start runs in the background; nothing waits for it) sees
// the old file or the new one. Written in place it saw the file truncated
// (size 0, the old mtime), planned a copy from that, and make dropped the
// copy as changed (errChanged, no re-plan): the new file's "failed" never
// came. The real drive never changes under clockd: this is a track
// replaced on another computer.
func (d *fakeDrive) set(p string, data []byte, mtime time.Time) {
	tmp := filepath.Join(d.dir, filepath.Dir(p), "."+filepath.Base(p)+".new")
	if err := os.WriteFile(tmp, data, 0o644); err != nil {
		panic(err)
	}
	os.Chtimes(tmp, mtime, mtime)
	if err := os.Rename(tmp, filepath.Join(d.dir, p)); err != nil {
		panic(err)
	}
}

// newTestCopies: the engine on a temp state dir with the fake drive mounted.
func newTestCopies(t *testing.T, drive *fakeDrive) *alarmCopies {
	t.Helper()
	c := newAlarmCopies(filepath.Join(t.TempDir(), alarmCopyDir), slog.New(slog.NewTextHandler(io.Discard, nil)), drive.open)
	c.ensure("sda1#1") // the drive is mounted
	return c
}

func copyState(c *alarmCopies, sound string) map[string]any {
	m, _ := c.status()["states"].(map[string]any)[sound].(map[string]any)
	return m
}

func waitState(t *testing.T, c *alarmCopies, sound, want string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		if s := copyState(c, sound); s != nil && s["state"] == want {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s is %v, wanted %q", sound, copyState(c, sound), want)
}

func dirFiles(t *testing.T, dir string) []string {
	t.Helper()
	des, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var names []string
	for _, de := range des {
		names = append(names, de.Name())
	}
	sort.Strings(names)
	return names
}

func usbList(sounds ...string) alarms.List {
	var l alarms.List
	for i, s := range sounds {
		l = append(l, alarms.Alarm{ID: string(rune('a' + i)), Time: "07:00", On: true, Sound: s})
	}
	return l
}

// An MP3 is copied as it is, a FLAC or WAV becomes a mono 24 kHz FLAC; each
// with its sidecar, ready, and played from the copy's path.
func TestAlarmCopiesMake(t *testing.T) {
	drive := newFakeDrive(t)
	c := newTestCopies(t, drive)
	c.sync(usbList("usb:/a.mp3", "usb:/b.flac", "usb:/c.wav"))
	waitState(t, c, "usb:/a.mp3", copyReady)
	waitState(t, c, "usb:/b.flac", copyReady)
	waitState(t, c, "usb:/c.wav", copyReady)
	if len(dirFiles(t, c.dir)) != 6 { // three copies, three sidecars, no .tmp left
		t.Fatalf("the directory holds %v", dirFiles(t, c.dir))
	}
	// the MP3 byte for byte (it fits), under 49 KB
	p, ok := c.ready("usb:/a.mp3")
	if !ok || filepath.Ext(p) != ".mp3" {
		t.Fatalf("mp3 copy: %q %v", p, ok)
	}
	if got, want := mustRead(p), mustRead(filepath.Join(drive.dir, "a.mp3")); !bytes.Equal(got, want) {
		t.Errorf("the MP3 copy differs from the file (%d vs %d bytes)", len(got), len(want))
	}
	if s := copyState(c, "usb:/a.mp3"); s["bytes"].(int64) != int64(len(mustRead(filepath.Join(drive.dir, "a.mp3")))) {
		t.Errorf("mp3 bytes: %v", s)
	}
	// the FLAC and the WAV: 24 kHz mono FLAC
	for _, sound := range []string{"usb:/b.flac", "usb:/c.wav"} {
		p, ok := c.ready(sound)
		if !ok || filepath.Ext(p) != ".flac" {
			t.Fatalf("%s copy: %q %v", sound, p, ok)
		}
		st, err := flac.Open(p)
		if err != nil {
			t.Fatalf("%s: %v", sound, err)
		}
		st.Close()
		if st.Info.SampleRate != 24000 || st.Info.NChannels != 1 || st.Info.NSamples == 0 {
			t.Errorf("%s: STREAMINFO %+v", sound, st.Info)
		}
		b := output.NewBuffer(10)
		f, _ := os.Open(p)
		if err := output.Decode(f, b); err != nil { // the player plays it
			t.Errorf("%s: %v", sound, err)
		}
		f.Close()
	}
	// the budget counts them
	used := c.status()["used"].(int64)
	if used != int64(len(mustRead(filepath.Join(drive.dir, "a.mp3"))))+mustSize(t, c.ready2("usb:/b.flac"))+mustSize(t, c.ready2("usb:/c.wav")) {
		t.Errorf("used %d", used)
	}
	// a second sync changes nothing: no file rewritten
	before := mtimes(t, c.dir)
	c.sync(usbList("usb:/a.mp3", "usb:/b.flac", "usb:/c.wav"))
	time.Sleep(100 * time.Millisecond)
	if after := mtimes(t, c.dir); !equalMtimes(before, after) {
		t.Errorf("an unchanged list rewrote files: %v -> %v", before, after)
	}
	if n := drive.count("/a.mp3"); n < 2 {
		t.Errorf("/a.mp3 opened %d times", n) // looked at by every plan: it is there and unchanged
	}
}

func (c *alarmCopies) ready2(sound string) string {
	p, _ := c.ready(sound)
	return p
}

func mustSize(t *testing.T, p string) int64 {
	t.Helper()
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return st.Size()
}

func mustRead(p string) []byte {
	b, err := os.ReadFile(p)
	if err != nil {
		panic(err)
	}
	return b
}

func mtimes(t *testing.T, dir string) map[string]time.Time {
	m := map[string]time.Time{}
	for _, n := range dirFiles(t, dir) {
		m[n] = mustStat(t, filepath.Join(dir, n)).ModTime()
	}
	return m
}

func mustStat(t *testing.T, p string) os.FileInfo {
	st, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return st
}

func equalMtimes(a, b map[string]time.Time) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if !v.Equal(b[k]) {
			return false
		}
	}
	return true
}

// The budget: a copy that would go past it is refused ("too big") and not
// written; room made by another alarm going lets it through.
func TestAlarmCopiesBudget(t *testing.T) {
	drive := newFakeDrive(t)
	c := newTestCopies(t, drive)
	c.sync(usbList("usb:/a.mp3"))
	waitState(t, c, "usb:/a.mp3", copyReady)
	c.budget = c.status()["used"].(int64) + 1_000_000 // room for one small more, not for b.flac's estimate
	t.Logf("budget %d, used %d", c.budget, c.status()["used"])
	c.sync(usbList("usb:/a.mp3", "usb:/b.flac"))
	waitState(t, c, "usb:/b.flac", copyTooBig)
	if s := copyState(c, "usb:/b.flac"); s["error"] == "" || s["bytes"] != nil {
		t.Errorf("too big: %v", s)
	}
	if n := drive.count("/b.flac"); n != 1 { // looked at, never opened for the copy
		t.Errorf("/b.flac opened %d times", n)
	}
	if len(dirFiles(t, c.dir)) != 2 {
		t.Fatalf("the refused copy left files: %v", dirFiles(t, c.dir))
	}
	// the budget grows (another alarm's copy went): tried again, and it fits
	c.budget = alarmCopyBudget
	c.sync(usbList("usb:/a.mp3", "usb:/b.flac"))
	waitState(t, c, "usb:/b.flac", copyReady)
	// a copy that outgrows its estimate mid-way is stopped and refused
	drive.set("big.wav", wavTone(48000, 440, 20, 0.9), time.Now())
	c.budget = c.status()["used"].(int64) + 100_000
	c.sync(usbList("usb:/a.mp3", "usb:/b.flac", "usb:/big.wav"))
	waitState(t, c, "usb:/big.wav", copyTooBig)
	for _, n := range dirFiles(t, c.dir) {
		if strings.HasSuffix(n, ".tmp") {
			t.Errorf("a .tmp is left: %s", n)
		}
	}
}

// Copies no alarm uses go when the list is saved; a changed file is copied
// again and the old copy goes once the new one is complete.
func TestAlarmCopiesCleanupAndChange(t *testing.T) {
	drive := newFakeDrive(t)
	orig := mustRead(filepath.Join(drive.dir, "a.mp3"))
	c := newTestCopies(t, drive)
	c.sync(usbList("usb:/a.mp3", "usb:/b.flac"))
	waitState(t, c, "usb:/a.mp3", copyReady)
	waitState(t, c, "usb:/b.flac", copyReady)
	// b.flac's alarm goes: its copy goes, a.mp3's stays
	c.sync(usbList("usb:/a.mp3"))
	if n := len(dirFiles(t, c.dir)); n != 2 {
		t.Fatalf("%d files after removing an alarm: %v", n, dirFiles(t, c.dir))
	}
	if _, ok := c.ready("usb:/b.flac"); ok {
		t.Error("the removed alarm's copy is still served")
	}
	if s := copyState(c, "usb:/b.flac"); s != nil {
		t.Errorf("a copy state for an alarm that is gone: %v", s)
	}
	// the file changes on the drive: a new copy under a new name, the old one removed
	old := c.ready2("usb:/a.mp3")
	newer := time.Now().Add(time.Hour)
	drive.set("a.mp3", mustRead(filepath.Join(drive.dir, "c.wav")), newer) // a WAV named .mp3: fails as no audio
	c.sync(usbList("usb:/a.mp3"))
	waitState(t, c, "usb:/a.mp3", copyFailed)
	if p := c.ready2("usb:/a.mp3"); p != old || p == "" {
		t.Errorf("a failed new copy lost the old one: %q", p)
	}
	if n := len(dirFiles(t, c.dir)); n != 2 {
		t.Fatalf("%d files after a failed change: %v", n, dirFiles(t, c.dir))
	}
	// really changed, to good audio: copied, the old copy goes
	drive.set("a.mp3", orig[:20000], newer.Add(time.Hour))
	c.sync(usbList("usb:/a.mp3"))
	waitState(t, c, "usb:/a.mp3", copyReady)
	p := c.ready2("usb:/a.mp3")
	if p == old {
		t.Errorf("the changed file kept the old copy %q", p)
	}
	if got, want := mustRead(p), mustRead(filepath.Join(drive.dir, "a.mp3")); !bytes.Equal(got, want) {
		t.Errorf("the new copy is not the new file (%d vs %d bytes)", len(got), len(want))
	}
	if n := len(dirFiles(t, c.dir)); n != 2 {
		t.Fatalf("%d files after the change: %v", n, dirFiles(t, c.dir))
	}
	// no alarms: everything goes
	c.sync(alarms.List{{ID: "x", Time: "07:00", On: true}})
	if n := len(dirFiles(t, c.dir)); n != 0 {
		t.Fatalf("%d files without alarms: %v", n, dirFiles(t, c.dir))
	}
}

// A restart finds the copies by their sidecars without copying again, and
// clears what a crash left (a .tmp, a copy without its sidecar).
func TestAlarmCopiesRestart(t *testing.T) {
	drive := newFakeDrive(t)
	dir := filepath.Join(t.TempDir(), alarmCopyDir)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	c := newAlarmCopies(dir, log, drive.open)
	c.ensure("sda1#2")
	c.sync(usbList("usb:/a.mp3", "usb:/b.flac"))
	waitState(t, c, "usb:/a.mp3", copyReady)
	waitState(t, c, "usb:/b.flac", copyReady)
	before := mtimes(t, dir)
	// what a crash leaves
	os.WriteFile(filepath.Join(dir, "abc123.tmp"), []byte("half a copy"), 0o600)
	os.WriteFile(filepath.Join(dir, "deadbeef.flac"), []byte("fLaC"), 0o600)
	os.WriteFile(filepath.Join(dir, "0badf00d.json"), []byte(`{"src":"/gone.mp3","size":1,"mtime":1,"bytes":1}`), 0o600)
	// clockd starts again
	c2 := newAlarmCopies(dir, log, drive.open)
	c2.ensure("sda1#2")
	c2.sync(usbList("usb:/a.mp3", "usb:/b.flac"))
	for _, s := range []string{"usb:/a.mp3", "usb:/b.flac"} {
		if st := copyState(c2, s); st["state"] != copyReady {
			t.Fatalf("%s after the restart: %v", s, st)
		}
	}
	if after := mtimes(t, dir); len(after) != len(before) || !equalMtimes(before, after) {
		t.Errorf("the restart changed the directory: %v -> %v", before, after)
	}
	for _, n := range dirFiles(t, dir) {
		if n == "abc123.tmp" || n == "deadbeef.flac" || n == "0badf00d.json" {
			t.Errorf("a leftover survived: %s", n)
		}
	}
	if n := drive.count("/a.mp3"); n < 3 { // the restart looked at the drive, but no copy was made
		t.Errorf("/a.mp3 opened %d times", n)
	}
	if c2.status()["used"].(int64) != c.status()["used"].(int64) {
		t.Errorf("used after the restart: %d, before %d", c2.status()["used"], c.status()["used"])
	}
	// a copy that lost its sidecar is not trusted
	os.Remove(filepath.Join(dir, strings.TrimSuffix(filepath.Base(c2.ready2("usb:/b.flac")), ".flac")+".json"))
	c3 := newAlarmCopies(dir, log, drive.open)
	c3.sync(alarms.List{}) // nothing wanted: just the load
	if _, ok := c3.ready("usb:/b.flac"); ok {
		t.Error("a copy without its sidecar is served")
	}
}

// Without the drive nothing is copied and a ready copy stays; when the drive
// arrives (ensure) the copies start. A file that is no audio is tried once
// per file; a drive that goes mid-copy is tried again.
func TestAlarmCopiesDrive(t *testing.T) {
	drive := newFakeDrive(t)
	drive.setFail(true)
	c := newTestCopies(t, drive)
	c.sync(usbList("usb:/a.mp3", "usb:/bad.mp3"))
	time.Sleep(50 * time.Millisecond)
	if s := copyState(c, "usb:/a.mp3"); s["state"] != copyNone {
		t.Errorf("without the drive: %v", s)
	}
	// the drive arrives: ensure plans again
	drive.setFail(false)
	c.ensure("sda1#3")
	waitState(t, c, "usb:/a.mp3", copyReady)
	waitState(t, c, "usb:/bad.mp3", copyFailed)
	if s := copyState(c, "usb:/bad.mp3"); !strings.Contains(s["error"].(string), "no frame") {
		t.Errorf("bad.mp3: %v", s)
	}
	n := drive.count("/bad.mp3")
	c.sync(usbList("usb:/a.mp3", "usb:/bad.mp3")) // no retry for the same file
	c.ensure("sda1#3")
	time.Sleep(50 * time.Millisecond)
	if drive.count("/bad.mp3") != n+1 { // looked at (stat), not opened for a copy
		t.Errorf("bad.mp3 opened %d times after another sync (was %d)", drive.count("/bad.mp3"), n)
	}
	// the drive goes mid-copy: failed, and tried again when it is back
	drive.setFailAfter(1) // the plan's look succeeds, the copy's open fails
	c.sync(usbList("usb:/a.mp3", "usb:/bad.mp3", "usb:/c.wav"))
	waitState(t, c, "usb:/c.wav", copyFailed)
	drive.setFailAfter(0)
	c.ensure("sda1#4")
	waitState(t, c, "usb:/c.wav", copyReady)
	// the drive goes away: a ready copy stays ready
	drive.setFail(true)
	c.ensure("")
	c.sync(usbList("usb:/c.wav"))
	if s := copyState(c, "usb:/c.wav"); s["state"] != copyReady {
		t.Errorf("with the drive gone: %v", s)
	}
	if _, ok := c.ready("usb:/c.wav"); !ok {
		t.Error("the copy is not served without the drive")
	}
	// the status names every usb: sound and the budget
	st := c.status()
	if st["max"].(int64) != alarmCopyBudget || st["used"].(int64) != mustSize(t, c.ready2("usb:/c.wav")) {
		t.Errorf("status: %v", st)
	}
}

// A copy that fails on a file that opens fine (an MP3 whose ID3 tag claims
// more than the file holds: not "no audio", so start would not skip it) is
// not made again at once. fail used to kick, and the copy was made, failed
// and planned again without end, each round a .tmp created, written and
// removed on the flash. Now it waits for the next kick (a saved alarm list,
// the drive mounted again, another copy done), which tries it once more.
func TestAlarmCopyFailedWaitsForNextKick(t *testing.T) {
	drive := newFakeDrive(t)
	// ID3v2.4, no flags, a synchsafe size of 1 MB (within the budget, so
	// the copy is planned), then two bytes: the tag is longer than the file
	drive.set("tag.mp3", []byte("ID3\x04\x00\x00\x00\x40\x00\x00\x00"), time.Now())
	c := newTestCopies(t, drive)
	c.sync(usbList("usb:/tag.mp3"))
	waitState(t, c, "usb:/tag.mp3", copyFailed)
	n := drive.count("/tag.mp3") // the plan's look and the copy's open
	time.Sleep(300 * time.Millisecond)
	if got := drive.count("/tag.mp3"); got != n {
		t.Errorf("tag.mp3 opened %d times in 300 ms after its failure (was %d): planned again without end", got, n)
	}
	if s := copyState(c, "usb:/tag.mp3"); s["state"] != copyFailed || !strings.Contains(s["error"].(string), "ID3v2 tag is longer") {
		t.Fatalf("tag.mp3: %v", s)
	}
	for _, f := range dirFiles(t, c.dir) {
		if strings.HasSuffix(f, ".tmp") {
			t.Errorf("a .tmp is left behind: %v", dirFiles(t, c.dir))
		}
	}
	// the next kick tries the file once more, then waits again
	c.sync(usbList("usb:/tag.mp3"))
	waitCount(t, drive, "/tag.mp3", n+2)
	time.Sleep(300 * time.Millisecond)
	if got := drive.count("/tag.mp3"); got != n+2 {
		t.Errorf("tag.mp3 opened %d times after the next kick (wanted %d)", got, n+2)
	}
	if s := copyState(c, "usb:/tag.mp3"); s["state"] != copyFailed {
		t.Errorf("tag.mp3: %v", s)
	}
}

// waitCount waits until the drive's open count of p reaches n.
func waitCount(t *testing.T, d *fakeDrive, p string, n int) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); {
		if d.count(p) >= n {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("%s opened %d times, wanted at least %d", p, d.count(p), n)
}

// the fallback chain at ring time: the drive, else the copy, else the built-in
// tune; a drive that gives no audio in time is skipped for the copy.
func TestAlarmRingChain(t *testing.T) {
	var logs syncBuffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	cfg, err := config.Load(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	d := &daemon{log: log, cfg: cfg, face: &face{}, out: output.New(log), fw: &firmware{}}
	drive := newFakeDrive(t)
	state := filepath.Join(t.TempDir(), "state")
	c := newAlarmCopies(filepath.Join(state, alarmCopyDir), log, drive.open)
	c.ensure("sda1#1")
	d.alarms = &alarmCtl{d: d, path: filepath.Join(state, "alarms.json"), copies: c}

	expect := func(from string) {
		t.Helper()
		logs.reset()
		d.ring("usb:/a.mp3", "id", 0, 100)
		if line, ringing := logs.last("alarm:"), d.ringingAlarm(); ringing != "id" || !strings.Contains(line, from) {
			t.Errorf("wanted %q: ringing %q, log %q", from, ringing, line)
		}
		d.stopRinging()
	}

	// no USB socket at all (no web UI) and no copy: the built-in tune
	if d.ringUSB("/a.mp3", "id", 0, 100) {
		t.Fatal("rang from nowhere")
	}
	expect("built-in sound")
	// a copy, no drive: the copy rings
	c.sync(usbList("usb:/a.mp3"))
	waitState(t, c, "usb:/a.mp3", copyReady)
	expect("copy on the clock")
	// the drive is there: the original rings
	oldMount, oldMounted := usbMount, usbMounted
	usbMount, usbMounted = drive.dir, func() (string, string, string, bool) { return "sda1", "vfat", "ro", true }
	defer func() { usbMount, usbMounted = oldMount, oldMounted }()
	d.fw.wb.Store(&webBackend{d: d, usb: &usbSock{}})
	expect("USB drive")
	// the drive goes: back to the copy
	usbMounted = func() (string, string, string, bool) { return "", "", "", false }
	expect("copy on the clock")
	// the drive is back but its file is gone: the copy
	usbMounted = func() (string, string, string, bool) { return "sda1", "vfat", "ro", true }
	os.Remove(filepath.Join(drive.dir, "a.mp3"))
	expect("copy on the clock")
	// no drive, no copy: the tune
	usbMounted = func() (string, string, string, bool) { return "", "", "", false }
	c.sync(alarms.List{})
	expect("built-in sound")
}

// a music file that gives no audio within the wait is skipped (a drive
// spinning up, a dead read), and the caller's next sound rings instead
func TestRingFileSilent(t *testing.T) {
	var logs syncBuffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	cfg, err := config.Load(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	d := &daemon{log: log, cfg: cfg, face: &face{}, out: output.New(log), fw: &firmware{}}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer w.Close()
	defer r.Close()
	open := func() (*os.File, error) { return r, nil }
	next := false
	start := time.Now()
	if d.ringFile("USB drive", "/slow.flac", open, 150*time.Millisecond, "id", 0, 100, func() { next = true }) {
		t.Fatal("a silent file rang")
	}
	if took := time.Since(start); took < 100*time.Millisecond || took > 2*time.Second {
		t.Errorf("gave up after %v", took)
	}
	if next {
		t.Error("next ran although nothing rang")
	}
	if line := logs.last("alarm: no audio"); !strings.Contains(line, "in time") {
		t.Errorf("log %q", line)
	}
	d.mu.Lock()
	ringing := d.alarm != nil
	d.mu.Unlock()
	if ringing {
		t.Error("a voice was left ringing")
	}
}

// syncBuffer is a log sink safe for the goroutines of a ringing alarm.
type syncBuffer struct {
	mu  sync.Mutex
	b   bytes.Buffer
	sep string
}

func (s *syncBuffer) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.b.Write(p)
}

func (s *syncBuffer) reset() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.b.Reset()
}

// last is the last log line containing key.
func (s *syncBuffer) last(key string) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	var line string
	for _, l := range strings.Split(s.b.String(), "\n") {
		if strings.Contains(l, key) {
			line = l
		}
	}
	return line
}
