package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/mewkiz/flac"

	"lenovo-satellite/internal/alarms"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/output"
	"lenovo-satellite/internal/web"
)

// uploadBytes uploads data as a file called name (its size known, as a
// browser's request is) and returns the entry; nil on a refusal with the
// error. No role asked for (music).
func uploadBytes(t *testing.T, c *alarmCopies, name string, data []byte) (map[string]any, error) {
	t.Helper()
	return c.upload(name, "", bytes.NewReader(data), int64(len(data)))
}

func mustUpload(t *testing.T, c *alarmCopies, name string, data []byte) map[string]any {
	t.Helper()
	m, err := uploadBytes(t, c, name, data)
	if err != nil {
		t.Fatalf("upload %s: %v", name, err)
	}
	return m
}

// uploadRole is uploadBytes with a role asked for (?role=).
func uploadRole(c *alarmCopies, name, role string, data []byte) (map[string]any, error) {
	return c.upload(name, role, bytes.NewReader(data), int64(len(data)))
}

func entryID(m map[string]any) string { return m["id"].(string) }

func soundIDs(st map[string]any) []string {
	var ids []string
	for _, e := range st["sounds"].([]map[string]any) {
		ids = append(ids, e["id"].(string))
	}
	return ids
}

// longMP3 is the 3 s test file's frames repeated to about six minutes (the
// same CBR 128 kbit/s frames, no tag).
func longMP3(t *testing.T, copies int) []byte {
	t.Helper()
	mp3 := mustRead(filepath.Join("..", "..", "internal", "output", "testdata", "tone44s2.mp3"))
	tag := 10 + int(synchsafe(mp3[6:10]))
	var out []byte
	for range copies {
		out = append(out, mp3[tag:]...)
	}
	return out
}

// An MP3 is kept as it is, a FLAC or WAV becomes a mono 24 kHz FLAC; each
// under its id with a sidecar, listed with its name, counted in the budget.
// The same file again is the same sound: nothing is stored twice.
func TestSoundUpload(t *testing.T) {
	c := newTestCopies(t, newFakeDrive(t))
	mp3 := mustRead(filepath.Join("..", "..", "internal", "output", "testdata", "tone44s2.mp3"))
	fl := mustRead(filepath.Join("..", "..", "internal", "output", "testdata", "tone44s2.flac"))
	wav := wavTone(44100, 440, 2, 0.5)

	m := mustUpload(t, c, "../../etc/Wake Up.mp3", mp3)
	id := entryID(m)
	if !alarms.UploadID(id) || m["sound"] != "upload:"+id || m["name"] != "Wake Up.mp3" || m["format"] != "mp3" {
		t.Errorf("mp3 entry: %v", m)
	}
	if m["bytes"].(int64) != int64(len(mp3)) || m["seconds"].(float64) < 2.9 || m["seconds"].(float64) > 3.1 {
		t.Errorf("mp3 bytes/seconds: %v", m)
	}
	if used := m["used_by"].([]string); len(used) != 0 {
		t.Errorf("used_by: %v", used)
	}
	if _, err := time.Parse(time.RFC3339, m["created"].(string)); err != nil {
		t.Errorf("created: %v", m["created"])
	}
	p, ok := c.uploadFile(id)
	if !ok || filepath.Ext(p) != ".mp3" {
		t.Fatalf("mp3 file: %q %v", p, ok)
	}
	if got := mustRead(p); !bytes.Equal(got, mp3) {
		t.Errorf("the MP3 is not kept as it is (%d vs %d bytes)", len(got), len(mp3))
	}
	var s sidecar
	if err := readJSON(filepath.Join(c.dir, id+".json"), &s); err != nil || !s.upload() || s.Name != "Wake Up.mp3" || s.Size != int64(len(mp3)) || s.Bytes != int64(len(mp3)) {
		t.Errorf("mp3 sidecar: %+v %v", s, err)
	}

	// a long display name, with a path and control characters, is cut to size
	mf := mustUpload(t, c, "C:\\Music\\"+strings.Repeat("ö", 80)+"\x01\x02 .flac", fl)
	if n := []rune(mf["name"].(string)); len(n) != soundNameMax || strings.ContainsRune(mf["name"].(string), 1) || strings.Contains(mf["name"].(string), "\\") {
		t.Errorf("flac name %q", mf["name"])
	}
	mw := mustUpload(t, c, "", wav)
	if mw["name"] != "Sound.flac" {
		t.Errorf("a nameless upload: %q", mw["name"])
	}
	for _, m := range []map[string]any{mf, mw} {
		p, ok := c.uploadFile(entryID(m))
		if !ok || filepath.Ext(p) != ".flac" || m["format"] != "flac" {
			t.Fatalf("file: %q %v %v", p, ok, m)
		}
		st, err := flac.Open(p)
		if err != nil {
			t.Fatalf("%v", err)
		}
		st.Close()
		if st.Info.SampleRate != 24000 || st.Info.NChannels != 1 {
			t.Errorf("STREAMINFO %+v", st.Info)
		}
		if m["seconds"].(float64) < 0.9 || m["seconds"].(float64) > 2.1 {
			t.Errorf("seconds: %v", m)
		}
	}
	if n := len(dirFiles(t, c.dir)); n != 6 { // three sounds, three sidecars, no .tmp
		t.Fatalf("the directory holds %v", dirFiles(t, c.dir))
	}
	// the budget (one for the copies and the uploads) counts them
	var used int64
	for _, m := range []map[string]any{m, mf, mw} {
		used += m["bytes"].(int64)
	}
	if st := c.status(); st["used"].(int64) != used || st["max"].(int64) != alarmCopyBudget {
		t.Errorf("budget: used %d, max %v, want %d", st["used"], st["max"], used)
	}
	if st := c.sounds(); st["bytes"].(map[string]int64)["used"] != used {
		t.Errorf("sounds budget: %v", st["bytes"])
	}
	// the same file again: the same sound, nothing new, the first name kept
	again := mustUpload(t, c, "Other name.mp3", mp3)
	if entryID(again) != id || again["name"] != "Wake Up.mp3" {
		t.Errorf("the same file again: %v", again)
	}
	if n := len(dirFiles(t, c.dir)); n != 6 {
		t.Fatalf("the directory holds %v after the same file again", dirFiles(t, c.dir))
	}
	if st := c.sounds(); len(soundIDs(st)) != 3 {
		t.Errorf("list: %v", st)
	}
	// sorted by name
	names := []string{}
	for _, e := range c.sounds()["sounds"].([]map[string]any) {
		names = append(names, e["name"].(string))
	}
	if names[0] != "Sound.flac" || names[1] != "Wake Up.mp3" || len(names) != 3 {
		t.Errorf("order: %v", names)
	}
}

