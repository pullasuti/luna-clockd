package main

// Uploaded alarm sounds: a user uploads an MP3, FLAC or WAV in the web UI
// (POST /api/sounds) and picks it as an alarm's sound ("upload:<id>", the
// ring chain in alarms.go: the upload, else the built-in tune). The sounds
// live beside the USB copies in <state>/alarm-music under the same budget
// (alarmcopy.go: one 30 MB for both) and are made by the same transcoder:
// an MP3 is kept as it is, cut at a frame boundary after five minutes
// (output.CutMP3); a FLAC or WAV becomes mono 24 kHz FLAC (toFLAC24).
// <id>.json beside it holds the user's name for it, its role ("music" or
// "message": which list the web UI sorts it into; set at upload with
// ?role=, changed with POST /api/sounds/{id}/role, and nothing at ring
// time depends on it), the uploaded size, the stored size and when it
// came; a file without one is incomplete and goes at the next start. A
// sidecar from before the role (no "role" in it) is not rewritten: the
// role is derived when it is read (soundUpload.roleOf).
//
// The id is the first 16 hex digits of the SHA-256 of the bytes read (of
// an MP3 longer than five minutes: of what the cut read). The same file
// again is the same sound, so nothing is stored twice and no "already
// there" bookkeeping is needed; a different file never shares an id; and
// the id needs no counter or file to persist. A text rendered by Home
// Assistant (alarmtts.go) is stored the same way, with what it says in
// the sidecar.
//
// The body is never held whole or written raw (/tmp is 32 MB of RAM): it
// streams through the cutter or the decoder. What it will take is
// estimated from the body's first bytes (estimateSound) and held in the
// budget; the result is written to a .tmp under the budget's hard cap
// (budgetWriter), synced, and renamed under its id once the body is
// through (the hash is complete then); the sidecar comes last. One upload
// at a time; a second is refused busy. Uploads are the user's files: the
// cleanup that removes USB copies no alarm uses leaves them alone, and one
// goes only by delete, refused while an alarm uses it.
//
// Flash writes: per upload one file and one sidecar (a few hundred kB to
// 12 MB), per delete two removals, per role change one sidecar (a few
// hundred bytes, only when the role changes); nothing periodic.

import (
	"bytes"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"hash"
	"io"
	"math"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode"

	"lenovo-satellite/internal/alarms"
	"lenovo-satellite/internal/output"
)

const (
	soundMaxBody = 60 << 20 // the most an upload's body may be (internal/web): a five-minute WAV in 48 kHz stereo is 55 MB
	soundHead    = 16 << 10 // how much of the body is looked at to tell what it is and how big it will be
	soundNameMax = 60       // runes kept of the file name

	roleMusic   = "music"   // a sound's role: an alarm's sound
	roleMessage = "message" // a sound's role: a spoken text, a short clip over the music
	// roleShortSeconds: a file shorter than this is a message when its
	// sidecar has no role (an old one); 0 (unknown) and longer count as music.
	roleShortSeconds = 20.0
)

// The refusals (the web backend gives them their status: busy and in use
// 409, not audio 415, too big 413, Home Assistant's side 502).
var (
	errUploadBusy  = errors.New("another sound is uploading; try again when it is done")
	errNotAudio    = errors.New("not an MP3, FLAC or WAV file")
	errNoSuchSound = errors.New("no such sound")
	errSoundInUse  = errors.New("the sound is used by an alarm")
	errShortBody   = errors.New("the file ended early")
)

// soundUpload is one uploaded sound: a file, or a text Home Assistant
// spoke (tts, alarmtts.go).
type soundUpload struct {
	id       string // 16 hex: its file's name without the extension
	name     string // the user's name for it (the file name; a clip's: its text)
	role     string // roleMusic or roleMessage once set; "" = not in the sidecar (an old one): roleOf derives it
	size     int64  // the uploaded bytes
	created  time.Time
	ext      string      // ".mp3" or ".flac"
	bytes    int64       // the stored size
	reserved int64       // while it is being received (c.uploading): the budget held for it
	tts      *speechInfo // a rendered text; nil for an uploaded file
}

