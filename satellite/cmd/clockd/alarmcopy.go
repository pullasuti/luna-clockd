package main

// Copies of the alarm music. An alarm with the sound "usb:<path>" plays a
// file from the USB drive; a copy of the file's first five minutes on the
// clock's flash plays when the drive is missing or slow, and the built-in
// tune when there is none (ringUSB: the drive, then the copy, then the tune).
// An alarm with the sound "upload:<id>" plays an uploaded sound (alarmsound.go):
// the same directory, budget and transcoder, kept until it is deleted.
//
// An MP3 is copied as it is, cut at a frame boundary (output.CutMP3); a FLAC
// or WAV file is transcoded to mono 24 kHz FLAC (alarmtranscode.go). The
// copies live in <state>/alarm-music/: <hash>.<mp3|flac> named by a hash of
// the drive path, size and mtime (a changed file is copied again) and a
// sidecar <hash>.json saying which track it is, written after the copy: a
// file without one is incomplete. /data is UBIFS on raw NAND, so a copy is
// written once per picked track (a few hundred kB to 12 MB; FLAC copies
// 4-10 MB) and only again when the file changes; one no alarm uses goes when
// the alarms are saved or clockd starts. All copies together stay under
// alarmCopyBudget; a copy is made in the background, one at a time, and is
// not played until it is complete.

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"lenovo-satellite/internal/alarms"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/output"
)

const (
	alarmCopyLen     = alarmMs * time.Millisecond // how much of a track a copy keeps: the 5 minutes an alarm rings
	alarmCopyBudget  = 30 << 20                   // all copies together, on /data
	alarmCopyFLACEst = 10 << 20                   // the most a 5-minute mono 24 kHz FLAC of dense music takes (most: 4-8 MB)
	alarmCopyDir     = "alarm-music"
)

// the copy states (as the alarm page shows them)
const (
	copyNone    = "none"
	copyCopying = "copying"
	copyReady   = "ready"
	copyFailed  = "failed"
	copyTooBig  = "too big"
)

// errTooBig: the copy would have gone past the budget held for it.
var errTooBig = errors.New("not enough of the music budget left")

// alarmCopy is one copy of a track (made, being made or refused).
type alarmCopy struct {
	sound string // the alarm sound it is for ("usb:/Music/a.mp3")
	src   string // the track on the drive
	size  int64
	mtime int64
	hash  string // its file's name, without the extension
	ext   string // ".mp3" or ".flac"

	state    string
	reserved int64  // budget held while it is made
	bytes    int64  // the copy's size once ready
	err      string // why it failed or was refused
	need     int64  // refused: the least it would have needed
	bad      bool   // the file is no audio: not tried again until it changes
}

// alarmTrack is what there is for one sound.
type alarmTrack struct {
	ready   *alarmCopy
	copying *alarmCopy
	failed  *alarmCopy // failed or too big; nil once it is ready again
}

// alarmCopies is the engine: the directory, how to reach the drive and the
// state of every wanted copy. nil (tests, no state dir) answers "none".
type alarmCopies struct {
	dir    string
	log    *slog.Logger
	open   func(path string) (*os.File, error) // a track on the mounted drive; an error without the drive
	budget int64

	loadMu sync.Mutex // the one read of the directory (local flash: brief)
	planMu sync.Mutex // one start at a time (it reads the drive)
	mu     sync.Mutex // the fields below
	loaded bool
	drive  string                 // the drive ensure() last saw ("" = none)
	wanted map[string]string      // sound -> drive path, from the last sync (nil before it)
	list   alarms.List            // the alarms of the last sync (which uploads are in use)
	gen    uint64                 // counts kicks: a start with an older gen steps aside
	tracks map[string]*alarmTrack // by sound
	work   chan *alarmCopy        // the copies to make, one at a time
	stop   chan struct{}          // Close: the worker ends (tests; clockd keeps one for its life)
	closer sync.Once

	uploads   map[string]*soundUpload // the uploaded sounds, by id (alarmsound.go)
	uploading *soundUpload            // the one being received; nil = none (one at a time)

	// profileList gives the alarm audio profiles (config Voice.AlarmProfiles;
	// nil in tests): their usb: sounds get copies like alarms' (sync) and
	// uploads they use are in use (usedByLocked).
	profileList func() []config.AlarmProfile
}

