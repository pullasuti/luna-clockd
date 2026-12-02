package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"lenovo-satellite/internal/alarms"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/haapi"
	"lenovo-satellite/internal/output"
	"lenovo-satellite/internal/web"
)

// fakeSpeech is Home Assistant's speech half for the store's tests: a
// plain-http server (the clock allows http for it) that checks the token
// and answers tts_get_url with a clip named after the engine
// ("tts.<name>" -> /api/tts_proxy/<name>.mp3").
type fakeSpeech struct {
	srv *httptest.Server
	cfg *config.Store

	mu     sync.Mutex
	asks   int              // tts_get_url calls
	audio  int              // clip reads
	bodies []map[string]any // the tts_get_url bodies
	block  chan struct{}    // a slow clip waits for it (or its request's end)
}

const speechToken = "tok123"

func newFakeSpeech(t *testing.T) *fakeSpeech {
	t.Helper()
	f := &fakeSpeech{}
	mp3 := mustRead(filepath.Join("..", "..", "internal", "output", "testdata", "tone44s2.mp3"))
	// what each engine's clip is: tts.<engine> -> a file of the proxy
	files := map[string][]byte{
		"mp3.mp3":    mp3,
		"wavy.wav":   wavTone(24000, 440, 2, 0.5),
		"long.wav":   wavTone(48000, 440, 30, 0.5),
		"big.mp3":    longMP3(t, 40),
		"slow.mp3":   mp3,
		"short.mp3":  mp3,
		"ogg.ogg":    append([]byte("OggS\x00\x02"), bytes.Repeat([]byte{7}, 3000)...),
		"sticky.ogg": append([]byte("OggS\x00\x02"), bytes.Repeat([]byte{7}, 3000)...),
		"texty.txt":  []byte("Hello there, this is not audio at all"),
	}
	f.srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+speechToken {
			w.WriteHeader(401)
			return
		}
		switch {
		case r.Method == "POST" && r.URL.Path == "/api/tts_get_url":
			var body map[string]any
			if json.NewDecoder(r.Body).Decode(&body) != nil {
				w.WriteHeader(400)
				return
			}
			f.mu.Lock()
			f.asks++
			f.bodies = append(f.bodies, body)
			f.mu.Unlock()
			name := strings.TrimPrefix(body["engine_id"].(string), "tts.")
			opts, _ := body["options"].(map[string]any)
			clip := name + ".ogg"
			if strings.HasPrefix(name, "sticky") || name == "ogg" {
				clip = name + ".ogg"
			} else {
				clip = map[string]string{"mp3": "mp3.mp3", "wavy": "wavy.wav", "long": "long.wav", "big": "big.mp3",
					"slow": "slow.mp3", "short": "short.mp3", "texty": "texty.txt"}[name]
			}
			if name == "ogg" && opts["preferred_format"] == "mp3" {
				clip = "mp3.mp3" // this engine gives MP3 when asked
			}
			switch name {
			case "refuses":
				w.WriteHeader(400)
				w.Write([]byte(`{"message": "invalid options for ` + speechToken + ` (check them)"}`))
			case "broken":
				w.WriteHeader(500)
				w.Write([]byte(`{"message": "engine failed"}`))
			default:
				w.Write([]byte(`{"url": "/api/tts_proxy/` + clip + `", "path": "/api/tts_proxy/` + clip + `"}`))
			}
		case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/api/tts_proxy/"):
			f.mu.Lock()
			f.audio++
			block := f.block
			f.mu.Unlock()
			name := strings.TrimPrefix(r.URL.Path, "/api/tts_proxy/")
			data, ok := files[name]
			if !ok {
				w.WriteHeader(404)
				w.Write([]byte(`{"message": "not found"}`))
				return
			}
			switch name {
			case "slow.mp3":
				w.Header().Set("Content-Length", "49002")
				w.Write(mp3[:1024])
				w.(http.Flusher).Flush()
				select {
				case <-block:
				case <-r.Context().Done():
				}
				w.Write(mp3[1024:])
			case "short.mp3":
				w.Header().Set("Content-Length", "49002")
				w.Write(mp3[:1000]) // the rest never comes
			default:
				w.Header().Set("Content-Length", strconv.Itoa(len(data)))
				w.Write(data)
			}
		case r.Method == "GET" && r.URL.Path == "/api/states":
			w.Write([]byte(`[{"entity_id":"light.x","state":"on","attributes":{}},
				{"entity_id":"tts.piper","state":"idle","attributes":{"friendly_name":"Piper"}},
				{"entity_id":"tts.google","state":"idle","attributes":{}}]`))
		default:
			w.WriteHeader(404)
		}
	}))
	t.Cleanup(f.srv.Close)
	dir := t.TempDir()
	cfg, err := config.Load(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Update(func(c *config.Config) { c.HA.URL, c.HA.AllowHTTP = f.srv.URL, true })
	f.cfg = cfg
	return f
}