// soundRole is a role as the API takes it (the upload's ?role=, a role
// change's JSON): "music" or "message"; anything else is a bad request.
func soundRole(role string) (string, error) {
	switch role {
	case roleMusic, roleMessage:
		return role, nil
	}
	return "", fmt.Errorf("role %q: want music or message", role)
}

// upload receives a sound from the web UI: name is the file's name as the
// browser had it, role what the UI asked for ("" or absent: music), body
// the file itself (an MP3, FLAC or WAV; nothing else is trusted about it),
// size its Content-Length when known (-1). The answer is the entry GET
// /api/sounds lists. Refused: a bad role (400, before anything is read),
// errUploadBusy, errNotAudio, errTooBig (the budget, before anything is
// written); a body that fails mid-way (over the limit, the browser gone) is
// that error, and nothing stays on the flash.
func (c *alarmCopies) upload(name, role string, body io.Reader, size int64) (map[string]any, error) {
	if role == "" {
		role = roleMusic // not asked for: an uploaded file is music
	}
	if _, err := soundRole(role); err != nil {
		return nil, err
	}
	if c == nil {
		return nil, errors.New("no state directory for sounds")
	}
	if err := c.load(); err != nil {
		return nil, err
	}
	c.mu.Lock()
	if c.uploading != nil {
		c.mu.Unlock()
		return nil, errUploadBusy
	}
	c.uploading = &soundUpload{}
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.uploading = nil
		c.mu.Unlock()
	}()
	u, err := c.receive(name, role, body, size, nil)
	if err != nil {
		return nil, err
	}
	seconds := soundSeconds(filepath.Join(c.dir, u.id+u.ext))
	c.mu.Lock()
	defer c.mu.Unlock()
	times, profiles := c.usedByLocked(u.id)
	return soundEntry(u, times, profiles, seconds), nil
}

// receive is the work of one upload: look at the head, hold the budget,
// stream the body into .tmp, then name it by its hash and write its
// sidecar. role is the sound's role as given (validated: music or message;
// a rendered text is a message). tts is what a rendered text says
// (alarmtts.go), nil for a file; the id is the content's hash either way,
// so the same audio as a stored sound is that sound, with the name and the
// role it already has.
func (c *alarmCopies) receive(name, role string, body io.Reader, size int64, tts *speechInfo) (*soundUpload, error) {
	started := time.Now()
	br := &errReader{r: body} // the cutter and the decoders read a short body as a file's end: kept apart
	hr := &hashReader{r: br, h: sha256.New()}
	head := make([]byte, soundHead)
	n, err := io.ReadFull(hr, head)
	if err != nil && err != io.ErrUnexpectedEOF {
		return nil, err
	}
	head = head[:n]
	kind := output.Kind(head)
	if kind == "" {
		return nil, fmt.Errorf("%w: it starts with %s", errNotAudio, headPreview(head))
	}
	src := io.MultiReader(bytes.NewReader(head), hr)
	est, ext := estimateSound(kind, head, size)
	c.mu.Lock()
	free := c.budget - c.usedLocked()
	if est > free {
		c.mu.Unlock()
		c.log.Warn("alarm sound: upload refused, the budget is full", "name", name, "about", est>>20, "free", free>>20)
		return nil, fmt.Errorf("%w: it needs about %d MB and %d MB of the %d MB budget are left (delete a sound, or an alarm's USB copy)",
			errTooBig, (est+(1<<20)-1)>>20, free>>20, c.budget>>20)
	}
	c.uploading.reserved = est
	c.mu.Unlock()

	if err := os.MkdirAll(c.dir, 0o700); err != nil {
		return nil, err
	}
	tmp := filepath.Join(c.dir, "upload-"+randomHex(8)+".tmp")
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return nil, err
	}
	var stored int64
	cut := false
	w := &budgetWriter{w: f, max: free} // what the others leave: never past the budget
	if kind == "mp3" {
		_, cut, err = output.CutMP3(w, src, alarmCopyLen)
	} else {
		cut, err = toFLAC24(src, w, alarmCopyLen)
	}
	if err == nil && br.err != nil {
		err = br.err // the body failed: not a complete file, whatever the decoder made of it
	}
	if err == nil && !cut && size >= 0 && hr.n != size {
		err = fmt.Errorf("%w: %d of %d bytes", errShortBody, hr.n, size)
	}
	if err == nil {
		var st os.FileInfo
		if st, err = f.Stat(); err == nil {
			stored = st.Size()
			err = f.Sync()
		}
	}
	f.Close()
	if err != nil {
		os.Remove(tmp)
		if errors.Is(err, errBadAudio) || errors.Is(err, output.ErrNoFrame) {
			err = fmt.Errorf("%w: %v", errNotAudio, err)
		}
		c.log.Warn("alarm sound: upload failed", "name", name, "err", err)
		return nil, err
	}

	id := hex.EncodeToString(hr.h.Sum(nil)[:8])
	c.mu.Lock()
	old := c.uploads[id]
	c.mu.Unlock()
	if old != nil { // the same file is already there: that one is the sound
		os.Remove(tmp)
		c.log.Info("alarm sound: uploaded again, the stored one is kept", "name", name, "id", id)
		return old, nil
	}
	u := &soundUpload{id: id, name: uploadName(name, ext), role: role, size: hr.n, created: time.Now(), ext: ext, bytes: stored, tts: tts}
	if err := os.Rename(tmp, filepath.Join(c.dir, id+ext)); err != nil {
		os.Remove(tmp)
		return nil, err
	}
	if err := writeSidecar(c.dir, id, u.sidecar()); err != nil {
		os.Remove(filepath.Join(c.dir, id+ext))
		return nil, err
	}
	c.mu.Lock()
	c.uploads[id], c.uploading.reserved = u, 0 // counted by its size from here
	c.mu.Unlock()
	c.log.Info("alarm sound: stored", "name", u.name, "format", kind, "bytes", u.bytes, "of", hr.n,
		"took", time.Since(started).Round(time.Millisecond))
	return u, nil
}