// profiles are the alarm audio profiles, none without a config.
func (c *alarmCopies) profiles() []config.AlarmProfile {
	if c.profileList == nil {
		return nil
	}
	return c.profileList()
}

func newAlarmCopies(dir string, log *slog.Logger, open func(string) (*os.File, error)) *alarmCopies {
	c := &alarmCopies{dir: dir, log: log, open: open, budget: alarmCopyBudget, // wanted nil until the first sync
		tracks: map[string]*alarmTrack{}, uploads: map[string]*soundUpload{}, work: make(chan *alarmCopy, 2*alarms.Max),
		stop: make(chan struct{})}
	go func() {
		for {
			select {
			case e := <-c.work:
				c.make(e)
			case <-c.stop:
				return
			}
		}
	}()
	return c
}

// Close ends the copy worker. clockd never calls it (one for the daemon's
// life); tests that make many do, or each leaves a goroutine behind (a
// fuzz run of the config made hundreds of thousands and slowed to a halt).
func (c *alarmCopies) Close() { c.closer.Do(func() { close(c.stop) }) }

// usbMusicOpen opens a track on the mounted USB drive (through the web UI's
// USB socket: confined to the mount, audio files only), for the copies and
// for ringing from the drive.
func (d *daemon) usbMusicOpen(path string) (*os.File, error) {
	if d.fw == nil {
		return nil, errors.New("no USB socket")
	}
	wb := d.fw.wb.Load()
	if wb == nil || wb.usb == nil {
		return nil, errors.New("no USB socket")
	}
	f, _, err := wb.usb.OpenAudio(path)
	return f, err
}

// sync: the alarms changed (saved, or read at start). Copies no alarm uses
// go at once (local flash only); missing ones start in the background when
// the drive is there, so the save never waits on the drive.
func (c *alarmCopies) sync(l alarms.List) {
	if c == nil {
		return
	}
	wanted := map[string]string{}
	for _, a := range l {
		if p, ok := strings.CutPrefix(a.Sound, "usb:"); ok {
			wanted[a.Sound] = p
		}
	}
	for _, p := range c.profiles() { // a profile's usb: sound gets its copy like an alarm's
		if path, ok := strings.CutPrefix(p.Sound, "usb:"); ok {
			wanted[p.Sound] = path
		}
	}
	c.mu.Lock()
	c.wanted = wanted
	c.list = append(alarms.List{}, l...)
	c.gen++ // plans running on the old list step aside before reconcile drops its tracks (see start)
	c.mu.Unlock()
	c.reconcile()
	c.kick()
}

// ensure is told which drive is mounted ("" = none); cheap to call often. A
// drive that arrived starts the copies that waited for it.
func (c *alarmCopies) ensure(drive string) {
	if c == nil {
		return
	}
	c.mu.Lock()
	same := drive == c.drive
	c.drive = drive
	c.mu.Unlock()
	if same || drive == "" {
		return
	}
	c.kick()
}