// manager is Home Assistant's REST client for this fake, with or without a
// token.
func (f *fakeSpeech) manager(t *testing.T, token bool) *haapi.Manager {
	t.Helper()
	m := &haapi.Manager{Cfg: f.cfg, TokenPath: filepath.Join(t.TempDir(), "ha_token")}
	if token {
		if err := m.SetToken(speechToken); err != nil {
			t.Fatal(err)
		}
	}
	return m
}

// calls is how often Home Assistant was asked (tts_get_url) and a clip
// read since the fake started.
func (f *fakeSpeech) calls() (asks, audio int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.asks, f.audio
}

// wantCalls: Home Assistant was asked and read as many times since before.
func (f *fakeSpeech) wantCalls(t *testing.T, beforeAsks, beforeAudio, asks, audio int) {
	t.Helper()
	if a, r := f.calls(); a-beforeAsks != asks || r-beforeAudio != audio {
		t.Errorf("Home Assistant asked %d times and clips were read %d times since, want %d and %d", a-beforeAsks, r-beforeAudio, asks, audio)
	}
}

// speechBackend is the API's side (webBackend) over a fresh store whose
// log goes to logs, with Home Assistant's client ha.
func speechBackend(t *testing.T, logs io.Writer, ha *haapi.Manager) (*webBackend, *alarmCopies, *syncBuffer) {
	t.Helper()
	buf := &syncBuffer{}
	log := slog.New(slog.NewTextHandler(io.MultiWriter(logs, buf), nil))
	cfg, err := config.Load(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	d := &daemon{log: log, cfg: cfg, face: &face{}, out: output.New(log), fw: &firmware{}}
	state := filepath.Join(t.TempDir(), "state")
	c := newAlarmCopies(filepath.Join(state, alarmCopyDir), log, nil)
	d.alarms = &alarmCtl{d: d, path: filepath.Join(state, "alarms.json"), copies: c}
	return &webBackend{d: d, ha: ha}, c, buf
}

func ttsEntry(t *testing.T, wb *webBackend, text, engine, voice, language string) (map[string]any, error) {
	t.Helper()
	return wb.SoundTTS(context.Background(), web.TTSRequest{Text: text, Engine: engine, Voice: voice, Language: language})
}

func mustTTS(t *testing.T, wb *webBackend, text, engine, voice, language string) map[string]any {
	t.Helper()
	m, err := ttsEntry(t, wb, text, engine, voice, language)
	if err != nil {
		t.Fatalf("render %q: %v", text, err)
	}
	return m
}

// wantStatus: err answers the API with code and a text containing parts
// (the not-set-up error is the route's 503).
func wantStatus(t *testing.T, err error, code int, parts ...string) {
	t.Helper()
	var se *web.StatusError
	if (code != 503 || !errors.Is(err, haapi.ErrNotConfigured)) && (!errors.As(err, &se) || se.Code != code) {
		t.Fatalf("got %v (%T), want status %d", err, err, code)
	}
	for _, p := range parts {
		if !strings.Contains(err.Error(), p) {
			t.Errorf("error %q lacks %q", err, p)
		}
	}
}

const said = "Good morning, it's time to wake up."

// A rendered text is an uploaded sound with its words: stored under the
// content hash, in the budget, listed with kind "tts" and what it says; the
// same text, engine, voice and language again is that clip with Home
// Assistant not asked; another voice or text is another clip; the old one
// stays until deleted (refused while an alarm uses it).
func TestSpeechRenderAndCache(t *testing.T) {
	f := newFakeSpeech(t)
	ha := f.manager(t, true)
	wb, c, logs := speechBackend(t, io.Discard, ha)
	mp3 := mustRead(filepath.Join("..", "..", "internal", "output", "testdata", "tone44s2.mp3"))

	m := mustTTS(t, wb, "  Good   morning,   it's time to wake up.  ", "TTS.MP3", "lessac", "en-US")
	sum := sha256.Sum256(mp3)
	id := hex.EncodeToString(sum[:8])
	if m["id"] != id || m["sound"] != "upload:"+id || m["kind"] != "tts" || m["format"] != "mp3" || m["bytes"].(int64) != int64(len(mp3)) || m["role"] != "message" {
		t.Errorf("entry: %v", m)
	}
	if m["text"] != said || m["engine"] != "tts.mp3" || m["voice"] != "lessac" || m["language"] != "en-US" || m["name"] != said {
		t.Errorf("what it says: %v", m)
	}
	if s := m["seconds"].(float64); s < 2.9 || s > 3.1 {
		t.Errorf("seconds: %v", m)
	}
	f.wantCalls(t, 0, 0, 1, 1)
	// the request Home Assistant got: the text as said, the voice, the language, no format option yet
	if body := f.bodies[0]; body["engine_id"] != "tts.mp3" || body["message"] != said || body["language"] != "en-US" ||
		!reflect.DeepEqual(body["options"], map[string]any{"voice": "lessac"}) {
		t.Errorf("tts_get_url body: %v", body)
	}
	var s sidecar
	if err := readJSON(filepath.Join(c.dir, id+".json"), &s); err != nil || s.Kind != "tts" || s.Text != said || s.Engine != "tts.mp3" || s.Voice != "lessac" || s.Language != "en-US" || s.Name != said || s.Role != "message" {
		t.Errorf("sidecar: %+v %v", s, err)
	}
	if got := mustRead(filepath.Join(c.dir, id+".mp3")); !bytes.Equal(got, mp3) {
		t.Errorf("the stored clip is not Home Assistant's answer")
	}
	// the same text again, typed with other spacing and engine case: the same clip, nobody asked
	again := mustTTS(t, wb, "Good   morning, it's time to wake up.", " TTS.mp3 ", "lessac", "en-US")
	if again["id"] != id {
		t.Errorf("the same text again: %v", again)
	}
	f.wantCalls(t, 1, 1, 0, 0)
	// another voice (an engine that sounds different: a WAV here) is another clip
	other := mustTTS(t, wb, said, "tts.wavy", "ryan", "")
	if other["id"] == id || other["format"] != "flac" || other["voice"] != "ryan" || other["language"] != "" {
		t.Errorf("another voice: %v", other)
	}
	f.wantCalls(t, 1, 1, 1, 1)
	// the same audio as a clip said with another voice (an engine that ignores the voice):
	// the clip says the new voice now, nothing new is stored
	same := mustTTS(t, wb, said, "tts.mp3", "other voice", "")
	if same["id"] != id || same["voice"] != "other voice" || same["name"] != said {
		t.Errorf("the same audio: %v", same)
	}
	if n := len(dirFiles(t, c.dir)); n != 4 {
		t.Fatalf("the directory holds %v", dirFiles(t, c.dir))
	}
	var s2 sidecar
	readJSON(filepath.Join(c.dir, id+".json"), &s2)
	if s2.Voice != "other voice" {
		t.Errorf("the sidecar still says %q", s2.Voice)
	}
	mustTTS(t, wb, said, "tts.mp3", "lessac", "en-US") // and back
	// a long text (another clip: this engine's audio differs): the display
	// name is cut, the entry keeps it all
	long := mustTTS(t, wb, strings.Repeat("ö", 100), "tts.big", "long", "")
	if n := []rune(long["name"].(string)); len(n) != speechNameMax || !strings.HasSuffix(long["name"].(string), "…") || len([]rune(long["text"].(string))) != 100 {
		t.Errorf("a long text: name %q", long["name"])
	}
	// a file upload beside them: kind "file"
	up := mustUpload(t, c, "wake.mp3", longMP3(t, 2))
	st := c.sounds()
	if len(soundIDs(st)) != 4 || up["kind"] != "file" {
		t.Errorf("list: %d sounds, upload %v", len(soundIDs(st)), up)
	}
	var used int64
	for _, e := range st["sounds"].([]map[string]any) {
		used += e["bytes"].(int64)
		if e["kind"] == "tts" && (e["text"] == "" || e["engine"] == "") {
			t.Errorf("a clip without its words: %v", e)
		}
	}
	if st["bytes"].(map[string]int64)["used"] != used {
		t.Errorf("budget: %v", st["bytes"])
	}
	// the clip's bytes uploaded by hand are that clip (the content hash)
	if hand := mustUpload(t, c, "same.mp3", mp3); hand["id"] != id || hand["kind"] != "tts" {
		t.Errorf("the clip's bytes uploaded: %v", hand)
	}
	if line := logs.last("alarm speech: stored"); line == "" || strings.Contains(logsText(logs), speechToken) {
		t.Errorf("log: %q", line)
	}
	// an alarm uses it: delete refused (409 naming the time); then allowed
	if err := wb.d.alarms.Set(alarms.List{{ID: "a", Time: "07:00", On: true, Sound: "upload:" + id}}); err != nil {
		t.Fatal(err)
	}
	wantStatus(t, wb.SoundDelete(id), 409, "07:00")
	if e := entryByID(t, c.sounds(), id); strings.Join(e["used_by"].([]string), ",") != "07:00" {
		t.Errorf("used_by: %v", e)
	}
	// the preview plays it (in the alert group)
	if err := wb.d.previewUpload(id); err != nil {
		t.Errorf("preview: %v", err)
	}
	wb.d.mu.Lock()
	playing := wb.d.preview != nil
	wb.d.out.Stop(wb.d.preview.v)
	wb.d.preview = nil
	wb.d.mu.Unlock()
	if !playing {
		t.Error("the preview did not play")
	}
	// clockd starts again: the clip is there with its words, answered without Home Assistant
	c2 := newAlarmCopies(c.dir, slog.New(slog.NewTextHandler(io.Discard, nil)), nil)
	c2.sync(alarms.List{{ID: "a", Time: "07:00", On: true, Sound: "upload:" + id}})
	if e, err := c2.render(context.Background(), nil, speechInfo{text: said, engine: "tts.mp3", voice: "lessac", language: "en-US"}); err != nil || e["id"] != id || e["kind"] != "tts" || e["role"] != "message" {
		t.Errorf("after a restart: %v %v", e, err)
	}
	if e := entryByID(t, c2.sounds(), id); e["text"] != said || e["voice"] != "lessac" {
		t.Errorf("after a restart: %v", e)
	}
	a0, r0 := f.calls()
	// a changed text is simply another clip; the old one goes once the alarm switched
	if err := wb.d.alarms.Set(alarms.List{{ID: "a", Time: "07:00", On: true}}); err != nil {
		t.Fatal(err)
	}
	if err := wb.SoundDelete(id); err != nil {
		t.Errorf("delete after the alarm changed: %v", err)
	}
	for _, n := range dirFiles(t, c.dir) {
		if strings.HasPrefix(n, id) {
			t.Errorf("a file of the deleted clip is left: %s", n)
		}
	}
	if c.hasUpload(id) || len(soundIDs(c.sounds())) != 3 {
		t.Errorf("still listed after the delete: %v", soundIDs(c.sounds()))
	}
	f.wantCalls(t, a0, r0, 0, 0)
}

// Refusals: not set up (503, nobody asked), Home Assistant's refusals and
// failures (502 with its text, never the token, nothing stored), a timeout,
// an answer that breaks off or is over the limit, the budget (413), a
// format the clock can't store (415 naming it; asked once more for MP3
// first), the text itself (400), and one at a time with the uploads (409).
func TestSpeechRenderRefusals(t *testing.T) {
	f := newFakeSpeech(t)
	var logs syncBuffer
	wb, c, _ := speechBackend(t, &logs, nil) // ha set per case
	ctx := context.Background()
	nothingStored := func(what string) {
		t.Helper()
		if n := len(dirFiles(t, c.dir)); n != 0 || c.status()["used"].(int64) != 0 {
			t.Errorf("%s: the directory holds %v, budget %v", what, dirFiles(t, c.dir), c.status()["used"])
		}
	}
	// not set up: 503 with the fixed text, nobody asked
	_, err := ttsEntry(t, wb, "Hello", "tts.mp3", "", "")
	wantStatus(t, err, 503, "Home Assistant API not set up: add a token in Home Assistant › API")
	wb.ha = f.manager(t, false)
	_, err = ttsEntry(t, wb, "Hello", "tts.mp3", "", "")
	wantStatus(t, err, 503, "Home Assistant API not set up: add a token in Home Assistant › API")
	f.wantCalls(t, 0, 0, 0, 0)
	// the text: plain errors (400), nobody asked
	wb.ha = f.manager(t, true)
	for _, req := range []web.TTSRequest{
		{Text: "", Engine: "tts.mp3"}, {Text: "   ", Engine: "tts.mp3"}, {Text: strings.Repeat("a", 301), Engine: "tts.mp3"},
		{Text: "line\nbreak", Engine: "tts.mp3"}, {Text: "tab\there", Engine: "tts.mp3"}, {Text: "ok", Engine: ""}, {Text: "ok", Engine: "piper"},
		{Text: "ok", Engine: "tts.bad engine"}, {Text: "ok", Engine: "tts.mp3", Voice: "a\nb"}, {Text: "ok", Engine: "tts.mp3", Voice: strings.Repeat("v", 101)},
		{Text: "ok", Engine: "tts.mp3", Language: "en US"},
	} {
		var se *web.StatusError
		if _, err := wb.SoundTTS(ctx, req); err == nil || errors.As(err, &se) {
			t.Errorf("%q: %v, want a plain error", req.Text, err)
		}
	}
	f.wantCalls(t, 0, 0, 0, 0)
	// Home Assistant refuses (its text, not the token), fails, has no such clip
	_, err = ttsEntry(t, wb, "Hello", "tts.refuses", "", "")
	wantStatus(t, err, 502, "400 Bad Request", "invalid options for [token] (check them)")
	if strings.Contains(err.Error(), speechToken) {
		t.Errorf("the token is in the error: %v", err)
	}
	_, err = ttsEntry(t, wb, "Hello", "tts.broken", "", "")
	wantStatus(t, err, 502, "500 Internal Server Error", "engine failed")
	_, err = ttsEntry(t, wb, "Hello", "tts.missing", "", "")
	wantStatus(t, err, 502, "404 Not Found", "not found")
	nothingStored("after refusals")
	f.wantCalls(t, 0, 0, 3, 1) // the missing clip was asked for too
	// unreachable
	closed := httptest.NewServer(http.NotFoundHandler())
	closed.Close()
	cfg := f.cfg
	saved := cfg.Get().HA
	cfg.Update(func(x *config.Config) { x.HA.URL = closed.URL })
	_, err = ttsEntry(t, wb, "Hello", "tts.mp3", "", "")
	wantStatus(t, err, 502, "Home Assistant", "connection refused")
	cfg.Update(func(x *config.Config) { x.HA = saved })
	// does not answer in time
	slow := speechTimeout
	speechTimeout = 500 * time.Millisecond
	defer func() { speechTimeout = slow }()
	f.mu.Lock()
	f.block = make(chan struct{})
	f.mu.Unlock()
	a0, r0 := f.calls()
	_, err = ttsEntry(t, wb, "Hello", "tts.slow", "", "")
	wantStatus(t, err, 502, "did not finish in time")
	f.wantCalls(t, a0, r0, 1, 1)
	nothingStored("after a timeout")
	// an answer that breaks off, one over the limit
	_, err = ttsEntry(t, wb, "Hello", "tts.short", "", "")
	wantStatus(t, err, 502, "Home Assistant's answer")
	limit := speechMaxAudio
	speechMaxAudio = 64 << 10
	_, err = ttsEntry(t, wb, "Hello", "tts.big", "", "")
	speechMaxAudio = limit
	wantStatus(t, err, 502, "it is over 64 KB")
	nothingStored("after an oversize answer")
	// the budget: a 30 s WAV needs about 2 MB, more than the 1 MB left
	c.budget = 1 << 20
	_, err = ttsEntry(t, wb, "Hello", "tts.long", "", "")
	wantStatus(t, err, 413, "needs about 2 MB and 1 MB of the 1 MB budget")
	nothingStored("after the budget")
	c.budget = alarmCopyBudget
	// a format the clock can't store: asked once more for MP3, and stored when it comes
	a0, r0 = f.calls()
	m := mustTTS(t, wb, "Hello", "tts.ogg", "lessac", "")
	if m["format"] != "mp3" || m["voice"] != "lessac" {
		t.Errorf("the ogg engine: %v", m)
	}
	f.wantCalls(t, a0, r0, 2, 2)
	if n := len(f.bodies); f.bodies[n-2]["options"].(map[string]any)["preferred_format"] != nil {
		t.Errorf("the first ask: %v", f.bodies[n-2])
	} else if body := f.bodies[n-1]; body["options"].(map[string]any)["preferred_format"] != "mp3" || body["options"].(map[string]any)["voice"] != "lessac" || body["message"] != "Hello" {
		t.Errorf("the second ask: %v", body)
	}
	// still not: refused, the format named, with the hint (asked twice, nothing stored)
	_, err = ttsEntry(t, wb, "Hello", "tts.sticky", "", "")
	wantStatus(t, err, 415, "tts.sticky gives Ogg (Vorbis or Opus)", "preferred_format")
	_, err = ttsEntry(t, wb, "Hello", "tts.texty", "", "")
	wantStatus(t, err, 415, "text (")
	f.wantCalls(t, a0, r0, 6, 6)
	if n := len(dirFiles(t, c.dir)); n != 2 { // the ogg engine's MP3 only
		t.Fatalf("the directory holds %v", dirFiles(t, c.dir))
	}
	a0, r0 = f.calls()
	// one at a time, shared with uploads: an upload in progress refuses a render without asking
	mp3 := mustRead(filepath.Join("..", "..", "internal", "output", "testdata", "tone44s2.mp3"))
	release := make(chan struct{})
	gate := &gateReader{ch: release}
	first := make(chan error, 1)
	go func() {
		_, err := c.upload("slow.mp3", "", io.MultiReader(bytes.NewReader(mp3), gate), -1)
		first <- err
	}()
	for !gate.waiting() {
		time.Sleep(5 * time.Millisecond)
	}
	_, err = ttsEntry(t, wb, "Hello", "tts.mp3", "", "")
	wantStatus(t, err, 409, "another sound is uploading")
	close(release)
	if err := <-first; err != nil {
		t.Fatal(err)
	}
	// a render in progress refuses an upload, and a second render
	f.mu.Lock()
	f.block = make(chan struct{})
	f.mu.Unlock()
	done := make(chan error, 1)
	go func() {
		_, err := ttsEntry(t, wb, "Hello", "tts.slow", "", "")
		done <- err
	}()
	deadline := time.Now().Add(5 * time.Second)
	for {
		if _, audio := f.calls(); audio == r0+1 {
			break
		}
		if time.Now().Before(deadline) {
			time.Sleep(5 * time.Millisecond)
			continue
		}
		t.Fatal("the render never reached the clip")
	}
	if _, err := uploadBytes(t, c, "second.mp3", mp3); !errors.Is(err, errUploadBusy) {
		t.Errorf("an upload during a render: %v", err)
	}
	_, err = ttsEntry(t, wb, "Hello", "tts.mp3", "", "")
	wantStatus(t, err, 409, "another sound is uploading")
	close(f.block)
	if err := <-done; err != nil {
		t.Errorf("the render: %v", err)
	}
	f.wantCalls(t, a0, r0, 1, 1)
	if n := len(dirFiles(t, c.dir)); n != 2 { // "Hello" again: the stored clip of it
		t.Fatalf("the directory holds %v", dirFiles(t, c.dir))
	}
	// the token is in no log line
	if strings.Contains(logsText(&logs), speechToken) {
		t.Errorf("the token is in the log:\n%s", logsText(&logs))
	}
}

// The TTS entities for the picker: Home Assistant's list of the tts domain
// by name, the entity id standing in for a missing name; 503's error
// without the API; HA's error as it is.
func TestSpeechEngines(t *testing.T) {
	f := newFakeSpeech(t)
	wb, _, _ := speechBackend(t, io.Discard, nil)
	if _, err := wb.TTSEngines(context.Background()); !errors.Is(err, haapi.ErrNotConfigured) {
		t.Errorf("without the API: %v", err)
	}
	wb.ha = f.manager(t, true)
	list, err := wb.TTSEngines(context.Background())
	if err != nil || len(list) != 2 || list[0] != (web.TTSEngine{EntityID: "tts.piper", Name: "Piper"}) || list[1] != (web.TTSEngine{EntityID: "tts.google", Name: "tts.google"}) {
		t.Errorf("engines %v %v", list, err)
	}
	// HA gone: a fresh client (the list is cached 30 s) gets its error
	f.srv.Close()
	wb.ha = f.manager(t, true)
	if _, err := wb.TTSEngines(context.Background()); !errors.Is(err, haapi.ErrRefused) {
		t.Errorf("HA gone: %v", err)
	}
}

// logsText is everything logged so far.
func logsText(b *syncBuffer) string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func entryByID(t *testing.T, st map[string]any, id string) map[string]any {
	t.Helper()
	for _, e := range st["sounds"].([]map[string]any) {
		if e["id"] == id {
			return e
		}
	}
	t.Fatalf("no entry %s in %v", id, st)
	return nil
}