// estimateSound is the most a sound will take once stored, and its
// extension. An MP3: its tag and five minutes of frames at its first
// frame's bitrate (output.MP3HeadSize; MP3Max when the head shows no
// frame), never more than the body itself. A WAV or FLAC becomes 24 kHz
// mono 16-bit FLAC: 48 kB of raw samples a second (the encoder compresses,
// never much expands), so the length its header states sets it, with a
// little slack; alarmCopyFLACEst when the head tells no length; never more
// than alarmCopyFLACEst either way.
func estimateSound(kind string, head []byte, size int64) (int64, string) {
	switch kind {
	case "mp3":
		est := int64(output.MP3Max)
		if n, ok := output.MP3HeadSize(head, alarmCopyLen); ok {
			est = n
		}
		return min(est, max(size, est)), ".mp3"
	case "wav":
		if info, err := output.TrackMeta(bytes.NewReader(head)); err == nil && info.Duration > 0 {
			return flacEstimate(info.Duration), ".flac"
		}
	case "flac":
		if dur, ok := output.FLACHeadDuration(head); ok {
			return flacEstimate(dur), ".flac"
		}
	}
	return alarmCopyFLACEst, ".flac"
}

// flacEstimate is the most the first alarmCopyLen of a track takes as 24 kHz
// mono 16-bit FLAC: raw samples plus a tenth and a header's worth of slack,
// at most alarmCopyFLACEst.
func flacEstimate(dur time.Duration) int64 {
	return min(alarmCopyFLACEst, int64(min(dur, alarmCopyLen).Seconds()*48_000*1.1)+64<<10)
}