// An MP3 longer than five minutes is cut at a frame boundary: the stored
// file is the tag and the frames up to five minutes (and a frame), plays,
// and reports its length; the id is of what was read.
func TestSoundUploadCut(t *testing.T) {
	c := newTestCopies(t, newFakeDrive(t))
	in := longMP3(t, 120) // about six minutes
	m := mustUpload(t, c, "six minutes.mp3", in)
	p, _ := c.uploadFile(entryID(m))
	out := mustRead(p)
	if n := int64(len(out)); n >= int64(len(in)) || n > 5*60*128_000/8+2*1024 {
		t.Errorf("stored %d bytes of %d: not cut at five minutes", n, len(in))
	}
	if _, _, err := output.CutMP3(io.Discard, bytes.NewReader(out), alarmCopyLen); err != nil {
		t.Errorf("the stored file is not an MP3: %v", err)
	}
	if secs := m["seconds"].(float64); secs > 301 { // the first frame's Xing header still says three seconds: what a player shows too
		t.Errorf("seconds: %v", m)
	}
	// the player plays it: three seconds of it come out of the decoder
	b := output.NewBuffer(1)
	done := make(chan error, 1)
	f, _ := os.Open(p)
	go func() { done <- output.Decode(f, b) }()
	var got int
	buf := make([]float32, 960)
	for deadline := time.Now().Add(10 * time.Second); got < 3*output.Rate*output.Channels && time.Now().Before(deadline); {
		n, ok := b.Read(buf)
		if !ok {
			break
		}
		got += n
		if n == 0 {
			time.Sleep(5 * time.Millisecond)
		}
	}
	b.Abort()
	<-done
	f.Close()
	if got < 3*output.Rate*output.Channels {
		t.Errorf("only %d samples decoded", got)
	}
	if m["bytes"].(int64) != int64(len(out)) {
		t.Errorf("bytes: %v", m)
	}
}