// ready is the copy of a usb: sound (its path) once it is complete.
func (c *alarmCopies) ready(sound string) (string, bool) {
	if c == nil {
		return "", false
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	t := c.tracks[sound]
	if t == nil || t.ready == nil {
		return "", false
	}
	return filepath.Join(c.dir, t.ready.hash+t.ready.ext), true
}

// status is for the alarm page: the copy state per usb: sound (state, bytes
// when ready, error when it failed) and the budget.
func (c *alarmCopies) status() map[string]any {
	states := map[string]any{}
	st := map[string]any{"states": states, "used": int64(0), "max": int64(alarmCopyBudget)}
	if c == nil {
		return st
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	for sound := range c.wanted {
		s := map[string]any{"state": copyNone}
		if t := c.tracks[sound]; t != nil {
			if e := t.copying; e != nil {
				s["state"] = copyCopying
			} else if e := t.failed; e != nil {
				s["state"], s["error"] = e.state, e.err
			} else if e := t.ready; e != nil {
				s["state"], s["bytes"] = copyReady, e.bytes
			}
		}
		states[sound] = s
	}
	st["used"], st["max"] = c.usedLocked(), c.budget
	return st
}

// usedLocked is the budget in use: ready copies and uploads by their size,
// copies and uploads being made by what was held for them.
func (c *alarmCopies) usedLocked() int64 {
	var n int64
	for _, t := range c.tracks {
		if t.ready != nil {
			n += t.ready.bytes
		}
		if t.copying != nil {
			n += t.copying.reserved
		}
	}
	for _, u := range c.uploads {
		n += u.bytes
	}
	if c.uploading != nil {
		n += c.uploading.reserved
	}
	return n
}

func (e *alarmCopy) file(dir string) []string {
	return []string{filepath.Join(dir, e.hash+e.ext), filepath.Join(dir, e.hash+".json")}
}

// sidecar is the .json next to a copy or an upload: which track or file it
// is, and that it is complete. A copy names the track on the drive (Src); an
// upload has no Src and carries the user's Name for it and its Role
// ("music" or "message"; absent in one from before the role, which is left
// as it is: alarmsound.go derives it) instead; a rendered text
// (alarmtts.go) also says what it says (Kind "tts").
type sidecar struct {
	Src      string `json:"src,omitempty"`
	Size     int64  `json:"size"`
	MTime    int64  `json:"mtime,omitempty"`
	Bytes    int64  `json:"bytes"`
	Name     string `json:"name,omitempty"`
	Role     string `json:"role,omitempty"`
	Created  int64  `json:"created,omitempty"`
	Kind     string `json:"kind,omitempty"`
	Text     string `json:"text,omitempty"`
	Engine   string `json:"engine,omitempty"`
	Voice    string `json:"voice,omitempty"`
	Language string `json:"language,omitempty"`
}

// upload reports whether the sidecar is an uploaded sound's (alarmsound.go).
func (s sidecar) upload() bool { return s.Src == "" && s.Name != "" && s.Bytes > 0 }

// reconcile brings the directory in line with the alarm list, touching
// only the clock's own flash: the directory is read once, and copies no alarm
// uses go.
func (c *alarmCopies) reconcile() {
	if err := c.load(); err != nil {
		c.log.Warn("alarm music: copies not read", "err", err)
	}
	c.mu.Lock()
	var gone []string
	for sound, t := range c.tracks {
		if _, ok := c.wanted[sound]; !ok {
			if t.ready != nil {
				gone = append(gone, t.ready.file(c.dir)...)
				c.log.Info("alarm music: copy removed, no alarm uses it", "file", t.ready.src, "bytes", t.ready.bytes)
			}
			delete(c.tracks, sound) // one still being made is dropped when it is done
		}
	}
	c.mu.Unlock()
	for _, p := range gone {
		os.Remove(p)
	}
}

// kick asks for the copies that can start now; the drive is read in the
// background. A newer kick supersedes an older one that has not run yet.
func (c *alarmCopies) kick() {
	c.mu.Lock()
	c.gen++
	gen := c.gen
	c.mu.Unlock()
	go c.start(gen)
}

// start is the drive half of a plan: for every wanted sound without an
// up-to-date copy, the file on the drive is looked at and a copy queued
// when the budget allows. One at a time.
func (c *alarmCopies) start(gen uint64) {
	c.planMu.Lock()
	defer c.planMu.Unlock()
	if err := c.load(); err != nil {
		c.log.Warn("alarm music: copies not read", "err", err)
	}
	c.mu.Lock()
	wanted, drive := c.wanted, c.drive
	c.mu.Unlock()
	if wanted == nil || drive == "" {
		return // the list is not known yet, or nothing to read from until a drive is mounted
	}
	for sound, src := range wanted {
		c.mu.Lock()
		if gen != c.gen {
			c.mu.Unlock()
			return // superseded
		}
		t := c.tracks[sound]
		if t == nil {
			t = &alarmTrack{}
			c.tracks[sound] = t
		}
		busy := t.copying != nil
		ready, failed := t.ready, t.failed
		used, budget := c.usedLocked(), c.budget
		c.mu.Unlock()
		if busy {
			continue
		}
		f, err := c.open(src)
		if err != nil {
			continue // not on the drive (now): a ready copy keeps serving
		}
		st, err := f.Stat()
		var est int64
		var ext string
		if err == nil {
			est, ext = c.estimate(src, f, st)
		}
		f.Close()
		if err != nil || !st.Mode().IsRegular() {
			continue
		}
		size, mtime := st.Size(), st.ModTime().Unix()
		same := func(e *alarmCopy) bool { return e != nil && e.size == size && e.mtime == mtime }
		if same(ready) || (same(failed) && (failed.bad || budget-used < failed.need)) {
			continue // up to date; or no audio in this file, or still too big for the budget (fail)
		}
		if est > budget-used {
			c.mu.Lock()
			t.failed = &alarmCopy{sound: sound, src: src, size: size, mtime: mtime, state: copyTooBig, need: est,
				err: fmt.Sprintf("needs about %d MB, %d MB of the %d MB budget left", est>>20, (budget-used)>>20, budget>>20)}
			c.mu.Unlock()
			c.log.Warn("alarm music: copy refused, the budget is full", "file", src, "about", est>>20, "free", (budget-used)>>20)
			continue
		}
		e := &alarmCopy{sound: sound, src: src, size: size, mtime: mtime, ext: ext,
			hash: copyHash(src, size, mtime), state: copyCopying, reserved: est}
		c.mu.Lock()
		t.copying = e
		c.mu.Unlock()
		c.log.Info("alarm music: copying", "file", src, "about_mb", est>>20)
		select {
		case c.work <- e:
		case <-c.stop:
			return
		}
	}
}

// estimate is the most a copy of the open file will take, and its extension:
// an MP3 its tag plus five minutes of frames, else a mono 24 kHz FLAC.
func (c *alarmCopies) estimate(src string, f *os.File, st os.FileInfo) (int64, string) {
	if strings.EqualFold(filepath.Ext(src), ".mp3") {
		audio := min(st.Size(), output.MP3Max)
		var head [10]byte
		if n, err := f.ReadAt(head[:], 0); err == nil && n == 10 && string(head[:3]) == "ID3" {
			tag := 10 + synchsafe(head[6:10])
			if head[5]&0x10 != 0 {
				tag += 10
			}
			audio = max(0, min(st.Size()-int64(tag), output.MP3Max)) + int64(tag)
		}
		return audio, ".mp3"
	}
	return alarmCopyFLACEst, ".flac"
}

func synchsafe(b []byte) int64 {
	return int64(b[0]&0x7F)<<21 | int64(b[1]&0x7F)<<14 | int64(b[2]&0x7F)<<7 | int64(b[3]&0x7F)
}

// copyHash names a copy: the drive path, size and mtime, so a changed file
// gets another name (and the old copy goes once the new one is complete).
func copyHash(src string, size, mtime int64) string {
	sum := sha256.Sum256([]byte(fmt.Sprintf("%s\n%d\n%d\n", src, size, mtime)))
	return hex.EncodeToString(sum[:8])
}

// load reads the directory once: a copy with its sidecar is ready; anything
// else there (a .tmp, a copy without its sidecar) is a leftover and goes.
func (c *alarmCopies) load() error {
	c.loadMu.Lock()
	defer c.loadMu.Unlock()
	c.mu.Lock()
	loaded := c.loaded
	c.mu.Unlock()
	if loaded {
		return nil
	}
	des, err := os.ReadDir(c.dir)
	if errors.Is(err, os.ErrNotExist) {
		c.mu.Lock()
		c.loaded = true
		c.mu.Unlock()
		return nil
	}
	if err != nil {
		return err
	}
	sides := map[string]sidecar{} // by file name: the copies' and the uploads'
	files := map[string]os.DirEntry{}
	for _, de := range des {
		name := de.Name()
		if filepath.Ext(name) == ".json" {
			b, err := os.ReadFile(filepath.Join(c.dir, name))
			var s sidecar
			if err == nil && json.Unmarshal(b, &s) == nil && ((s.Src != "" && strings.HasPrefix(s.Src, "/")) || s.upload()) {
				sides[strings.TrimSuffix(name, ".json")] = s
				continue
			}
			os.Remove(filepath.Join(c.dir, name))
		} else {
			files[name] = de
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.loaded = true
	for name, de := range files {
		base, ext := strings.TrimSuffix(name, filepath.Ext(name)), filepath.Ext(name)
		s, ok := sides[base]
		if !ok || (ext != ".mp3" && ext != ".flac") || !de.Type().IsRegular() || (s.upload() && !alarms.UploadID(base)) {
			os.Remove(filepath.Join(c.dir, name)) // a .tmp, or a copy that never completed
			continue
		}
		delete(sides, base)
		info, err := de.Info()
		if err != nil || info.Size() != s.Bytes {
			os.Remove(filepath.Join(c.dir, name))
			os.Remove(filepath.Join(c.dir, base+".json"))
			continue
		}
		if s.upload() {
			if c.uploads[base] == nil {
				c.uploads[base] = &soundUpload{id: base, name: s.Name, role: s.Role, size: s.Size, created: time.Unix(s.Created, 0), ext: ext, bytes: s.Bytes, tts: s.speech()}
			}
			continue
		}
		sound := "usb:" + s.Src
		if c.tracks[sound] != nil {
			os.Remove(filepath.Join(c.dir, name))
			os.Remove(filepath.Join(c.dir, base+".json"))
			continue
		}
		c.tracks[sound] = &alarmTrack{ready: &alarmCopy{sound: sound, src: s.Src, size: s.Size, mtime: s.MTime,
			hash: base, ext: ext, state: copyReady, bytes: s.Bytes}}
	}
	for base := range sides { // a sidecar without its file
		os.Remove(filepath.Join(c.dir, base+".json"))
	}
	return nil
}

// make writes one copy (the worker): to .tmp, synced, then renamed into place
// and given its sidecar; only then is it ready. A failure leaves the old copy
// (if any) in service.
func (c *alarmCopies) make(e *alarmCopy) {
	start := time.Now()
	c.mu.Lock()
	current := c.tracks[e.sound] != nil && c.tracks[e.sound].copying == e
	c.mu.Unlock()
	if !current {
		return
	}
	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		c.fail(e, err)
		return
	}
	tmp := filepath.Join(c.dir, e.hash+".tmp")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	c.mu.Lock()
	ceiling := c.budget - (c.usedLocked() - e.reserved) // what the others leave
	c.mu.Unlock()
	var n int64
	if err == nil {
		w := &budgetWriter{w: f, max: ceiling}
		var src *os.File
		if src, err = c.open(e.src); err == nil {
			var st os.FileInfo
			if st, err = src.Stat(); err == nil && (st.Size() != e.size || st.ModTime().Unix() != e.mtime) {
				err = errChanged
			}
		}
		if err == nil {
			if e.ext == ".mp3" {
				n, _, err = output.CutMP3(w, src, alarmCopyLen)
			} else {
				_, err = toFLAC24(src, w, alarmCopyLen)
				n = w.n
			}
		}
		if src != nil {
			src.Close()
		}
		if err == nil {
			if st, err := f.Stat(); err == nil { // the real size (the FLAC header is rewritten in place)
				n = st.Size()
			}
			err = f.Sync()
		}
		f.Close()
	}
	if err == nil {
		if err = os.Rename(tmp, filepath.Join(c.dir, e.hash+e.ext)); err == nil {
			err = writeSidecar(c.dir, e.hash, sidecar{Src: e.src, Size: e.size, MTime: e.mtime, Bytes: n})
		}
	}
	if err != nil {
		os.Remove(tmp)
		os.Remove(filepath.Join(c.dir, e.hash+e.ext)) // a sidecar that failed
		os.Remove(filepath.Join(c.dir, e.hash+".json"))
		c.fail(e, err)
		return
	}
	c.mu.Lock()
	t := c.tracks[e.sound]
	if t == nil || t.copying != e { // its alarm went away meanwhile
		c.mu.Unlock()
		os.Remove(filepath.Join(c.dir, e.hash+e.ext))
		os.Remove(filepath.Join(c.dir, e.hash+".json"))
		return
	}
	var old []string
	if t.ready != nil && t.ready.hash != e.hash {
		old = t.ready.file(c.dir)
	}
	e.state, e.bytes, e.reserved = copyReady, n, 0
	t.ready, t.copying, t.failed = e, nil, nil
	c.mu.Unlock()
	for _, p := range old {
		os.Remove(p)
	}
	if len(old) > 0 {
		c.log.Info("alarm music: the file changed, its old copy removed", "file", e.src)
	}
	c.log.Info("alarm music: copy ready", "file", e.src, "bytes", n, "took", time.Since(start).Round(time.Millisecond))
	c.kick() // a refused one may fit now
}

// errChanged: the file on the drive is not the one that was planned.
var errChanged = errors.New("the file changed before it was copied")

// fail records why e was not made. Nothing is planned again at once: a copy
// that fails the same way on the same file (a read error, a decoder error
// the file always gives, no space) would else be made, fail and be planned
// again without end, each round a .tmp created and removed on the flash.
// A changed file (not failed: planned from its new size and time) and any
// other failure wait for the next kick (a saved alarm list, the drive
// mounted again, another copy done); start skips a file with no audio, and
// one too big while the budget is as it was, until it changes.
func (c *alarmCopies) fail(e *alarmCopy, err error) {
	c.mu.Lock()
	t := c.tracks[e.sound]
	if t == nil || t.copying != e {
		c.mu.Unlock()
		return
	}
	t.copying = nil
	if errors.Is(err, errChanged) {
		t.failed = nil
	} else {
		if errors.Is(err, errTooBig) {
			e.state, e.err, e.need = copyTooBig, "more than the budget left for it", e.reserved+1
		} else {
			e.state, e.err, e.bad = copyFailed, err.Error(), errors.Is(err, errBadAudio) || errors.Is(err, output.ErrNoFrame)
		}
		t.failed = e
	}
	c.mu.Unlock()
	c.log.Warn("alarm music: copy failed", "file", e.src, "err", err)
}

// writeSidecar writes a copy's sidecar atomically (after the copy itself).
func writeSidecar(dir, hash string, s sidecar) error {
	b, _ := json.Marshal(s)
	tmp := filepath.Join(dir, hash+".json.tmp")
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, hash+".json"))
}

// budgetWriter is the copy's file with a ceiling: past max it fails with
// errTooBig, so a copy never takes more than the budget held for it.
type budgetWriter struct {
	w      io.WriteSeeker
	n, max int64
}

func (b *budgetWriter) Write(p []byte) (int, error) {
	if b.n+int64(len(p)) > b.max {
		return 0, errTooBig
	}
	n, err := b.w.Write(p)
	b.n += int64(n)
	return n, err
}

func (b *budgetWriter) Seek(off int64, whence int) (int64, error) { return b.w.Seek(off, whence) }

// ---- ringing ----

// ringDrive rings with the original on the USB drive; false without the
// drive or the file, or when it gives no audio in time (ringFile). A drive
// that fails while ringing hands over to the copy.
func (d *daemon) ringDrive(path, alarmID string, fade, vol int) bool {
	if d.fw == nil || d.fw.wb.Load() == nil || d.fw.wb.Load().usb == nil {
		return false // no USB socket (no web UI)
	}
	open := func() (*os.File, error) { return d.usbMusicOpen(path) }
	next := func() {
		if !d.ringCopy(path, alarmID, fade, vol) {
			d.ring("", alarmID, fade, vol)
		}
	}
	return d.ringFile("USB drive", path, open, usbAlarmWait, alarmID, fade, vol, next)
}

// ringCopy rings with the copy on the clock (the track's first five
// minutes); false without one. A copy that fails while ringing falls back to
// the built-in tune.
func (d *daemon) ringCopy(path, alarmID string, fade, vol int) bool {
	if d.alarms == nil {
		return false
	}
	file, ok := d.alarms.copies.ready("usb:" + path)
	if !ok {
		return false
	}
	open := func() (*os.File, error) { return os.Open(file) }
	return d.ringFile("copy on the clock", path, open, usbAlarmWait, alarmID, fade, vol, func() { d.ring("", alarmID, fade, vol) })
}

// ringUpload rings with an uploaded sound (alarmsound.go: on the clock's
// flash, no drive involved); false without one (deleted, its file gone), so
// the built-in tune rings. A sound that fails while ringing falls back to
// the tune too.
func (d *daemon) ringUpload(id, alarmID string, fade, vol int) bool {
	if d.alarms == nil {
		return false
	}
	file, ok := d.alarms.copies.uploadFile(id)
	if !ok {
		return false
	}
	open := func() (*os.File, error) { return os.Open(file) }
	return d.ringFile("uploaded sound", "upload:"+id, open, usbAlarmWait, alarmID, fade, vol, func() { d.ring("", alarmID, fade, vol) })
}