// uploadName is the display name: the file's name without any path, control
// characters or edge whitespace, at most soundNameMax runes; the format
// stands in when nothing is left.
func uploadName(name, ext string) string {
	if name == "" {
		return "Sound" + ext
	}
	if i := strings.LastIndexAny(name, `/\`); i >= 0 {
		name = name[i+1:]
	}
	name = strings.Join(strings.Fields(strings.TrimSpace(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}
		return r
	}, name))), " ")
	if n := []rune(name); len(n) > soundNameMax {
		name = strings.TrimRight(string(n[:soundNameMax]), " .")
	}
	if name == "" {
		return "Sound" + ext
	}
	return name
}

// headPreview is the start of an unrecognised body for the error message.
func headPreview(head []byte) string {
	return fmt.Sprintf("%q", string(head[:min(len(head), 16)]))
}

func randomHex(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

// delete removes an uploaded sound (its file, then its sidecar); refused
// while an alarm rings with it or speaks it, or an audio profile uses it
// (errSoundInUse, the alarms' times and the profile's name), and for an id
// there is no sound for.
func (c *alarmCopies) delete(id string) error {
	if c == nil || !alarms.UploadID(id) {
		return errNoSuchSound
	}
	if err := c.load(); err != nil {
		return err
	}
	c.mu.Lock()
	u := c.uploads[id]
	if u == nil {
		c.mu.Unlock()
		return errNoSuchSound
	}
	times, profiles := c.usedByLocked(id)
	if len(times)+len(profiles) > 0 {
		c.mu.Unlock()
		return fmt.Errorf("%w: %s (give them another sound first)", errSoundInUse, usedByText(times, profiles))
	}
	delete(c.uploads, id)
	c.mu.Unlock()
	os.Remove(filepath.Join(c.dir, id+u.ext))
	os.Remove(filepath.Join(c.dir, id+".json")) // after the file: a sidecar alone goes at the next start
	c.log.Info("alarm sound: deleted", "name", u.name, "bytes", u.bytes)
	return nil
}

// setRole sets a sound's role (POST /api/sounds/{id}/role) and answers
// the list, like sounds. Only its sidecar is rewritten, and only when the
// role changes: the same role, stored or (an old sidecar) derived, writes
// nothing. Allowed while an alarm or a profile uses the sound: a role only
// sorts the lists in the web UI, nothing at ring time depends on it.
// Refused: a bad role, errNoSuchSound.
func (c *alarmCopies) setRole(id, role string) (map[string]any, error) {
	if _, err := soundRole(role); err != nil {
		return nil, err
	}
	if c == nil || !alarms.UploadID(id) {
		return nil, errNoSuchSound
	}
	if err := c.load(); err != nil {
		return nil, err
	}
	file, _ := c.uploadFile(id)
	seconds := soundSeconds(file) // for the derived role of a sidecar without one
	c.mu.Lock()
	u := c.uploads[id]
	if u == nil {
		c.mu.Unlock()
		return nil, errNoSuchSound
	}
	var err error
	if u.roleOf(seconds) != role {
		nu := *u
		nu.role = role
		if err = writeSidecar(c.dir, id, nu.sidecar()); err == nil { // under the lock: a delete can't slip in between
			c.uploads[id] = &nu
		}
	}
	c.mu.Unlock()
	if err != nil {
		return nil, err
	}
	return c.sounds(), nil
}

// usedByText names who uses a sound: the alarms' times and the profiles.
func usedByText(times, profiles []string) string {
	var parts []string
	if len(times) > 0 {
		parts = append(parts, "the alarms at "+strings.Join(times, ", "))
	}
	for _, p := range profiles {
		parts = append(parts, "the profile "+p)
	}
	return strings.Join(parts, " and ")
}

// uploadFile is the stored file of an uploaded sound; false without one.
func (c *alarmCopies) uploadFile(id string) (string, bool) {
	if c == nil || !alarms.UploadID(id) {
		return "", false
	}
	_ = c.load()
	c.mu.Lock()
	defer c.mu.Unlock()
	u := c.uploads[id]
	if u == nil {
		return "", false
	}
	return filepath.Join(c.dir, id+u.ext), true
}

// hasUpload: whether the sound with this id exists.
func (c *alarmCopies) hasUpload(id string) bool {
	_, ok := c.uploadFile(id)
	return ok
}

// sounds is the list for the web UI (GET /api/sounds): the uploads by name
// with the alarms that use them, and the budget (the same as the USB
// copies').
func (c *alarmCopies) sounds() map[string]any {
	out := []map[string]any{}
	st := map[string]any{"sounds": out, "bytes": map[string]int64{"used": 0, "max": alarmCopyBudget}}
	if c == nil {
		return st
	}
	if err := c.load(); err != nil {
		c.log.Warn("alarm music: copies not read", "err", err)
	}
	c.mu.Lock()
	us := make([]*soundUpload, 0, len(c.uploads))
	for _, u := range c.uploads {
		us = append(us, u)
	}
	used, budget := c.usedLocked(), c.budget
	by, byProfile := map[string][]string{}, map[string][]string{}
	for _, u := range us {
		by[u.id], byProfile[u.id] = c.usedByLocked(u.id)
	}
	c.mu.Unlock()
	sort.Slice(us, func(i, j int) bool {
		if strings.EqualFold(us[i].name, us[j].name) {
			return us[i].id < us[j].id
		}
		return strings.ToLower(us[i].name) < strings.ToLower(us[j].name)
	})
	for _, u := range us {
		sec := 0.0
		if p, ok := c.uploadFile(u.id); ok {
			sec = soundSeconds(p)
		}
		out = append(out, soundEntry(u, by[u.id], byProfile[u.id], sec))
	}
	st["sounds"], st["bytes"] = out, map[string]int64{"used": used, "max": budget}
	return st
}

// soundEntry is one sound as the API lists it: an uploaded file ("kind"
// "file") or a rendered text ("kind" "tts", with text, engine, voice and
// language); its role ("music" or "message": the stored one, else roleOf's
// guess); used_by the times of the alarms that ring or speak with it,
// used_by_profiles the names of the audio profiles that do.
func soundEntry(u *soundUpload, usedBy, usedByProfiles []string, seconds float64) map[string]any {
	if usedBy == nil {
		usedBy = []string{}
	}
	if usedByProfiles == nil {
		usedByProfiles = []string{}
	}
	e := map[string]any{
		"id": u.id, "sound": "upload:" + u.id, "name": u.name, "bytes": u.bytes,
		"seconds": seconds, "format": strings.TrimPrefix(u.ext, "."), "created": u.created.Format(time.RFC3339),
		"used_by": usedBy, "used_by_profiles": usedByProfiles, "kind": "file", "role": u.roleOf(seconds),
	}
	if u.tts != nil {
		e["kind"], e["text"], e["engine"], e["voice"], e["language"] = "tts", u.tts.text, u.tts.engine, u.tts.voice, u.tts.language
	}
	return e
}

// roleOf is the sound's role as the API lists it: the one stored with it
// (at upload, or set since) when there is one; else what a sidecar from
// before the role shows, which is not rewritten (flash): a rendered text is
// a message, so is a file shorter than roleShortSeconds (0, unknown:
// music), and a longer one is music.
func (u *soundUpload) roleOf(seconds float64) string {
	if u.role != "" {
		return u.role
	}
	if u.tts != nil || (seconds > 0 && seconds < roleShortSeconds) {
		return roleMessage
	}
	return roleMusic
}

// soundSeconds is a stored sound's length (from its header; 0 when it
// can't be read).
func soundSeconds(p string) float64 {
	f, err := os.Open(p)
	if err != nil {
		return 0
	}
	defer f.Close()
	info, err := output.TrackMeta(f)
	if err != nil || info.Duration <= 0 {
		return 0
	}
	return math.Round(info.Duration.Seconds()*10) / 10
}

// usedByLocked: who uses an uploaded sound: the times of the alarms that
// ring with it or speak it (c.list of the last sync) and the names of the
// audio profiles that do (c.mu held).
func (c *alarmCopies) usedByLocked(id string) (times, profiles []string) {
	sound := "upload:" + id
	for _, a := range c.list {
		if a.Sound == sound || a.Speech == sound {
			times = append(times, a.Time)
		}
	}
	for _, p := range c.profiles() {
		if p.Sound == sound || p.Speech == sound {
			profiles = append(profiles, p.Name)
		}
	}
	return times, profiles
}

// ---- preview ----

// previewSeconds is how long an uploaded sound's preview plays. Its fades:
// up from silence over previewFadeIn (a file that starts loud no longer
// jumps out of the speaker), and one still playing previewFadeOut before
// the limit goes down over that, so the stop at the limit is not heard. A
// new preview fades the old one out over previewFadeReplace instead of
// cutting it (the new one starts at once; the overlap is fine).
const (
	previewSeconds     = 8 * time.Second
	previewFadeIn      = 300 * time.Millisecond
	previewFadeOut     = time.Second
	previewFadeReplace = 150 * time.Millisecond
)

// previewVoice is a playing preview: its voice and the gain stage around
// its source (the fades); d.preview holds the current one.
type previewVoice struct {
	v     *output.Voice
	stage *gainStage
}

// previewUpload plays an uploaded sound once, for at most previewSeconds
// (the alarm editor's preview, like previewSound for the timer sounds): in
// the alert group, so it is no ringing alarm, and a new preview replaces it.
func (d *daemon) previewUpload(id string) error {
	if d.alarms == nil {
		return errNoSuchSound
	}
	file, ok := d.alarms.copies.uploadFile(id)
	if !ok {
		return fmt.Errorf("%w: upload:%s", errNoSuchSound, id)
	}
	return d.previewFile("upload:"+id, func() (*os.File, error) { return os.Open(file) })
}

// previewUSB plays the start of a song on the USB drive the same way (the
// alarm editor's preview of a "usb:" sound); OpenAudio keeps it on the drive.
func (d *daemon) previewUSB(path string) error {
	return d.previewFile("usb:"+path, func() (*os.File, error) { return d.usbMusicOpen(path) })
}

// previewFile plays a file once, up to previewSeconds, through a gain stage
// that fades it in and out (previewSeconds): a short spoken clip must not
// loop (a 3 s message was heard two and a half times in the 8 s), so it
// ends with itself; a longer one goes down over the last previewFadeOut and
// its voice ends at the limit. A preview still playing is faded out over
// previewFadeReplace, not cut off.
func (d *daemon) previewFile(sound string, open func() (*os.File, error)) error {
	d.mu.Lock()
	old := d.preview
	d.mu.Unlock()
	d.fadeOutPreview(old)
	f, err := open()
	if err != nil {
		return err
	}
	buf := output.NewBuffer(speechBuffer)
	go func() {
		output.Decode(f, buf) // always closes buf: the voice ends with the file
		f.Close()
	}()
	stage := &gainStage{src: buf} // at 0 until set moves it: the fade-in starts from silence
	stage.set(1, previewFadeIn)
	p := &previewVoice{v: d.out.Play(stage, 1, "alert"), stage: stage}
	d.mu.Lock()
	d.preview = p
	d.mu.Unlock()
	go func() {
		// a long file: down over the last previewFadeOut, then the voice ends
		// once the gain is at 0; a short one ended with itself before
		select {
		case <-p.v.Done():
		case <-time.After(previewSeconds - previewFadeOut):
			p.stage.set(0, previewFadeOut)
			select {
			case <-p.v.Done():
			case <-time.After(previewFadeOut):
				d.out.Stop(p.v)
			}
		}
		buf.Abort() // lets the decoder go if the voice was cut off
		d.mu.Lock()
		if d.preview == p {
			d.preview = nil
		}
		d.mu.Unlock()
	}()
	d.log.Info("alarm sound preview", "sound", sound)
	return nil
}

// fadeOutPreview ends a playing preview with a short fade, for the one that
// takes its place; nothing for none, or one that ended already.
func (d *daemon) fadeOutPreview(p *previewVoice) {
	if p == nil {
		return
	}
	select {
	case <-p.v.Done():
		return
	default:
	}
	p.stage.set(0, previewFadeReplace)
	time.AfterFunc(previewFadeReplace, func() { d.out.Stop(p.v) })
}

// hashReader hashes whatever is read through it (the id) and counts it.
type hashReader struct {
	r io.Reader
	h hash.Hash
	n int64
}

func (h *hashReader) Read(p []byte) (int, error) {
	n, err := h.r.Read(p)
	h.h.Write(p[:n])
	h.n += int64(n)
	return n, err
}

// errReader keeps the first error other than EOF from what it reads.
type errReader struct {
	r   io.Reader
	err error
}

func (e *errReader) Read(p []byte) (int, error) {
	n, err := e.r.Read(p)
	if err != nil && err != io.EOF && e.err == nil {
		e.err = err
	}
	return n, err
}