// Refusals: not audio (415), a body that fails mid-way (nothing stays), the
// budget (413, naming the room; nothing written), and one upload at a time
// (409).
func TestSoundUploadRefusals(t *testing.T) {
	c := newTestCopies(t, newFakeDrive(t))
	for name, data := range map[string][]byte{
		"text.mp3":  []byte("this is not music, not at all"),
		"fake.flac": append([]byte("fLaC"), bytes.Repeat([]byte{7}, 3000)...),
		"fake.wav":  append([]byte("RIFF\x10\x00\x00\x00WAVEfmt "), bytes.Repeat([]byte{0}, 100)...),
		"short.mp3": []byte("ID3\x03\x00\x00\x00\x00\x00\x00\x00"),
	} {
		if _, err := uploadBytes(t, c, name, data); !errors.Is(err, errNotAudio) {
			t.Errorf("%s: %v, want not audio", name, err)
		}
	}
	// the body fails mid-way: that error, and nothing on the flash
	mp3 := mustRead(filepath.Join("..", "..", "internal", "output", "testdata", "tone44s2.mp3"))
	cut := errors.New("the browser went")
	body := io.MultiReader(bytes.NewReader(mp3[:len(mp3)/2]), errOnly{err: cut})
	if _, err := c.upload("half.mp3", "", body, -1); !errors.Is(err, cut) {
		t.Errorf("a body that fails mid-way: %v", err)
	}
	if n := len(dirFiles(t, c.dir)); n != 0 {
		t.Fatalf("the failed upload left %v", dirFiles(t, c.dir))
	}
	// a body shorter than its Content-Length
	if _, err := c.upload("short.mp3", "", bytes.NewReader(mp3[:1000]), int64(len(mp3))); err == nil || !strings.Contains(err.Error(), "early") {
		t.Errorf("a short body: %v", err)
	}
	if n := len(dirFiles(t, c.dir)); n != 0 {
		t.Fatalf("the short upload left %v", dirFiles(t, c.dir))
	}
	// the budget: a 30 s WAV needs about 1.6 MB of FLAC, more than the 1 MB
	// left; named, and nothing written
	c.budget = 1 << 20
	_, err := uploadBytes(t, c, "thirty.wav", wavTone(48000, 440, 30, 0.5))
	if !errors.Is(err, errTooBig) || !strings.Contains(err.Error(), "needs about 2 MB and 1 MB of the 1 MB budget") {
		t.Errorf("budget: %v", err)
	}
	if n := len(dirFiles(t, c.dir)); n != 0 {
		t.Fatalf("the refused upload left %v", dirFiles(t, c.dir))
	}
	if c.status()["used"].(int64) != 0 {
		t.Errorf("the refused upload still holds budget: %v", c.status())
	}
	// the hard cap while writing: a VBR file's first frame (32 kbit/s)
	// underestimates it, the rest is 320 kbit/s; past the budget the write
	// stops and nothing stays
	in := append(mp3Frames(32, 1), mp3Frames(320, 2000)...)
	c.budget = 1_500_000 // 1.5 MB: over the estimate (about 1.2 MB), under the file (about 2 MB)
	if est, _ := estimateSound("mp3", in, int64(len(in))); est > c.budget {
		t.Fatalf("the estimate %d is not under the budget %d", est, c.budget)
	}
	if _, err := uploadBytes(t, c, "vbr.mp3", in); !errors.Is(err, errTooBig) {
		t.Errorf("the hard cap: %v", err)
	}
	if n := len(dirFiles(t, c.dir)); n != 0 {
		t.Fatalf("the capped upload left %v", dirFiles(t, c.dir))
	}
	if c.status()["used"].(int64) != 0 {
		t.Errorf("the capped upload still holds budget: %v", c.status())
	}
	// room again: it goes through
	c.budget = alarmCopyBudget
	mustUpload(t, c, "tone.flac", mustRead(filepath.Join("..", "..", "internal", "output", "testdata", "tone44s2.flac")))
	// one at a time: the first blocks on its body, the second is busy
	release := make(chan struct{})
	gate := &gateReader{ch: release}
	first := make(chan error, 1)
	go func() {
		_, err := c.upload("slow.mp3", "", io.MultiReader(bytes.NewReader(mp3), gate), -1)
		first <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for gate.waiting() == false && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	if !gate.waiting() {
		t.Fatal("the first upload never reached its body's end")
	}
	if _, err := uploadBytes(t, c, "second.mp3", mp3); !errors.Is(err, errUploadBusy) {
		t.Errorf("a second upload: %v, want busy", err)
	}
	close(release)
	if err := <-first; err != nil {
		t.Fatalf("the first upload: %v", err)
	}
	mustUpload(t, c, "second.mp3", mp3) // the engine is free again
	if n := len(dirFiles(t, c.dir)); n != 4 {
		t.Fatalf("the directory holds %v", dirFiles(t, c.dir))
	}
}

// mp3Frames is n Layer III frames of zeros at bitrate kbit/s (MPEG-1,
// 44.1 kHz, stereo): valid headers for the cutter, no audio to a decoder.
func mp3Frames(kbit, n int) []byte {
	bi := byte(slices.Index([]int{0, 32, 40, 48, 56, 64, 80, 96, 112, 128, 160, 192, 224, 256, 320}, kbit))
	frame := make([]byte, 144*kbit*1000/44100)
	frame[0], frame[1], frame[2] = 0xFF, 0xFB, bi<<4
	out := make([]byte, 0, n*len(frame))
	for range n {
		out = append(out, frame...)
	}
	return out
}

// errOnly is a reader that fails at once.
type errOnly struct{ err error }

func (e errOnly) Read([]byte) (int, error) { return 0, e.err }

// gateReader gives nothing until ch closes, then the end of the file.
type gateReader struct {
	ch   chan struct{}
	seen atomic.Bool
}

func (g *gateReader) Read([]byte) (int, error) {
	g.seen.Store(true)
	<-g.ch
	return 0, io.EOF
}

func (g *gateReader) waiting() bool { return g.seen.Load() }

// Deleting: the file and its sidecar go, the budget is free again, an
// unknown id is no such sound; refused while an alarm uses it (naming the
// times), allowed once that alarm changed.
func TestSoundDeleteAndUse(t *testing.T) {
	c := newTestCopies(t, newFakeDrive(t))
	mp3 := mustRead(filepath.Join("..", "..", "internal", "output", "testdata", "tone44s2.mp3"))
	m := mustUpload(t, c, "wake.mp3", mp3)
	id := entryID(m)
	other := mustUpload(t, c, "other.mp3", wavTone(48000, 440, 1, 0.5))
	// two alarms use it
	c.sync(alarms.List{
		{ID: "a", Time: "07:00", On: true, Sound: "upload:" + id},
		{ID: "b", Time: "08:30", On: false, Sound: "upload:" + id},
		{ID: "c", Time: "09:00", On: true},
	})
	st := c.sounds()
	by := map[string][]string{}
	for _, e := range st["sounds"].([]map[string]any) {
		by[e["name"].(string)] = e["used_by"].([]string)
	}
	if len(by) != 2 || strings.Join(by["wake.mp3"], ",") != "07:00,08:30" || len(by["other.mp3"]) != 0 {
		t.Errorf("used_by: %v", by)
	}
	err := c.delete(id)
	if !errors.Is(err, errSoundInUse) || !strings.Contains(err.Error(), "07:00, 08:30") {
		t.Errorf("delete in use: %v", err)
	}
	if _, ok := c.uploadFile(id); !ok {
		t.Error("the refused delete removed the file")
	}
	if err := c.delete("0123456789abcdef"); !errors.Is(err, errNoSuchSound) {
		t.Errorf("unknown id: %v", err)
	}
	if err := c.delete("nothex"); !errors.Is(err, errNoSuchSound) {
		t.Errorf("bad id: %v", err)
	}
	// the alarms change: it goes
	c.sync(alarms.List{{ID: "c", Time: "09:00", On: true, Sound: "upload:" + entryID(other)}})
	if err := c.delete(id); err != nil {
		t.Fatalf("delete: %v", err)
	}
	if _, ok := c.uploadFile(id); ok {
		t.Error("still served after the delete")
	}
	for _, n := range dirFiles(t, c.dir) {
		if strings.HasPrefix(n, id) {
			t.Errorf("a file of the deleted sound is left: %s", n)
		}
	}
	if st := c.sounds(); len(soundIDs(st)) != 1 || st["bytes"].(map[string]int64)["used"] != other["bytes"].(int64) {
		t.Errorf("after the delete: %v", st)
	}
	// the status for the alarm page counts the same budget
	if st := c.status(); st["used"].(int64) != other["bytes"].(int64) {
		t.Errorf("status after the delete: %v", st)
	}
}

// A sound's role: asked for at upload (?role=), music otherwise, stored in
// the sidecar and in every entry; a bad role is refused, naming it, before
// the body is read or anything is written. The same file again keeps the
// stored sound's role, like its name.
func TestSoundUploadRole(t *testing.T) {
	c := newTestCopies(t, newFakeDrive(t))
	mp3 := mustRead(filepath.Join("..", "..", "internal", "output", "testdata", "tone44s2.mp3"))
	// none asked for: music, and stored as that
	m := mustUpload(t, c, "wake.mp3", mp3)
	if m["role"] != "music" {
		t.Errorf("the default role: %v", m)
	}
	var s sidecar
	if err := readJSON(filepath.Join(c.dir, entryID(m)+".json"), &s); err != nil || s.Role != "music" {
		t.Errorf("sidecar: %+v %v", s, err)
	}
	// asked for: message
	mm, err := uploadRole(c, "clip.wav", "message", wavTone(48000, 440, 1, 0.5))
	if err != nil {
		t.Fatal(err)
	}
	if mm["role"] != "message" || entryByID(t, c.sounds(), entryID(mm))["role"] != "message" {
		t.Errorf("a message: %v", mm)
	}
	if err := readJSON(filepath.Join(c.dir, entryID(mm)+".json"), &s); err != nil || s.Role != "message" {
		t.Errorf("sidecar: %+v %v", s, err)
	}
	// the same file again with another role: the stored sound, as it is
	again, err := uploadRole(c, "wake.mp3", "message", mp3)
	if err != nil || entryID(again) != entryID(m) || again["role"] != "music" {
		t.Errorf("the same file again: %v %v", again, err)
	}
	// a bad role: refused before the body is read (a read would fail
	// otherwise), nothing stored
	for _, role := range []string{"tune", "Music", "messages", " "} {
		if _, err := c.upload("x.mp3", role, errOnly{err: errors.New("the body was read")}, -1); err == nil || !strings.Contains(err.Error(), `role "`+role+`": want music or message`) {
			t.Errorf("role %q: %v", role, err)
		}
	}
	if st := c.sounds(); len(soundIDs(st)) != 2 || st["bytes"].(map[string]int64)["used"] != m["bytes"].(int64)+mm["bytes"].(int64) {
		t.Errorf("list: %v", st)
	}
}

// A role change (POST /api/sounds/{id}/role): the sidecar alone is
// rewritten and the list tells it; the same role again writes nothing;
// allowed while an alarm and a profile use the sound; a bad role, an
// unknown or a malformed id are refused with nothing written (404 through
// the API). The stored role survives a restart.
func TestSoundSetRole(t *testing.T) {
	c := newTestCopies(t, newFakeDrive(t))
	m := mustUpload(t, c, "thirty.wav", wavTone(48000, 440, 30, 0.5)) // 30 s of FLAC
	id := entryID(m)
	c.sync(alarms.List{{ID: "a", Time: "07:00", On: true, Sound: "upload:" + id}})
	// music -> message: the sidecar alone, the file untouched
	file := filepath.Join(c.dir, id+".flac")
	fbefore := mustStat(t, file)
	st, err := c.setRole(id, "message")
	if err != nil {
		t.Fatalf("setRole: %v", err)
	}
	if e := entryByID(t, st, id); e["role"] != "message" || strings.Join(e["used_by"].([]string), ",") != "07:00" || len(soundIDs(st)) != 1 {
		t.Errorf("the list after the change: %v", e)
	}
	var s sidecar
	if err := readJSON(filepath.Join(c.dir, id+".json"), &s); err != nil || s.Role != "message" || s.Name != "thirty.wav" || !s.upload() {
		t.Errorf("sidecar: %+v %v", s, err)
	}
	if fafter := mustStat(t, file); !fafter.ModTime().Equal(fbefore.ModTime()) || fafter.Size() != fbefore.Size() {
		t.Error("the sound's file was rewritten")
	}
	// the same role again: nothing written
	before := mtimes(t, c.dir)
	time.Sleep(10 * time.Millisecond)
	if st, err = c.setRole(id, "message"); err != nil || entryByID(t, st, id)["role"] != "message" {
		t.Errorf("the same role: %v %v", st, err)
	}
	if after := mtimes(t, c.dir); !equalMtimes(before, after) {
		t.Errorf("the same role rewrote a file: %v -> %v", before, after)
	}
	// back to music, and it survives a restart
	if _, err := c.setRole(id, "music"); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	c2 := newAlarmCopies(c.dir, log, nil)
	c2.sync(alarms.List{})
	if e := entryByID(t, c2.sounds(), id); e["role"] != "music" || e["name"] != "thirty.wav" {
		t.Errorf("after a restart: %v", e)
	}
	// a profile uses it: still allowed, and the list says who uses it
	c2.profileList = func() []config.AlarmProfile {
		return []config.AlarmProfile{{Name: "Morning", Sound: "upload:" + id}}
	}
	if st, err = c2.setRole(id, "message"); err != nil {
		t.Fatalf("in use by a profile: %v", err)
	}
	if e := entryByID(t, st, id); e["role"] != "message" || len(e["used_by_profiles"].([]string)) != 1 {
		t.Errorf("after the change: %v", e)
	}
	// refused, nothing written: a bad role, an unknown or a malformed id
	before = mtimes(t, c.dir)
	time.Sleep(10 * time.Millisecond)
	for _, role := range []string{"tune", "", "Music"} {
		if _, err := c2.setRole(id, role); err == nil || !strings.Contains(err.Error(), `role "`+role+`": want music or message`) {
			t.Errorf("role %q: %v", role, err)
		}
	}
	for _, bad := range []string{"0123456789abcdef", "nothex"} {
		if _, err := c2.setRole(bad, "music"); !errors.Is(err, errNoSuchSound) {
			t.Errorf("id %q: %v, want no such sound", bad, err)
		}
	}
	if after := mtimes(t, c.dir); !equalMtimes(before, after) {
		t.Errorf("a refused change wrote a file: %v -> %v", before, after)
	}
	if e := entryByID(t, c2.sounds(), id); e["role"] != "message" {
		t.Errorf("the role changed on a refusal: %v", e)
	}
	// through the API's backend: 404 for an unknown id, a plain error (400)
	// for a bad role
	ac := testAlarmCtl(t, nil)
	ac.copies = c2
	b := &webBackend{d: ac.d}
	var se *web.StatusError
	if _, err := b.SoundRole("0123456789abcdef", "music"); !errors.As(err, &se) || se.Code != http.StatusNotFound {
		t.Errorf("unknown id through the API: %v", err)
	}
	if _, err := b.SoundRole(id, "tune"); err == nil || errors.As(err, &se) {
		t.Errorf("bad role through the API: %v, want a plain error", err)
	}
	if _, err := b.SoundRole(id, "music"); err != nil {
		t.Errorf("set through the API: %v", err)
	}
}

// A sidecar from before the role has none, and is left as it is (flash):
// the role is derived when it is read. A rendered text is a message, so is
// a file shorter than 20 s; a longer one, and one whose length can't be
// read, is music. A role set once is stored and wins from then on.
func TestSoundRoleGuess(t *testing.T) {
	dir := filepath.Join(t.TempDir(), alarmCopyDir)
	mp3 := mustRead(filepath.Join("..", "..", "internal", "output", "testdata", "tone44s2.mp3"))
	write := func(p string, b []byte) {
		t.Helper()
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	// as an older clockd stored them: no "role" in the sidecar
	old := func(id, ext string, data []byte, s sidecar) {
		t.Helper()
		s.Size, s.Bytes, s.Created = int64(len(data)), int64(len(data)), time.Now().Unix()
		b, _ := json.Marshal(s)
		write(filepath.Join(dir, id+ext), data)
		write(filepath.Join(dir, id+".json"), b)
	}
	const short, long, unread, clip = "0000000000000001", "0000000000000002", "0000000000000003", "0000000000000004"
	// the line: at 20 s and without a length it is music
	for seconds, want := range map[float64]string{19.9: "message", 20: "music", 0: "music"} {
		if got := (&soundUpload{}).roleOf(seconds); got != want {
			t.Errorf("a file of %v s: %s, want %s", seconds, got, want)
		}
	}
	// a long file as the store makes it (30 s; an MP3 of repeated frames
	// keeps its first frame's Xing header, which says three seconds)
	scratch := newTestCopies(t, newFakeDrive(t))
	lm := mustUpload(t, scratch, "thirty.wav", wavTone(48000, 440, 30, 0.5))
	old(short, ".mp3", mp3, sidecar{Name: "short.mp3"}) // 3 s
	old(long, ".flac", mustRead(filepath.Join(scratch.dir, entryID(lm)+".flac")), sidecar{Name: "thirty.flac"})
	old(unread, ".mp3", []byte("not audio, so no length"), sidecar{Name: "odd.mp3"}) // 0
	old(clip, ".mp3", mp3, sidecar{Name: "Good morning", Kind: "tts", Text: "Good morning", Engine: "tts.piper"})
	before := mtimes(t, dir)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	c := newAlarmCopies(dir, log, nil)
	c.sync(alarms.List{})
	st := c.sounds()
	for id, want := range map[string]string{short: "message", long: "music", unread: "music", clip: "message"} {
		e := entryByID(t, st, id)
		kind := "file"
		if id == clip {
			kind = "tts"
		}
		if e["role"] != want || e["kind"] != kind {
			t.Errorf("%s: %v, want %s", id, e, want)
		}
	}
	// reading wrote nothing
	if after := mtimes(t, dir); !equalMtimes(before, after) {
		t.Errorf("reading old sidecars rewrote them: %v -> %v", before, after)
	}
	// one set: stored (the sidecar rewritten once), and it wins after a restart;
	// the others stay as they were
	if _, err := c.setRole(short, "music"); err != nil {
		t.Fatal(err)
	}
	var s sidecar
	if err := readJSON(filepath.Join(dir, short+".json"), &s); err != nil || s.Role != "music" || s.Name != "short.mp3" {
		t.Errorf("sidecar: %+v %v", s, err)
	}
	if b, _ := os.ReadFile(filepath.Join(dir, long+".json")); bytes.Contains(b, []byte(`"role"`)) {
		t.Errorf("an old sidecar gained a role: %s", b)
	}
	c2 := newAlarmCopies(dir, log, nil)
	c2.sync(alarms.List{})
	st = c2.sounds()
	for id, want := range map[string]string{short: "music", long: "music", unread: "music", clip: "message"} {
		if e := entryByID(t, st, id); e["role"] != want {
			t.Errorf("%s after a restart: %v, want %s", id, e, want)
		}
	}
	// the same as the derived role (the clip is a message already): no write
	before = mtimes(t, dir)
	time.Sleep(10 * time.Millisecond)
	if _, err := c2.setRole(clip, "message"); err != nil {
		t.Fatal(err)
	}
	if after := mtimes(t, dir); !equalMtimes(before, after) {
		t.Errorf("the derived role, set again, rewrote a file: %v -> %v", before, after)
	}
	// a different one: stored
	if _, err := c2.setRole(clip, "music"); err != nil {
		t.Fatal(err)
	}
	if e := entryByID(t, c2.sounds(), clip); e["role"] != "music" || e["kind"] != "tts" {
		t.Errorf("the clip as music: %v", e)
	}
}

// The cleanup that removes USB copies no alarm uses leaves uploads alone;
// a restart finds the uploads by their sidecars and clears a crash's
// leftovers.
func TestSoundUploadsSurviveCleanupAndRestart(t *testing.T) {
	drive := newFakeDrive(t)
	c := newTestCopies(t, drive)
	mp3 := mustRead(filepath.Join("..", "..", "internal", "output", "testdata", "tone44s2.mp3"))
	up := mustUpload(t, c, "wake.mp3", mp3)
	c.sync(usbList("usb:/a.mp3", "usb:/b.flac"))
	waitState(t, c, "usb:/a.mp3", copyReady)
	waitState(t, c, "usb:/b.flac", copyReady)
	// the USB alarms go: their copies go, the upload stays (and its budget)
	c.sync(alarms.List{})
	if n := len(dirFiles(t, c.dir)); n != 2 {
		t.Fatalf("after the cleanup: %v", dirFiles(t, c.dir))
	}
	if _, ok := c.uploadFile(entryID(up)); !ok {
		t.Error("the cleanup removed the upload")
	}
	if st := c.status(); st["used"].(int64) != up["bytes"].(int64) {
		t.Errorf("budget after the cleanup: %v", st)
	}
	// what a crash leaves
	os.WriteFile(filepath.Join(c.dir, "upload-abc.tmp"), []byte("half a sound"), 0o600)
	os.WriteFile(filepath.Join(c.dir, "deadbeefdeadbeef.mp3"), []byte("no sidecar"), 0o600)
	os.WriteFile(filepath.Join(c.dir, "0badf00d0badf00d.json"), []byte(`{"name":"gone","size":1,"bytes":1,"created":1}`), 0o600)
	// clockd starts again
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	c2 := newAlarmCopies(c.dir, log, drive.open)
	c2.sync(alarms.List{})
	st := c2.sounds()
	if len(soundIDs(st)) != 1 || soundIDs(st)[0] != entryID(up) || st["bytes"].(map[string]int64)["used"] != up["bytes"].(int64) {
		t.Errorf("after the restart: %v", st)
	}
	if e := st["sounds"].([]map[string]any)[0]; e["name"] != "wake.mp3" || e["bytes"] != up["bytes"] {
		t.Errorf("the entry after the restart: %v", e)
	}
	for _, n := range dirFiles(t, c.dir) {
		if n != entryID(up)+".mp3" && n != entryID(up)+".json" {
			t.Errorf("a leftover survived: %s", n)
		}
	}
	// a sound that lost its sidecar is not trusted
	os.Remove(filepath.Join(c.dir, entryID(up)+".json"))
	c3 := newAlarmCopies(c.dir, log, drive.open)
	c3.sync(alarms.List{})
	if _, ok := c3.uploadFile(entryID(up)); ok || len(soundIDs(c3.sounds())) != 0 {
		t.Error("an upload without its sidecar is served")
	}
	if n := len(dirFiles(t, c.dir)); n != 0 {
		t.Errorf("the directory holds %v", dirFiles(t, c.dir))
	}
}

// The ring chain: an alarm with an uploaded sound rings it (the file on the
// clock, no drive involved) and the built-in tune when the file is gone.
func TestAlarmRingUpload(t *testing.T) {
	var logs syncBuffer
	log := slog.New(slog.NewTextHandler(&logs, nil))
	cfg, err := config.Load(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	d := &daemon{log: log, cfg: cfg, face: &face{}, out: output.New(log), fw: &firmware{}}
	state := filepath.Join(t.TempDir(), "state")
	c := newAlarmCopies(filepath.Join(state, alarmCopyDir), log, nil)
	d.alarms = &alarmCtl{d: d, path: filepath.Join(state, "alarms.json"), copies: c}
	expect := func(from string) {
		t.Helper()
		logs.reset()
		d.ring("upload:0123456789abcdef", "id", 0, 100)
		if line, ringing := logs.last("alarm:"), d.ringingAlarm(); ringing != "id" || !strings.Contains(line, from) {
			t.Errorf("wanted %q: ringing %q, log %q", from, ringing, line)
		}
		d.stopRinging()
	}
	expect("built-in sound") // no such sound
	m := mustUpload(t, c, "wake.mp3", mustRead(filepath.Join("..", "..", "internal", "output", "testdata", "tone44s2.mp3")))
	id := entryID(m)
	d.ring("upload:"+id, "id", 0, 100)
	if line, ringing := logs.last("alarm: music"), d.ringingAlarm(); ringing != "id" || !strings.Contains(line, "uploaded sound") || !strings.Contains(line, id) {
		t.Errorf("the upload: ringing %q, log %q", ringing, line)
	}
	d.stopRinging()
	// the preview plays it too (in the alert group: no ringing alarm)
	if err := d.previewUpload("0000000000000000"); err == nil {
		t.Error("a preview of nothing played")
	}
	if err := d.previewUpload(id); err != nil {
		t.Fatalf("preview: %v", err)
	}
	d.mu.Lock()
	playing := d.preview != nil
	d.mu.Unlock()
	if !playing || d.ringingAlarm() != "" {
		t.Errorf("preview playing %v, ringing %q", playing, d.ringingAlarm())
	}
	// played once: a clip shorter than the preview ends with itself (a 3 s
	// spoken message looped two and a half times in the 8 s before)
	d.mu.Lock()
	v := d.preview.v
	d.mu.Unlock()
	buf := make([]float32, output.Rate/100*output.Channels) // 10 ms
	mixed := 0
	for deadline := time.Now().Add(10 * time.Second); time.Now().Before(deadline); mixed++ {
		select {
		case <-v.Done():
			deadline = time.Time{}
			continue
		default:
		}
		d.out.Mix(buf)
		time.Sleep(time.Millisecond)
	}
	select {
	case <-v.Done():
	default:
		t.Fatal("the preview of a short clip did not end by itself")
	}
	if secs := float64(mixed) / 100; secs >= previewSeconds.Seconds()-1 {
		t.Errorf("the preview played %.1f s of a short clip: looped?", secs)
	}
	// the file is gone from the flash: the tune
	os.Remove(filepath.Join(c.dir, id+".mp3"))
	expect("built-in sound")
	// deleted by hand (the sidecar too): the tune
	os.Remove(filepath.Join(c.dir, id+".json"))
	expect("built-in sound")
}

// ---- the preview's fades (previewFile), through the mixer without a device ----

// previewRig is a bare daemon for the preview tests; its cleanup silences
// whatever still plays.
type previewRig struct {
	t *testing.T
	d *daemon
}

func newPreviewRig(t *testing.T) *previewRig {
	t.Helper()
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg, err := config.Load(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	r := &previewRig{t: t, d: &daemon{log: log, cfg: cfg, face: &face{}, out: output.New(log), fw: &firmware{}}}
	t.Cleanup(func() { r.d.out.StopGroup("alert") })
	return r
}

// current: the preview playing now (nil without one).
func (r *previewRig) current() *previewVoice {
	r.d.mu.Lock()
	defer r.d.mu.Unlock()
	return r.d.preview
}

// tone: secs of a 440 Hz tone at 0.5 as a WAV file in a temporary
// directory, and its opener (as previewUSB would give it).
func (r *previewRig) tone(name string, secs float64) func() (*os.File, error) {
	r.t.Helper()
	p := filepath.Join(r.t.TempDir(), name)
	if err := os.WriteFile(p, wavTone(48000, 440, secs, 0.5), 0o600); err != nil {
		r.t.Fatal(err)
	}
	return func() (*os.File, error) { return os.Open(p) }
}

// previewWatch mixes a period every 10 ms as the playback loop would, so
// voices end as they do at the speaker, and records the alert group's
// voice count, the mix's RMS and the gain of stage() (nil: none) on the
// way (as mixerWatch does for a ringing alarm).
type previewWatch struct {
	d     *daemon
	stage func() *gainStage
	quit  chan struct{}
	done  chan struct{}

	mu      sync.Mutex
	samples []previewSample
}

type previewSample struct {
	at     time.Time
	voices int
	rms    float32 // of the mix that period
	gain   float32 // the stage's; -1 without one
}

func newPreviewWatch(d *daemon, stage func() *gainStage) *previewWatch {
	w := &previewWatch{d: d, stage: stage, quit: make(chan struct{}), done: make(chan struct{})}
	go w.run()
	return w
}

func (w *previewWatch) run() {
	defer close(w.done)
	buf := make([]float32, output.Rate/100*output.Channels) // 10 ms
	tick := time.NewTicker(10 * time.Millisecond)
	defer tick.Stop()
	for {
		select {
		case <-w.quit:
			return
		case <-tick.C:
		}
		w.d.out.Mix(buf)
		var sq float64
		for _, s := range buf {
			sq += float64(s) * float64(s)
		}
		g := float32(-1)
		if s := w.stage(); s != nil {
			g = s.level()
		}
		w.mu.Lock()
		w.samples = append(w.samples, previewSample{at: time.Now(), voices: w.d.out.Voices("alert"), rms: float32(math.Sqrt(sq / float64(len(buf)))), gain: g})
		w.mu.Unlock()
	}
}

func (w *previewWatch) stop() {
	close(w.quit)
	<-w.done
}

func (w *previewWatch) between(from, to time.Time) []previewSample {
	w.mu.Lock()
	defer w.mu.Unlock()
	var s []previewSample
	for _, x := range w.samples {
		if !x.at.Before(from) && !x.at.After(to) {
			s = append(s, x)
		}
	}
	return s
}

// maxRMS: the loudest period's RMS between from and to (0 without one).
func (w *previewWatch) maxRMS(from, to time.Time) float32 {
	var m float32
	for _, s := range w.between(from, to) {
		m = max(m, s.rms)
	}
	return m
}

// gain: the stage's gain sampled closest to t (-1: none was sampled).
func (w *previewWatch) gain(t time.Time) float32 {
	return w.closest(t).gain
}

// voicesAt: the alert group's voice count sampled closest to t.
func (w *previewWatch) voicesAt(t time.Time) int {
	return w.closest(t).voices
}

func (w *previewWatch) closest(t time.Time) previewSample {
	w.mu.Lock()
	defer w.mu.Unlock()
	best, bestD := previewSample{gain: -1}, time.Hour
	for _, s := range w.samples {
		d := s.at.Sub(t)
		if d < 0 {
			d = -d
		}
		if d < bestD {
			best, bestD = s, d
		}
	}
	return best
}

// downTo: when the alert group's voice count first came down to n after
// being above it, counting from from; false when it never did.
func (w *previewWatch) downTo(from time.Time, n int) (time.Time, bool) {
	w.mu.Lock()
	defer w.mu.Unlock()
	above := false
	for _, s := range w.samples {
		if s.at.Before(from) {
			continue
		}
		if s.voices > n {
			above = true
		} else if above && s.voices == n {
			return s.at, true
		}
	}
	return time.Time{}, false
}

// A preview comes up from silence over previewFadeIn and plays at full
// level; a file still playing previewFadeOut before previewSeconds goes
// down over that and its voice ends at the limit, no later. The fades are
// in the signal: the mix is quiet at the start and before the end.
func TestPreviewFade(t *testing.T) {
	r := newPreviewRig(t)
	long := r.tone("long.wav", 12)
	t0 := time.Now()
	if err := r.d.previewFile("usb:long", long); err != nil {
		t.Fatal(err)
	}
	p := r.current()
	if p == nil {
		t.Fatal("no preview playing")
	}
	w := newPreviewWatch(r.d, func() *gainStage { return p.stage })
	t.Cleanup(w.stop)
	waitUntil(t0.Add(previewSeconds + 500*time.Millisecond)) // the whole preview
	// the fade-in
	if g := w.gain(t0.Add(10 * time.Millisecond)); g < 0 || g > 0.15 {
		t.Errorf("the gain 10 ms in: %v, want near 0", g)
	}
	if g := w.gain(t0.Add(previewFadeIn / 2)); g < 0.3 || g > 0.7 {
		t.Errorf("the gain half-way up: %v, want about 0.5", g)
	}
	if g := w.gain(t0.Add(previewFadeIn + 50*time.Millisecond)); g < 0.99 {
		t.Errorf("the gain after the fade-in: %v, want 1", g)
	}
	full := w.maxRMS(t0.Add(previewFadeIn+50*time.Millisecond), t0.Add(2*time.Second))
	if early := w.maxRMS(t0.Add(20*time.Millisecond), t0.Add(80*time.Millisecond)); full <= 0 || early <= 0 || early > 0.4*full {
		t.Errorf("the mix in the first 80 ms: %v, the full level %v (want sound, under 0.4 of it)", early, full)
	}
	// the fade-out over the last second, the voice gone at the limit
	if g := w.gain(t0.Add(previewSeconds - previewFadeOut/2)); g < 0.3 || g > 0.7 {
		t.Errorf("the gain half-way down: %v, want about 0.5", g)
	}
	if g := w.gain(t0.Add(previewSeconds - 50*time.Millisecond)); g > 0.1 {
		t.Errorf("the gain just before the limit: %v, want near 0", g)
	}
	if late := w.maxRMS(t0.Add(previewSeconds-100*time.Millisecond), t0.Add(previewSeconds-20*time.Millisecond)); late > 0.15*full {
		t.Errorf("the mix in the last 100 ms before the limit: %v, the full level %v", late, full)
	}
	end, ok := w.downTo(t0, 0)
	if !ok || end.Sub(t0) < previewSeconds-50*time.Millisecond || end.Sub(t0) > previewSeconds+500*time.Millisecond {
		t.Errorf("the voice ended %v after the preview began (found %v), want %v", end.Sub(t0).Round(time.Millisecond), ok, previewSeconds)
	}
	select {
	case <-p.v.Done():
	default:
		t.Error("the voice still plays after the limit")
	}
	if r.current() != nil {
		t.Error("the preview is still the current one after it ended")
	}
}

// A new preview fades the old one out over previewFadeReplace instead of
// cutting it (the old voice plays on, down to silence, and ends; the new
// one starts at once), and a short file ends with itself: neither at the
// replace's fade nor held to the limit.
func TestPreviewReplace(t *testing.T) {
	r := newPreviewRig(t)
	if err := r.d.previewFile("usb:long", r.tone("long.wav", 12)); err != nil {
		t.Fatal(err)
	}
	old := r.current()
	w := newPreviewWatch(r.d, func() *gainStage { return old.stage })
	t.Cleanup(w.stop)
	waitUntil(time.Now().Add(previewFadeIn + 100*time.Millisecond)) // the old one at full level
	if g := old.stage.level(); g < 0.99 {
		t.Fatalf("the old preview's gain before the replace: %v, want 1", g)
	}
	t1 := time.Now()
	if err := r.d.previewFile("usb:short", r.tone("short.wav", 1)); err != nil {
		t.Fatal(err)
	}
	if p := r.current(); p == nil || p == old {
		t.Fatal("the new preview is not the current one")
	}
	waitUntil(t1.Add(1500 * time.Millisecond)) // the old one's fade, the new one's second
	// both play while the old one fades; it ends once its gain is at 0
	if g := w.gain(t1.Add(previewFadeReplace / 2)); g < 0.3 || g > 0.7 {
		t.Errorf("the old preview's gain half-way down: %v, want about 0.5", g)
	}
	if n := w.voicesAt(t1.Add(20 * time.Millisecond)); n != 2 {
		t.Errorf("%d voices in the alert group just after the replace, want 2 (the old one fading, the new)", n)
	}
	end, ok := w.downTo(t1, 1)
	if !ok || end.Sub(t1) < previewFadeReplace-30*time.Millisecond || end.Sub(t1) > previewFadeReplace+200*time.Millisecond {
		t.Errorf("the old voice ended %v after the replace (found %v), want about %v", end.Sub(t1).Round(time.Millisecond), ok, previewFadeReplace)
	}
	select {
	case <-old.v.Done():
	default:
		t.Error("the old voice still plays")
	}
	if g := w.gain(t1.Add(previewFadeReplace + 50*time.Millisecond)); g > 0.05 {
		t.Errorf("the old preview's gain after its fade: %v, want 0", g)
	}
	// the new one plays its second through, then ends with itself
	if n := w.voicesAt(t1.Add(500 * time.Millisecond)); n != 1 {
		t.Errorf("%d voices half a second after the replace, want the new one alone", n)
	}
	end, ok = w.downTo(t1.Add(600*time.Millisecond), 0)
	if !ok || end.Sub(t1) < 900*time.Millisecond || end.Sub(t1) > 3*time.Second {
		t.Errorf("the short preview ended %v after it began (found %v), want its own second", end.Sub(t1).Round(time.Millisecond), ok)
	}
	if r.current() != nil {
		t.Error("the preview is still the current one after it ended")
	}
}

// Saving alarms: an uploaded sound must exist; the shape alone is not enough.
func TestAlarmSetUploadSound(t *testing.T) {
	c := testAlarmCtl(t, nil)
	mk := func(sound string) alarms.List {
		return alarms.List{{ID: "a", Time: "07:00", On: true, Sound: sound}}
	}
	if err := c.Set(mk("upload:0123456789abcdef")); err == nil || !strings.Contains(err.Error(), "no such upload") {
		t.Errorf("without the sounds directory: %v", err)
	}
	if err := c.Set(mk("upload:nothex")); err == nil || !strings.Contains(err.Error(), "upload:") {
		t.Errorf("a bad id: %v", err)
	}
	c.copies = newAlarmCopies(filepath.Join(filepath.Dir(c.path), alarmCopyDir), c.d.log, nil)
	m := mustUpload(t, c.copies, "wake.mp3", mustRead(filepath.Join("..", "..", "internal", "output", "testdata", "tone44s2.mp3")))
	if err := c.Set(mk("upload:" + entryID(m))); err != nil {
		t.Fatalf("an existing sound: %v", err)
	}
	if err := c.Set(mk("upload:0123456789abcdef")); err == nil || !strings.Contains(err.Error(), "no such upload") {
		t.Errorf("a missing sound: %v", err)
	}
	// once an alarm uses it, it can't go
	if err := c.copies.delete(entryID(m)); !errors.Is(err, errSoundInUse) {
		t.Errorf("delete in use: %v", err)
	}
	// the alarm's sound goes: the sound can go
	if err := c.Set(alarms.List{{ID: "a", Time: "07:00", On: true}}); err != nil {
		t.Fatal(err)
	}
	if err := c.copies.delete(entryID(m)); err != nil {
		t.Errorf("delete after the alarm changed: %v", err)
	}
}

func readJSON(p string, v any) error {
	b, err := os.ReadFile(p)
	if err != nil {
		return err
	}
	return json.Unmarshal(b, v)
}
