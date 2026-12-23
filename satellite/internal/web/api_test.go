package web

// The routes' answers and refusals against a fake clock (fakeAPI: the
// Backend plus every optional interface a route looks for). The shapes are
// the ones the page (ui/index.html) and the TUI (internal/tui) read.

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"log/slog"
	"mime/multipart"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/haapi"
	"lenovo-satellite/internal/wifi"
)

// fakeAPI stands in for the clock. Every map field is what its route
// answers; the func fields are the calls a test checks (nil: no error, nothing
// recorded); the err fields are the clock's refusals.
type fakeAPI struct {
	status map[string]any
	cfg    config.Config
	words  []WakeWord
	key    string

	resets   int
	resetErr error

	applyErr error
	applied  []config.Config
	action   func(name string, v float64) error
	text     string
	repeat   int
	playErr  error
	played   string

	// sleep sounds and timer
	sleep     map[string]any
	sleepErr  error // the sound is refused
	timerErr  error // the timer is refused (CheckSleep refuses the whole request first)
	gotSound  []string
	gotTimers []int

	// the USB socket
	usb      map[string]any
	usbMode  func(host bool) error
	drive    string // USBOpen serves the files under it (no drive: refused)
	library  map[string]any
	gotFull  *bool
	art      []byte
	artMime  string
	gotArt   [2]any // path, size
	meta     map[string]any
	files    map[string]any
	gotFiles []string
	usbPlay  func(path string, queue []string) error
	skip     func(steps int) error
	pause    func(on bool) error
	opts     func(shuffle *bool, repeat *string) error

	// the radio
	radio   map[string]any
	radioOp func(op string, arg any) error
	favsErr error
	token   string
	renewed bool

	// alarms
	alarms  any
	alarmOp func(op string, arg any) error

	found any // FindHomeAssistant

	clocks any
	wake   map[string]any // WakeHistory

	models    map[string]any
	modelErr  error
	installed []any // id, manifest, model, source

	face, procs, mic map[string]any
	capture          func(ctx context.Context, max time.Duration, w io.Writer, flush func()) error
	clipPath         string

	sounds  map[string]any
	engines []TTSEngine

	update    map[string]any
	upErr     error
	gotPkg    []byte
	pkgSize   int64
	downgrade []bool
	upCalls   []string

	dlna     map[string]any
	ssh      map[string]any
	sshCalls []string
	sshErr   error
}

// ---- web.Backend ----

func (f *fakeAPI) Status() map[string]any   { return f.status }
func (f *fakeAPI) Config() config.Config    { return f.cfg }
func (f *fakeAPI) WakeWords() []WakeWord    { return f.words }
func (f *fakeAPI) APIKey() string           { return f.key }
func (f *fakeAPI) ShowText(t string, n int) { f.text, f.repeat = t, n }
func (f *fakeAPI) ApplyConfig(c config.Config) error {
	if f.applyErr != nil {
		return f.applyErr
	}
	f.applied = append(f.applied, c)
	f.cfg = c
	return nil
}
func (f *fakeAPI) Action(name string, v float64) error {
	if f.action != nil {
		return f.action(name, v)
	}
	return nil
}
func (f *fakeAPI) PlayURL(u string) error {
	if f.playErr != nil {
		return f.playErr
	}
	f.played = u
	return nil
}

// ---- sleep ----

func (f *fakeAPI) Sleep() map[string]any { return f.sleep }
func (f *fakeAPI) CheckSleep(sound *string, timer *int) error {
	if timer != nil && f.timerErr != nil {
		return f.timerErr
	}
	if sound != nil && *sound != "" {
		return f.sleepErr
	}
	return nil
}
func (f *fakeAPI) SleepSound(id string) error {
	f.gotSound = append(f.gotSound, id)
	return f.sleepErr
}
func (f *fakeAPI) SleepTimer(minutes int) error {
	f.gotTimers = append(f.gotTimers, minutes)
	if f.timerErr != nil {
		return f.timerErr
	}
	return f.sleepErr
}

// ---- USB ----

func (f *fakeAPI) USB() map[string]any { return f.usb }
func (f *fakeAPI) SetUSBMode(host bool) error {
	if f.usbMode != nil {
		return f.usbMode(host)
	}
	return nil
}
func (f *fakeAPI) USBOpen(p string) (*os.File, string, error) {
	if f.drive == "" {
		return nil, "", errors.New("no USB drive mounted")
	}
	g, err := os.Open(filepath.Join(f.drive, filepath.Clean("/"+p)))
	return g, p, err
}
func (f *fakeAPI) USBLibrary(full bool) map[string]any {
	f.gotFull = &full
	return f.library
}
func (f *fakeAPI) USBArt(p string, side int) ([]byte, string, error) {
	f.gotArt = [2]any{p, side}
	return f.art, f.artMime, nil
}
func (f *fakeAPI) USBMeta(p string) (map[string]any, error) {
	if f.meta == nil {
		return nil, errors.New("no such file")
	}
	return f.meta, nil
}
func (f *fakeAPI) USBFiles(p string) (map[string]any, error) {
	f.gotFiles = append(f.gotFiles, p)
	if f.files == nil {
		return nil, errors.New("not a folder")
	}
	return f.files, nil
}
func (f *fakeAPI) USBPlay(p string, queue []string) error {
	if f.usbPlay != nil {
		return f.usbPlay(p, queue)
	}
	return nil
}
func (f *fakeAPI) USBSkip(steps int) error {
	if f.skip != nil {
		return f.skip(steps)
	}
	return nil
}
func (f *fakeAPI) USBPause(on bool) error {
	if f.pause != nil {
		return f.pause(on)
	}
	return nil
}
func (f *fakeAPI) USBOpts(shuffle *bool, repeat *string) error {
	if f.opts != nil {
		return f.opts(shuffle, repeat)
	}
	return nil
}

// ---- radio ----

func (f *fakeAPI) Radio() map[string]any { return f.radio }
func (f *fakeAPI) RadioToken(renew bool) string {
	if renew {
		f.renewed = true
	}
	return f.token
}
func (f *fakeAPI) RadioListen(hz int) (<-chan []byte, func(), error) {
	c := make(chan []byte, 1)
	c <- []byte{1}
	close(c)
	return c, func() {}, nil
}
func (f *fakeAPI) radioCall(op string, arg any) error {
	if f.radioOp != nil {
		return f.radioOp(op, arg)
	}
	return nil
}
func (f *fakeAPI) RadioPlay(hz int) error   { return f.radioCall("play", hz) }
func (f *fakeAPI) RadioRetune(hz int) error { return f.radioCall("retune", hz) }
func (f *fakeAPI) RadioStop()               { f.radioCall("stop", nil) }
func (f *fakeAPI) RadioSearch() error       { return f.radioCall("search", nil) }
func (f *fakeAPI) RadioSetFavs(favs []int) error {
	f.radioCall("favs", favs)
	return f.favsErr
}

// ---- alarms, discovery, clocks, history ----

func (f *fakeAPI) Alarms() any { return f.alarms }
func (f *fakeAPI) SetAlarms(raw json.RawMessage) error {
	if f.alarmOp != nil {
		return f.alarmOp("set", raw)
	}
	return nil
}
func (f *fakeAPI) SkipAlarm(id string, skip bool) error {
	if f.alarmOp != nil {
		return f.alarmOp("skip", [2]any{id, skip})
	}
	return nil
}
func (f *fakeAPI) FindHomeAssistant() any { return f.found }
func (f *fakeAPI) Clocks() any            { return f.clocks }
func (f *fakeAPI) WakeHistory() map[string]any {
	if f.wake == nil {
		return map[string]any{}
	}
	return f.wake
}

// ---- wake word models ----

func (f *fakeAPI) WakeModels() map[string]any { return f.models }
func (f *fakeAPI) InstallWakeModel(id string, manifest, model []byte, source string) error {
	f.installed = append(f.installed, []any{id, manifest, model, source})
	return f.modelErr
}
func (f *fakeAPI) DeleteWakeModel(id string) error {
	f.installed = append(f.installed, []any{id})
	return f.modelErr
}

// ---- face, processes, captures, clips, mic ----

func (f *fakeAPI) Face() map[string]any      { return f.face }
func (f *fakeAPI) Processes() map[string]any { return f.procs }
func (f *fakeAPI) MicLevel() map[string]any  { return f.mic }
func (f *fakeAPI) Clip(name string) (string, bool) {
	if f.clipPath == "" {
		return "", false
	}
	return f.clipPath, true
}
func (f *fakeAPI) Capture(ctx context.Context, max time.Duration, w io.Writer, flush func()) error {
	if f.capture != nil {
		return f.capture(ctx, max, w, flush)
	}
	return errors.New("no microphone")
}

// ---- sounds (sounds_test.go has the routes in depth) ----

func (f *fakeAPI) Sounds() map[string]any { return f.sounds }
func (f *fakeAPI) SoundUpload(name, role string, body io.Reader) (map[string]any, error) {
	io.Copy(io.Discard, body)
	if f.sounds == nil {
		return map[string]any{"id": "x", "name": name, "role": role}, nil
	}
	return f.sounds, nil
}
func (f *fakeAPI) SoundDelete(id string) error { return nil }
func (f *fakeAPI) SoundRole(id, role string) (map[string]any, error) {
	return f.sounds, nil
}
func (f *fakeAPI) SoundTTS(ctx context.Context, req TTSRequest) (map[string]any, error) {
	if f.sounds == nil {
		return map[string]any{"id": "x", "kind": "tts"}, nil
	}
	return f.sounds, nil
}
func (f *fakeAPI) TTSEngines(ctx context.Context) ([]TTSEngine, error) { return f.engines, nil }

// ---- updates ----

func (f *fakeAPI) UpdateStatus() map[string]any { return f.update }
func (f *fakeAPI) UpdateUpload(r io.Reader, size int64) (map[string]any, error) {
	var err error
	f.pkgSize = size
	if f.gotPkg, err = io.ReadAll(r); err != nil { // as the clock: a read error is the upload's
		return nil, fmt.Errorf("upload: %w", err)
	}
	if f.upErr != nil {
		return nil, f.upErr
	}
	return f.update, nil
}
func (f *fakeAPI) UpdateInstall(down bool) (map[string]any, error) {
	f.downgrade = append(f.downgrade, down)
	f.upCalls = append(f.upCalls, "install")
	if f.upErr != nil {
		return nil, f.upErr
	}
	return f.update, nil
}
func (f *fakeAPI) UpdateCancel() { f.upCalls = append(f.upCalls, "cancel") }
func (f *fakeAPI) UpdateDismiss() error {
	f.upCalls = append(f.upCalls, "dismiss")
	return f.upErr
}
func (f *fakeAPI) UpdateRevert() (map[string]any, error) {
	f.upCalls = append(f.upCalls, "revert")
	if f.upErr != nil {
		return nil, f.upErr
	}
	return f.update, nil
}
func (f *fakeAPI) UpdateCheckOnline() (map[string]any, error) {
	f.upCalls = append(f.upCalls, "check")
	if f.upErr != nil {
		return nil, f.upErr
	}
	return f.update, nil
}
func (f *fakeAPI) UpdateDownload() (map[string]any, error) {
	f.upCalls = append(f.upCalls, "download")
	if f.upErr != nil {
		return nil, f.upErr
	}
	return f.update, nil
}

// ---- DLNA, SSH ----

func (f *fakeAPI) DLNAStatus() map[string]any { return f.dlna }
func (f *fakeAPI) SSHStatus() map[string]any  { return f.ssh }
func (f *fakeAPI) SSHAddKey(text string) (map[string]any, error) {
	f.sshCalls = append(f.sshCalls, "add "+text)
	if f.sshErr != nil {
		return nil, f.sshErr
	}
	return f.ssh, nil
}
func (f *fakeAPI) SSHRemoveKey(fp string) (map[string]any, error) {
	f.sshCalls = append(f.sshCalls, "remove "+fp)
	if f.sshErr != nil {
		return nil, f.sshErr
	}
	return f.ssh, nil
}
func (f *fakeAPI) SSHEnable(on bool) (map[string]any, error) {
	f.sshCalls = append(f.sshCalls, "enable")
	if f.sshErr != nil {
		return nil, f.sshErr
	}
	return f.ssh, nil
}

func (f *fakeAPI) ResetSettings() error {
	f.resets++
	return f.resetErr
}

// apiTest is the API behind a login with one approved session (its cookie
// goes with every request that should pass), with every optional part set
// as clockd sets it: a Home Assistant API without a token, a Wi-Fi manager
// whose wpa_supplicant never answers, a log ring.
type apiTest struct {
	h      http.Handler
	cookie *http.Cookie
	ha     *haapi.Manager
	wifi   *wifi.Manager
}

func newAPITest(t *testing.T, b Backend) *apiTest {
	t.Helper()
	tok := strings.Repeat("ab", 32)
	now := time.Now()
	dir := t.TempDir()
	a := &Auth{Path: filepath.Join(dir, "sessions.json"), PassPath: filepath.Join(dir, "password.json"), loaded: true,
		sessions: []Session{{ID: "test", Hash: hashToken(tok), Created: now, LastSeen: now, Method: "button"}}}
	cfg, err := config.Load(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	ha := &haapi.Manager{Cfg: cfg, TokenPath: filepath.Join(dir, "ha_token")}
	wm := &wifi.Manager{Exec: func(...string) (string, error) { return "", errors.New("wpa_supplicant not running") }}
	logs := NewRing(10)
	logs.Write([]byte("clockd running\nline two\n"))
	s := &Server{Backend: b, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Auth: a, HA: ha, Wifi: wm, Logs: logs}
	return &apiTest{h: s.Handler(), cookie: &http.Cookie{Name: cookieName, Value: tok}, ha: ha, wifi: wm}
}

// req is a logged-in request with the method, path and body given.
func (a *apiTest) req(t *testing.T, method, path, body string) *httptest.ResponseRecorder {
	t.Helper()
	return soundDo(a.h, a.cookie, method, path, strings.NewReader(body), nil)
}

// jsonOf decodes a 200 answer.
func jsonOf(t *testing.T, w *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	if w.Code != http.StatusOK {
		t.Fatalf("%d %s", w.Code, w.Body)
	}
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("%s: %v", w.Body, err)
	}
	return m
}

// ---- status, config, actions, play, text, key ----

func TestStatusConfigRoutes(t *testing.T) {
	f := &fakeAPI{status: map[string]any{"version": "1.7.20", "state": "idle", "wake_words": []string{"hey_luna"}},
		cfg: config.Defaults(), words: []WakeWord{{ID: "hey_luna", Phrase: "Hey Luna"}}, key: "k1"}
	f.cfg.WakeWords = []string{"hey_luna"}
	a := newAPITest(t, f)
	if m := jsonOf(t, a.req(t, "GET", "/api/status", "")); m["version"] != "1.7.20" {
		t.Errorf("status: %v", m)
	}
	m := jsonOf(t, a.req(t, "GET", "/api/config", ""))
	if cm, ok := m["config"].(map[string]any); !ok || cm["wake_words"] == nil {
		t.Errorf("config: %v", m)
	} else if ws, ok := m["wake_words"].([]any); !ok || len(ws) != 1 || ws[0].(map[string]any)["phrase"] != "Hey Luna" {
		t.Errorf("wake_words: %v", m)
	}
	// a save: the config as posted reaches the backend, the saved one comes back
	c := config.Defaults()
	c.Display.Brightness = 7
	raw, _ := json.Marshal(c)
	w := a.req(t, "POST", "/api/config", string(raw))
	wantCode(t, w, http.StatusOK, "config save")
	if len(f.applied) != 1 || f.applied[0].Display.Brightness != 7 || !strings.Contains(w.Body.String(), `"brightness":7`) {
		t.Errorf("the backend got %+v; answer %s", f.applied, w.Body)
	}
	if w := a.req(t, "POST", "/api/config", `{"display": {"brightness": 7}}`); w.Code != http.StatusOK {
		t.Errorf("a partial config is the backend's to judge: %d %s", w.Code, w.Body)
	}
	f.applyErr = errors.New("timezone: unknown")
	w = a.req(t, "POST", "/api/config", string(raw))
	wantCode(t, w, http.StatusBadRequest, "config refused")
	if !strings.Contains(w.Body.String(), `"error":"timezone: unknown"`) {
		t.Errorf("refused: %s", w.Body)
	}
	// the body's limit: 64 KB
	w = soundDo(a.h, a.cookie, "POST", "/api/config", &endlessReader{}, nil)
	wantCode(t, w, http.StatusBadRequest, "oversize config")
	if len(f.applied) != 2 {
		t.Errorf("an oversize config reached the backend (%d)", len(f.applied))
	}

	// an action: the name from the path, the value from the query
	var gotName string
	var gotVal float64
	f.action = func(name string, v float64) error { gotName, gotVal = name, v; return nil }
	if m := jsonOf(t, a.req(t, "POST", "/api/action/volume?value=0.5", "")); m["ok"] != true {
		t.Errorf("action: %v", m)
	}
	if gotName != "volume" || gotVal != 0.5 {
		t.Errorf("the backend got %q %v", gotName, gotVal)
	}
	a.req(t, "POST", "/api/action/sound_upload%3A0123", "") // an encoded path value stays one segment
	if gotName != "sound_upload:0123" {
		t.Errorf("encoded name: %q", gotName)
	}
	a.req(t, "POST", "/api/action/reboot", "")
	if gotName != "reboot" || gotVal != 0 { // no value: 0
		t.Errorf("action without a value: %q %v", gotName, gotVal)
	}
	// a value that is not a number is refused (400) before the clock sees
	// it: it used to become 0 (volume: the speakers muted); no value, or an
	// empty one, stays 0 where an action documents it (identify, reboot)
	for _, bad := range []string{"abc", "NaN", "Inf", "1e", "0.5x"} {
		calls := 0
		f.action = func(string, float64) error { calls++; return nil }
		w = a.req(t, "POST", "/api/action/volume?value="+bad, "")
		wantCode(t, w, http.StatusBadRequest, "value="+bad)
		if calls != 0 {
			t.Errorf("value=%s reached the clock", bad)
		}
	}
	f.action = func(name string, v float64) error { gotName, gotVal = name, v; return nil }
	jsonOf(t, a.req(t, "POST", "/api/action/volume?value=", ""))
	if gotName != "volume" || gotVal != 0 {
		t.Errorf("an empty value: the backend got %q %v", gotName, gotVal)
	}
	jsonOf(t, a.req(t, "POST", "/api/action/volume?value=-12", ""))
	if gotVal != -12 {
		t.Errorf("a negative value: the backend got %v", gotVal)
	}
	// the Echo Dot 2's remote (cmd/clockd hero.go): the button's name reaches the backend as it is
	for _, name := range []string{"volume_up", "volume_down", "action_button"} {
		f.action = func(n string, _ float64) error { gotName = n; return nil }
		a.req(t, "POST", "/api/action/"+name, "")
		if gotName != name {
			t.Errorf("the remote's %q reached the backend as %q", name, gotName)
		}
	}
	f.action = func(string, float64) error { return errors.New("unknown action \"x\"") }
	w = a.req(t, "POST", "/api/action/x", "")
	wantCode(t, w, http.StatusBadRequest, "unknown action")
	if !strings.Contains(w.Body.String(), `unknown action`) {
		t.Errorf("unknown action: %s", w.Body)
	}

	// play: the URL; "" stops
	f.playErr = errors.New("play: http(s) URL required")
	w = a.req(t, "POST", "/api/play", `{"url":"ftp://x"}`)
	wantCode(t, w, http.StatusBadRequest, "play refused")
	f.playErr = nil
	if m := jsonOf(t, a.req(t, "POST", "/api/play", `{"url":"http://ha:8123/a.wav"}`)); m["ok"] != true || f.played != "http://ha:8123/a.wav" {
		t.Errorf("play: %v %q", m, f.played)
	}
	a.req(t, "POST", "/api/play", `{"url":""}`)
	if f.played != "" {
		t.Errorf("stop: %q", f.played)
	}
	w = soundDo(a.h, a.cookie, "POST", "/api/play", &endlessReader{}, nil)
	wantCode(t, w, http.StatusBadRequest, "oversize play")

	// text: both fields, no validation (the face scrolls what it gets)
	if m := jsonOf(t, a.req(t, "POST", "/api/text", `{"text":"Hello there","repeat":3}`)); m["ok"] != true || f.text != "Hello there" || f.repeat != 3 {
		t.Errorf("text: %v %q %d", m, f.text, f.repeat)
	}
	w = soundDo(a.h, a.cookie, "POST", "/api/text", &endlessReader{}, nil)
	wantCode(t, w, http.StatusBadRequest, "oversize text")

	// the ESPHome key
	if m := jsonOf(t, a.req(t, "GET", "/api/esphome/key", "")); m["key"] != "k1" {
		t.Errorf("key: %v", m)
	}
	// the log ring: the last n lines, 300 by default, at most what there is
	logs := NewRing(5)
	for i := 0; i < 5; i++ {
		logs.Write([]byte{'l', 'i', 'n', 'e', byte('0') + byte(i), '\n'})
	}
	s := &Server{Backend: f, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Logs: logs, Auth: &Auth{Path: filepath.Join(t.TempDir(), "sessions.json"), loaded: true,
		sessions: []Session{{ID: "t", Hash: hashToken(a.cookie.Value), Created: time.Now(), LastSeen: time.Now()}}}}
	if m := jsonOf(t, soundDo(s.Handler(), a.cookie, "GET", "/api/logs?n=2", nil, nil)); len(m["lines"].([]any)) != 2 || m["lines"].([]any)[1] != "line4" {
		t.Errorf("logs?n=2: %v", m)
	}
	if m := jsonOf(t, soundDo(s.Handler(), a.cookie, "GET", "/api/logs?n=0", nil, nil)); len(m["lines"].([]any)) != 5 {
		t.Errorf("logs?n=0: %v", m)
	}
}

// ---- Home Assistant API: token, test, entities, discovery ----

// haWith is the test's API with a Home Assistant answer at URL: a token
// file with tok, the config pointing at it (plain http allowed).
func (a *apiTest) haWith(t *testing.T, url, tok string) {
	t.Helper()
	if err := a.ha.Cfg.Update(func(c *config.Config) { c.HA.URL = url; c.HA.AllowHTTP = true }); err != nil {
		t.Fatal(err)
	}
	if err := a.ha.SetToken(tok); err != nil {
		t.Fatal(err)
	}
}

func TestHARoutes(t *testing.T) {
	f := &fakeAPI{found: []map[string]any{{"name": "Home", "url": "http://ha:8123"}}}
	a := newAPITest(t, f)
	// nothing set: token_set and configured false; discovery without the backend: an empty list
	if m := jsonOf(t, a.req(t, "GET", "/api/ha", "")); m["token_set"] != false || m["configured"] != false {
		t.Errorf("ha: %v", m)
	}
	// the token: stored trimmed, bad ones refused, "" removes
	w := a.req(t, "POST", "/api/ha/token", `{"token":"  abc123  "}`)
	wantCode(t, w, http.StatusOK, "token")
	if m := jsonOf(t, w); m["token_set"] != true {
		t.Errorf("token answer: %v", m)
	}
	if b, err := os.ReadFile(a.ha.TokenPath); err != nil || string(b) != "abc123\n" {
		t.Errorf("token file %q %v", b, err)
	}
	if fi, _ := os.Stat(a.ha.TokenPath); fi != nil && fi.Mode().Perm() != 0o600 {
		t.Errorf("token file mode %v", fi.Mode())
	}
	w = a.req(t, "POST", "/api/ha/token", `{"token":"a b"}`)
	wantCode(t, w, http.StatusBadRequest, "token with a space")
	if b, _ := os.ReadFile(a.ha.TokenPath); string(b) != "abc123\n" {
		t.Errorf("a refused token changed the file: %q", b)
	}
	w = soundDo(a.h, a.cookie, "POST", "/api/ha/token", &endlessReader{}, nil)
	wantCode(t, w, http.StatusBadRequest, "oversize token")
	// the test call: the backend's error shapes
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Header.Get("Authorization") != "Bearer abc123":
			w.WriteHeader(http.StatusUnauthorized)
		case r.URL.Path == "/api/":
			io.WriteString(w, `{"message":"API running."}`)
		case r.URL.Path == "/api/states":
			io.WriteString(w, `[{"entity_id":"weather.b","state":"sunny","attributes":{"friendly_name":"Beta"}},
			 {"entity_id":"light.x","state":"on","attributes":{}}, {"entity_id":"weather.a","state":"rainy","attributes":{}}]`)
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	a.haWith(t, srv.URL, "abc123")
	if m := jsonOf(t, a.req(t, "GET", "/api/ha", "")); m["token_set"] != true || m["configured"] != true {
		t.Errorf("ha configured: %v", m)
	}
	if m := jsonOf(t, a.req(t, "POST", "/api/ha/test", "")); m["ok"] != true {
		t.Errorf("test ok: %v", m)
	}
	// entities: sorted by name, filtered by domain, the state kept
	m := jsonOf(t, a.req(t, "GET", "/api/ha/entities?domain=weather", ""))
	es, _ := m["entities"].([]any)
	if len(es) != 2 || es[0].(map[string]any)["id"] != "weather.b" || es[0].(map[string]any)["name"] != "Beta" || es[1].(map[string]any)["id"] != "weather.a" || es[1].(map[string]any)["state"] != "rainy" {
		t.Errorf("entities: %v", m)
	}
	// a refused token: ok false with the message, 200 (the page shows it)
	a.ha.SetToken("wrong")
	w = a.req(t, "POST", "/api/ha/test", "")
	wantCode(t, w, http.StatusOK, "test refused")
	if m := jsonOf(t, w); m["ok"] != false || !strings.Contains(m["error"].(string), "rejected the token (401)") || m["fingerprint"] != nil {
		t.Errorf("test refused: %v", m)
	}
	// unreachable: entities 502
	a.haWith(t, "http://127.0.0.1:1", "abc123")
	w = a.req(t, "GET", "/api/ha/entities", "")
	wantCode(t, w, http.StatusBadGateway, "entities unreachable")
	if !strings.Contains(w.Body.String(), `"error":`) {
		t.Errorf("entities 502: %s", w.Body)
	}
	// an untrusted certificate: ok false with its fingerprint and subject to pin
	tls := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { io.WriteString(w, `{}`) }))
	defer tls.Close()
	a.haWith(t, tls.URL, "abc123")
	w = a.req(t, "POST", "/api/ha/test", "")
	wantCode(t, w, http.StatusOK, "cert")
	m = jsonOf(t, w)
	sum := sha256.Sum256(tls.Certificate().Raw)
	if m["ok"] != false || m["fingerprint"] != hex.EncodeToString(sum[:]) || !strings.Contains(m["subject"].(string), "Acme") {
		t.Errorf("cert error: %v", m)
	}
	// not set up: the fixed message, 200
	a.ha.SetToken("")
	w = a.req(t, "POST", "/api/ha/test", "")
	if m = jsonOf(t, w); m["ok"] != false || !strings.HasPrefix(m["error"].(string), haapi.ErrNotConfigured.Error()) {
		t.Errorf("not configured: %v", m)
	}
	// discovery
	if m = jsonOf(t, a.req(t, "GET", "/api/ha/discover", "")); len(m["found"].([]any)) != 1 {
		t.Errorf("discover: %v", m)
	}
	a2 := newAPITest(t, &fakeRadio{})
	if m = jsonOf(t, a2.req(t, "GET", "/api/ha/discover", "")); len(m["found"].([]any)) != 0 {
		t.Errorf("discover without the backend: %v", m)
	}
}

// ---- alarms: the list, a save, a skip ----

func TestAlarmRoutes(t *testing.T) {
	list := map[string]any{"alarms": []map[string]any{{"time": "07:00", "enabled": true}}, "profiles": []any{}}
	var got string
	f := &fakeAPI{alarms: list, alarmOp: func(op string, arg any) error {
		got = op
		if raw, ok := arg.(json.RawMessage); ok {
			got += " " + string(raw)
		}
		return nil
	}}
	a := newAPITest(t, f)
	if m := jsonOf(t, a.req(t, "GET", "/api/alarms", "")); m["alarms"] == nil {
		t.Errorf("alarms: %v", m)
	}
	// a save: the raw body as it was (the clock validates it), the list back
	w := a.req(t, "POST", "/api/alarms", `{"alarms": [{"time": "07:30"}], "extra": 1}`)
	wantCode(t, w, http.StatusOK, "save")
	if got != `set {"alarms": [{"time": "07:30"}], "extra": 1}` || !strings.Contains(w.Body.String(), `"07:00"`) {
		t.Errorf("the backend got %s; answer %s", got, w.Body)
	}
	w = soundDo(a.h, a.cookie, "POST", "/api/alarms", &endlessReader{}, nil)
	wantCode(t, w, http.StatusBadRequest, "oversize alarms")
	f.alarmOp = func(string, any) error { return errors.New("alarm 2: no such sound") }
	w = a.req(t, "POST", "/api/alarms", `{"alarms": []}`)
	wantCode(t, w, http.StatusBadRequest, "save refused")
	// skip: id and flag through, the list back
	got = ""
	f.alarmOp = func(op string, arg any) error {
		got = fmt.Sprintf("%s %v", op, arg)
		return nil
	}
	a.req(t, "POST", "/api/alarms/skip", `{"id":"a1","skip":true}`)
	if got != "skip [a1 true]" {
		t.Errorf("skip: the backend got %s", got)
	}
	f.alarmOp = func(string, any) error { return errors.New("no such alarm") }
	wantCode(t, a.req(t, "POST", "/api/alarms/skip", `{"id":"nope"}`), http.StatusBadRequest, "skip refused")
	// without the backend
	a2 := newAPITest(t, &fakeRadio{})
	for _, m := range []string{"GET", "POST"} {
		wantCode(t, a2.req(t, m, "/api/alarms", `{}`), http.StatusNotFound, m+" alarms without the backend")
	}
	wantCode(t, a2.req(t, "POST", "/api/alarms/skip", `{}`), http.StatusNotFound, "skip without the backend")
}

// ---- sleep sounds and timer ----

func TestSleepRoutes(t *testing.T) {
	st := map[string]any{"sound": "", "sounds": []map[string]string{{"id": "rain", "name": "Rain"}}, "timer_left": 0,
		"timer_total": 0, "timer_choices": []int{15, 30, 60}}
	f := &fakeAPI{sleep: st}
	a := newAPITest(t, f)
	if m := jsonOf(t, a.req(t, "GET", "/api/sleep", "")); m["sound"] != "" || len(m["timer_choices"].([]any)) != 3 {
		t.Errorf("sleep: %v", m)
	}
	// a sound: "" stops; the state back
	if m := jsonOf(t, a.req(t, "POST", "/api/sleep", `{"sound":"rain"}`)); m["sounds"] == nil {
		t.Errorf("sleep sound answer: %v", m)
	}
	a.req(t, "POST", "/api/sleep", `{"sound":""}`)
	if strings.Join(f.gotSound, ",") != "rain," {
		t.Errorf("sounds: %q", f.gotSound)
	}
	// a timer: minutes, 0 cancels; both in one call
	a.req(t, "POST", "/api/sleep", `{"timer":30}`)
	a.req(t, "POST", "/api/sleep", `{"timer":0}`)
	a.req(t, "POST", "/api/sleep", `{"sound":"rain","timer":45}`)
	if f.gotSound[len(f.gotSound)-1] != "rain" || len(f.gotTimers) != 3 || f.gotTimers[2] != 45 {
		t.Errorf("timers: %v", f.gotTimers)
	}
	// an empty object: nothing asked, the state back
	n := len(f.gotTimers) + len(f.gotSound)
	jsonOf(t, a.req(t, "POST", "/api/sleep", `{}`))
	if len(f.gotTimers)+len(f.gotSound) != n {
		t.Error("an empty object changed something")
	}
	// a refusal: 400 with the clock's message
	f.sleepErr = errors.New("no such sleep sound")
	w := a.req(t, "POST", "/api/sleep", `{"sound":"x"}`)
	wantCode(t, w, http.StatusBadRequest, "sound refused")
	if !strings.Contains(w.Body.String(), "no such sleep sound") {
		t.Errorf("sound refused: %s", w.Body)
	}
	// a sound with a refused timer: the whole request is refused before the
	// sound starts (it used to keep the sound and answer 400)
	f.sleepErr = nil
	f.timerErr = errors.New("sleep timer: 0-720 minutes")
	n = len(f.gotSound)
	w = a.req(t, "POST", "/api/sleep", `{"sound":"rain","timer":999}`)
	wantCode(t, w, http.StatusBadRequest, "timer refused")
	if !strings.Contains(w.Body.String(), "0-720") {
		t.Errorf("timer refused: %s", w.Body)
	}
	if len(f.gotSound) != n {
		t.Errorf("the sound started although the timer was refused: %q", f.gotSound[n:])
	}
	f.timerErr = nil
	// the body's limit: 4 KB, read with MaxBytesReader (a body over it that
	// is JSON so far is 413, not cut short and failed as JSON)
	w = soundDo(a.h, a.cookie, "POST", "/api/sleep", strings.NewReader(`{"sound":"`+strings.Repeat("a", 5000)+`"}`), nil)
	wantCode(t, w, http.StatusRequestEntityTooLarge, "oversize sleep")
	// without the backend
	a2 := newAPITest(t, &fakeRadio{})
	for _, m := range []string{"GET", "POST"} {
		wantCode(t, a2.req(t, m, "/api/sleep", `{}`), http.StatusNotFound, m+" sleep without the backend")
	}
}

// ---- the USB socket: status, mode, files, art, meta, play, skip, pause, opts ----

func TestUSBRoutes(t *testing.T) {
	dir := t.TempDir()
	os.WriteFile(filepath.Join(dir, "a.flac"), []byte("fLaC0123456789"), 0o644)
	os.WriteFile(filepath.Join(dir, "cover.jpg"), []byte("\xff\xd8jpeg"), 0o644)
	st := map[string]any{"mode": "host", "device": "sda1", "mounted": true, "switching": false, "adb": true}
	lib := map[string]any{"scanning": false, "tracks": []map[string]any{{"title": "Song", "path": "/a.flac"}}}
	var gotMode *bool
	f := &fakeAPI{usb: st, drive: dir, library: lib, art: []byte("\xff\xd8jpeg"), artMime: "image/jpeg",
		meta:    map[string]any{"path": "/a.flac", "title": "Song", "duration": 180.5},
		files:   map[string]any{"entries": []map[string]any{{"name": "a.flac", "dir": false}}},
		usbMode: func(host bool) error { gotMode = &host; return nil }}
	a := newAPITest(t, f)
	if m := jsonOf(t, a.req(t, "GET", "/api/usb", "")); m["mode"] != "host" || m["mounted"] != true {
		t.Errorf("usb: %v", m)
	}
	// the mode: host true or false, the status back; a refusal 409 (a switch in progress)
	w := a.req(t, "POST", "/api/usb/mode", `{"host":false}`)
	wantCode(t, w, http.StatusOK, "mode")
	if gotMode == nil || *gotMode || !strings.Contains(w.Body.String(), `"mode":"host"`) {
		t.Errorf("mode: %v %s", gotMode, w.Body)
	}
	f.usbMode = func(bool) error { return errors.New("the socket is switching") }
	wantCode(t, a.req(t, "POST", "/api/usb/mode", `{"host":true}`), http.StatusConflict, "mode refused")
	// the library: brief or full, plain or gzipped as asked
	w = a.req(t, "GET", "/api/usb/library?brief=1", "")
	if f.gotFull == nil || *f.gotFull || !strings.Contains(w.Body.String(), `"tracks"`) || w.Header().Get("Content-Encoding") != "" {
		t.Errorf("brief: full=%v %s", f.gotFull, w.Body)
	}
	w = soundDo(a.h, a.cookie, "GET", "/api/usb/library", nil, func(r *http.Request) { r.Header.Set("Accept-Encoding", "gzip") })
	if f.gotFull == nil || !*f.gotFull || w.Header().Get("Content-Encoding") != "gzip" || w.Header().Get("Content-Type") != "application/json" {
		t.Errorf("full gzipped: full=%v %q %q", f.gotFull, w.Header().Get("Content-Encoding"), w.Header().Get("Content-Type"))
	} else {
		zr, err := gzip.NewReader(bytes.NewReader(w.Body.Bytes()))
		if err != nil {
			t.Fatal(err)
		}
		var m map[string]any
		if json.NewDecoder(zr).Decode(&m) != nil || m["scanning"] != false {
			t.Errorf("gzipped library: %v", m)
		}
	}
	// art: the bytes with their type; the size is the thumbnail's side
	w = a.req(t, "GET", "/api/usb/art?path=/a.flac&size=64", "")
	if w.Code != 200 || w.Header().Get("Content-Type") != "image/jpeg" || w.Body.String() != "\xff\xd8jpeg" || f.gotArt[0] != "/a.flac" || f.gotArt[1] != 64 {
		t.Errorf("art: %d %q %q %v", w.Code, w.Header().Get("Content-Type"), w.Body, f.gotArt)
	}
	a.req(t, "GET", "/api/usb/art?path=/a.flac", "")
	if f.gotArt[1] != 0 { // no size: the backend's default
		t.Errorf("art size: %v", f.gotArt)
	}
	// meta: the tags for the browser's player
	if m := jsonOf(t, a.req(t, "GET", "/api/usb/meta?path=/a.flac", "")); m["duration"] != 180.5 || m["title"] != "Song" {
		t.Errorf("meta: %v", m)
	}
	f.meta = nil
	wantCode(t, a.req(t, "GET", "/api/usb/meta?path=/nope.flac", ""), http.StatusNotFound, "meta unknown")
	// a folder's listing; a bad folder 400
	w = a.req(t, "GET", "/api/usb/files?path=/Music", "")
	if !strings.Contains(w.Body.String(), `"entries"`) || f.gotFiles[0] != "/Music" {
		t.Errorf("files: %s %v", w.Body, f.gotFiles)
	}
	f.files = nil
	wantCode(t, a.req(t, "GET", "/api/usb/files?path=/nope", ""), http.StatusBadRequest, "files unknown")
	// play: the path and the queue
	var gotPath string
	var gotQueue []string
	f.usbPlay = func(p string, q []string) error { gotPath, gotQueue = p, q; return nil }
	if m := jsonOf(t, a.req(t, "POST", "/api/usb/play", `{"path":"/a.flac","queue":["/b.flac","/c.flac"]}`)); m["ok"] != true {
		t.Errorf("play: %v", m)
	}
	if gotPath != "/a.flac" || strings.Join(gotQueue, ",") != "/b.flac,/c.flac" {
		t.Errorf("play: %q %v", gotPath, gotQueue)
	}
	f.usbPlay = func(string, []string) error { return errors.New("not an audio file") }
	wantCode(t, a.req(t, "POST", "/api/usb/play", `{"path":"/x.txt"}`), http.StatusBadRequest, "play refused")
	w = soundDo(a.h, a.cookie, "POST", "/api/usb/play", &endlessReader{}, nil)
	wantCode(t, w, http.StatusBadRequest, "oversize play") // 4 MB
	// skip: only 1 or -1 reach the clock; its refusal 409
	var gotSteps []int
	f.skip = func(steps int) error { gotSteps = append(gotSteps, steps); return nil }
	for _, s := range []string{`{"steps":1}`, `{"steps":-1}`, `{"steps":0}`, `{"steps":2}`, `{"steps":-2}`} {
		a.req(t, "POST", "/api/usb/skip", s)
	}
	if len(gotSteps) != 2 || gotSteps[0] != 1 || gotSteps[1] != -1 {
		t.Errorf("steps that reached the clock: %v", gotSteps)
	}
	f.skip = func(int) error { return errors.New("nothing is playing from the drive") }
	wantCode(t, a.req(t, "POST", "/api/usb/skip", `{"steps":1}`), http.StatusConflict, "skip refused")
	// pause: on and off; 409 when nothing plays
	var gotPause []bool
	f.pause = func(on bool) error { gotPause = append(gotPause, on); return nil }
	jsonOf(t, a.req(t, "POST", "/api/usb/pause", `{"paused":true}`))
	jsonOf(t, a.req(t, "POST", "/api/usb/pause", `{"paused":false}`))
	if len(gotPause) != 2 || !gotPause[0] || gotPause[1] {
		t.Errorf("pause: %v", gotPause)
	}
	f.pause = func(bool) error { return errors.New("nothing is paused") }
	wantCode(t, a.req(t, "POST", "/api/usb/pause", `{"paused":false}`), http.StatusConflict, "pause refused")
	// options: shuffle and repeat, each optional; nothing at all 400
	var gotShuffle []*bool
	var gotRepeat []*string
	f.opts = func(sh *bool, rp *string) error {
		gotShuffle = append(gotShuffle, sh)
		gotRepeat = append(gotRepeat, rp)
		return nil
	}
	jsonOf(t, a.req(t, "POST", "/api/usb/opts", `{"shuffle":true}`))
	jsonOf(t, a.req(t, "POST", "/api/usb/opts", `{"repeat":"all"}`))
	if len(gotShuffle) != 2 || gotShuffle[0] == nil || !*gotShuffle[0] || gotShuffle[1] != nil || *gotRepeat[1] != "all" || gotRepeat[0] != nil {
		t.Errorf("opts: %v %v", gotShuffle, gotRepeat)
	}
	w = a.req(t, "POST", "/api/usb/opts", `{}`)
	wantCode(t, w, http.StatusBadRequest, "nothing to set")
	if !strings.Contains(w.Body.String(), "nothing to set") {
		t.Errorf("opts empty: %s", w.Body)
	}
	f.opts = func(*bool, *string) error { return errors.New("repeat must be off, all or one") }
	wantCode(t, a.req(t, "POST", "/api/usb/opts", `{"repeat":"x"}`), http.StatusBadRequest, "opts refused")
	// without the backend: 404 on every usb route
	a2 := newAPITest(t, &fakeRadio{})
	for _, r := range []struct{ m, p string }{{"GET", "/api/usb"}, {"POST", "/api/usb/mode"}, {"GET", "/api/usb/library"}, {"GET", "/api/usb/art"},
		{"GET", "/api/usb/meta"}, {"GET", "/api/usb/files"}, {"POST", "/api/usb/play"}, {"POST", "/api/usb/skip"}, {"POST", "/api/usb/pause"}, {"POST", "/api/usb/opts"}} {
		wantCode(t, a2.req(t, r.m, r.p, `{}`), http.StatusNotFound, r.m+" "+r.p+" without the backend")
	}
}

// ---- the radio panel: status and the ops ----

func TestRadioRoutes(t *testing.T) {
	st := map[string]any{"stick": "RTL2838", "found": true, "playing": 91_200_000, "searching": false, "progress": 0,
		"error": "", "name": "Radio X", "stereo": true, "speaker": true, "listeners": 1, "band": []int{87_500_000, 108_000_000},
		"stations": []map[string]any{{"hz": 91_200_000, "name": "Radio X"}}, "favs": []int{91_200_000}, "stream": "/radio/t.flac"}
	var ops []string
	f := &fakeAPI{radio: st, token: "t", radioOp: func(op string, arg any) error {
		ops = append(ops, fmt.Sprintf("%s %v", op, arg))
		return nil
	}}
	a := newAPITest(t, f)
	if m := jsonOf(t, a.req(t, "GET", "/api/radio", "")); m["playing"] != float64(91_200_000) || m["found"] != true {
		t.Errorf("radio: %v", m)
	}
	// play: hz, to the speaker or to the listeners only; the state back
	w := a.req(t, "POST", "/api/radio/play", `{"hz":91200000}`)
	if !strings.Contains(w.Body.String(), `"stations"`) {
		t.Errorf("play answer: %s", w.Body)
	}
	a.req(t, "POST", "/api/radio/play", `{"hz":91200000,"speaker":false}`)
	a.req(t, "POST", "/api/radio/stop", "")
	a.req(t, "POST", "/api/radio/search", "")
	a.req(t, "POST", "/api/radio/favs", `{"favs":[91200000,93200000]}`)
	a.req(t, "POST", "/api/radio/newlink", "")
	if strings.Join(ops, " | ") != "play 91200000 | retune 91200000 | stop <nil> | search <nil> | favs [91200000 93200000]" || !f.renewed {
		t.Errorf("ops: %v renewed %v", ops, f.renewed)
	}
	// the stream link is in the state; the token itself is renewed by newlink
	if w = a.req(t, "POST", "/api/radio/bogus", ""); w.Code != http.StatusNotFound || !strings.Contains(w.Body.String(), "unknown radio action") {
		t.Errorf("unknown op: %d %s", w.Code, w.Body)
	}
	// refusals: the clock's message, 400
	f.radioOp = func(op string, _ any) error { return errors.New("the stick is not plugged in") }
	f.favsErr = errors.New("too many favourites")
	for _, r := range []struct{ p, b string }{{"play", `{"hz":1}`}, {"search", ""}, {"favs", `{"favs":[1]}`}} {
		w = a.req(t, "POST", "/api/radio/"+r.p, r.b)
		wantCode(t, w, http.StatusBadRequest, r.p+" refused")
		if !strings.Contains(w.Body.String(), `"error":`) {
			t.Errorf("%s refused: %s", r.p, w.Body)
		}
	}
	// without the backend
	a2 := newAPITest(t, &fakeRadio{})
	wantCode(t, a2.req(t, "GET", "/api/radio", ""), http.StatusNotFound, "radio without the backend")
	wantCode(t, a2.req(t, "POST", "/api/radio/play", `{"hz":1}`), http.StatusNotFound, "play without the backend")
	// HEAD on the stream link: the headers only
	f2 := &fakeAPI{token: "t"}
	s := &Server{Backend: f2, Log: slog.New(slog.NewTextHandler(io.Discard, nil))}
	w = soundDo(s.Handler(), nil, "HEAD", "/radio/t.wav", nil, nil)
	if w.Code != 200 || w.Header().Get("Content-Type") != "audio/wav" || w.Body.Len() != 0 {
		t.Errorf("HEAD stream: %d %q %q", w.Code, w.Header().Get("Content-Type"), w.Body)
	}
	w = soundDo(s.Handler(), nil, "GET", "/radio/t.flac?mhz=x", nil, nil)
	wantCode(t, w, http.StatusBadRequest, "bad mhz")
}

// ---- wake word models, clocks, wake history ----

func TestWakeModelsRoutes(t *testing.T) {
	models := map[string]any{"models": []map[string]any{{"id": "hey_luna", "phrase": "Hey Luna", "cutoff": 0.7, "source": "", "ha": false, "size": 1234, "active": true}},
		"active": []string{"hey_luna"}, "max_active": 2}
	f := &fakeAPI{models: models, clocks: []map[string]any{{"id": "clock", "name": "Kitchen", "version": "1.7.20", "self": true}},
		wake: map[string]any{"events": []any{}, "sensitivity": "medium"}}
	a := newAPITest(t, f)
	if m := jsonOf(t, a.req(t, "GET", "/api/wake/models", "")); m["max_active"] != float64(2) || m["models"].([]any)[0].(map[string]any)["active"] != true {
		t.Errorf("models: %v", m)
	}
	// an upload: the manifest and the model as sent, with the form's id and source
	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	fw, _ := mw.CreateFormFile("manifest", "hey_luna.json")
	fw.Write([]byte(`{" wake_word": "hey luna"}`))
	fw, _ = mw.CreateFormFile("model", "hey_luna.tflite")
	fw.Write([]byte("TFL3model bytes"))
	mw.WriteField("id", "hey_luna")
	mw.WriteField("source", "https://example.com/hey_luna.json")
	mw.Close()
	w := soundDo(a.h, a.cookie, "POST", "/api/wake/models", &buf, func(r *http.Request) { r.Header.Set("Content-Type", mw.FormDataContentType()) })
	wantCode(t, w, http.StatusOK, "upload")
	if len(f.installed) != 1 {
		t.Fatalf("upload: %s", w.Body)
	}
	got := f.installed[0].([]any)
	if got[0] != "hey_luna" || string(got[1].([]byte)) != `{" wake_word": "hey luna"}` || string(got[2].([]byte)) != "TFL3model bytes" || got[3] != "https://example.com/hey_luna.json" {
		t.Errorf("the backend got %v", got)
	}
	if !strings.Contains(w.Body.String(), `"max_active":2`) {
		t.Errorf("upload answer: %s", w.Body)
	}
	// a missing file, a body that isn't multipart, a refusal, and the limit (3 MB)
	buf.Reset()
	mw = multipart.NewWriter(&buf)
	mw.WriteField("id", "x")
	mw.Close()
	w = soundDo(a.h, a.cookie, "POST", "/api/wake/models", &buf, func(r *http.Request) { r.Header.Set("Content-Type", mw.FormDataContentType()) })
	wantCode(t, w, http.StatusBadRequest, "no files")
	if !strings.Contains(w.Body.String(), "missing manifest file") {
		t.Errorf("missing manifest: %s", w.Body)
	}
	f.modelErr = errors.New("model: not a microWakeWord model")
	buf.Reset()
	mw = multipart.NewWriter(&buf)
	fw, _ = mw.CreateFormFile("manifest", "m.json")
	fw.Write([]byte("{}"))
	fw, _ = mw.CreateFormFile("model", "m.tflite")
	fw.Write([]byte("x"))
	mw.Close()
	w = soundDo(a.h, a.cookie, "POST", "/api/wake/models", &buf, func(r *http.Request) { r.Header.Set("Content-Type", mw.FormDataContentType()) })
	wantCode(t, w, http.StatusBadRequest, "upload refused")
	if !strings.Contains(w.Body.String(), "not a microWakeWord model") {
		t.Errorf("upload refused: %s", w.Body)
	}
	n := len(f.installed)
	w = soundDo(a.h, a.cookie, "POST", "/api/wake/models", &endlessReader{}, func(r *http.Request) {
		r.Header.Set("Content-Type", "multipart/form-data; boundary=x")
	})
	wantCode(t, w, http.StatusBadRequest, "oversize upload")
	if len(f.installed) != n {
		t.Error("an oversize upload reached the backend")
	}
	// delete: the id from the path; a refusal 400
	f.modelErr = nil
	a.req(t, "DELETE", "/api/wake/models/hey_luna", "")
	if got := f.installed[len(f.installed)-1].([]any); got[0] != "hey_luna" {
		t.Errorf("delete: %v", got)
	}
	f.modelErr = errors.New("the model is in use")
	w = a.req(t, "DELETE", "/api/wake/models/hey_luna", "")
	wantCode(t, w, http.StatusBadRequest, "delete refused")
	// clocks and wake history
	if m := jsonOf(t, a.req(t, "GET", "/api/clocks", "")); m["clocks"].([]any)[0].(map[string]any)["self"] != true {
		t.Errorf("clocks: %v", m)
	}
	if m := jsonOf(t, a.req(t, "GET", "/api/wake/history", "")); m["sensitivity"] != "medium" {
		t.Errorf("history: %v", m)
	}
	// without the backend
	a2 := newAPITest(t, &fakeRadio{})
	if m := jsonOf(t, a2.req(t, "GET", "/api/clocks", "")); len(m["clocks"].([]any)) != 0 {
		t.Errorf("clocks without the backend: %v", m)
	}
	wantCode(t, a2.req(t, "GET", "/api/wake/history", ""), http.StatusNotFound, "history without the backend")
	for _, r := range []struct{ m, p string }{{"GET", "/api/wake/models"}, {"POST", "/api/wake/models"}, {"DELETE", "/api/wake/models/x"}} {
		wantCode(t, a2.req(t, r.m, r.p, `{}`), http.StatusNotFound, r.m+" "+r.p+" without the backend")
	}
}

// ---- updates: status, upload, install, cancel, revert, check, download, dismiss ----

func TestUpdateRoutes(t *testing.T) {
	st := map[string]any{"version": "1.7.20", "trial": "", "failed": "", "last": "1.7.19 1.7.20 2026-12-01T10:00:00Z", "go": "go1.27", "keys": []string{"k"},
		"prev": "1.7.19", "online": map[string]any{"enabled": true, "checking": false}}
	f := &fakeAPI{update: st}
	a := newAPITest(t, f)
	if m := jsonOf(t, a.req(t, "GET", "/api/update", "")); m["version"] != "1.7.20" || m["prev"] != "1.7.19" || m["keys"] == nil {
		t.Errorf("update: %v", m)
	}
	// an upload: the body as the package, streamed; the status back
	w := soundDo(a.h, a.cookie, "POST", "/api/update/upload", strings.NewReader("the package bytes"), nil)
	wantCode(t, w, http.StatusOK, "upload")
	if string(f.gotPkg) != "the package bytes" || !strings.Contains(w.Body.String(), `"prev":"1.7.19"`) {
		t.Errorf("upload: %q %s", f.gotPkg, w.Body)
	}
	if f.pkgSize != int64(len("the package bytes")) {
		t.Errorf("the clock was told %d bytes", f.pkgSize)
	}
	// a refused package: 400 with the clock's message
	f.upErr = errors.New("signature: no trusted key signed this package")
	w = a.req(t, "POST", "/api/update/upload", "x")
	wantCode(t, w, http.StatusBadRequest, "upload refused")
	if !strings.Contains(w.Body.String(), "no trusted key") {
		t.Errorf("upload refused: %s", w.Body)
	}
	// the limit: the reader the clock gets ends at 32 MB, and the upload is
	// refused as too large (413, not a bad request), before anything is read
	// when the length already says so
	f.upErr = nil
	w = soundDo(a.h, a.cookie, "POST", "/api/update/upload", &endlessReader{}, func(r *http.Request) {
		// the fake reads it all: the cut is the reader's MaxBytesError
	})
	wantCode(t, w, http.StatusRequestEntityTooLarge, "oversize upload")
	if int64(len(f.gotPkg)) != 32<<20 {
		t.Errorf("the clock got %d bytes, want the limit", len(f.gotPkg))
	}
	f.gotPkg = nil
	w = soundDo(a.h, a.cookie, "POST", "/api/update/upload", strings.NewReader("x"), func(r *http.Request) {
		r.ContentLength = 33 << 20
	})
	wantCode(t, w, http.StatusRequestEntityTooLarge, "upload whose length is over the limit")
	if f.gotPkg != nil {
		t.Errorf("an upload over the limit reached the clock: %d bytes", len(f.gotPkg))
	}
	// install: the downgrade flag; cancel, revert, check, download, dismiss
	f.upErr = nil
	w = a.req(t, "POST", "/api/update/install", `{"allow_downgrade":true}`)
	wantCode(t, w, http.StatusOK, "install")
	if len(f.downgrade) != 1 || !f.downgrade[0] || f.upCalls[0] != "install" {
		t.Errorf("install: %v %v", f.downgrade, f.upCalls)
	}
	for _, op := range []string{"cancel", "revert", "check", "download", "dismiss"} {
		w = a.req(t, "POST", "/api/update/"+op, "")
		wantCode(t, w, http.StatusOK, op)
		if !strings.Contains(w.Body.String(), `"version":"1.7.20"`) {
			t.Errorf("%s answer: %s", op, w.Body)
		}
	}
	if strings.Join(f.upCalls, ",") != "install,cancel,revert,check,download,dismiss" {
		t.Errorf("calls: %v", f.upCalls)
	}
	f.upErr = errors.New("the check is off")
	for _, op := range []string{"install", "revert", "check", "download", "dismiss"} {
		w = a.req(t, "POST", "/api/update/"+op, "")
		wantCode(t, w, http.StatusBadRequest, op+" refused")
	}
	// without the backend
	a2 := newAPITest(t, &fakeRadio{})
	for _, r := range []struct{ m, p string }{{"GET", "/api/update"}, {"POST", "/api/update/upload"}, {"POST", "/api/update/install"}, {"POST", "/api/update/cancel"},
		{"POST", "/api/update/revert"}, {"POST", "/api/update/check"}, {"POST", "/api/update/download"}, {"POST", "/api/update/dismiss"}} {
		wantCode(t, a2.req(t, r.m, r.p, "{}"), http.StatusNotFound, r.m+" "+r.p+" without the backend")
	}
}

// ---- SSH keys and DLNA ----

// The settings reset is one POST behind the login (TestRoutesNeedLogin
// covers the refusal): the backend's ResetSettings once, "restarting" back;
// its error is a 500 with the reason.
func TestResetRoute(t *testing.T) {
	f := &fakeAPI{}
	a := newAPITest(t, f)
	w := a.req(t, "POST", "/api/reset", "")
	wantCode(t, w, http.StatusOK, "reset")
	if m := jsonOf(t, w); m["ok"] != true || m["restarting"] != true {
		t.Errorf("answer: %v", m)
	}
	if f.resets != 1 {
		t.Errorf("ResetSettings called %d times", f.resets)
	}
	f.resetErr = errors.New("config.json: read-only")
	w = a.req(t, "POST", "/api/reset", "")
	wantCode(t, w, http.StatusInternalServerError, "reset that fails")
}

func TestSSHRoutes(t *testing.T) {
	st := map[string]any{"available": true, "enabled": true, "running": true, "host_key": "SHA256:abc", "keys": []map[string]any{
		{"type": "ssh-ed25519", "fingerprint": "SHA256:x", "comment": "me"}}, "max": 20}
	f := &fakeAPI{ssh: st, dlna: map[string]any{"running": true, "server": true, "renderer": false, "drive": true}}
	a := newAPITest(t, f)
	if m := jsonOf(t, a.req(t, "GET", "/api/ssh", "")); m["running"] != true || m["host_key"] != "SHA256:abc" || len(m["keys"].([]any)) != 1 {
		t.Errorf("ssh: %v", m)
	}
	// add, remove, on/off: each field alone, the status back
	for _, r := range []struct{ body, call string }{
		{`{"key":"ssh-ed25519 AAAA me"}`, "add ssh-ed25519 AAAA me"},
		{`{"remove":"SHA256:x"}`, "remove SHA256:x"},
		{`{"enabled":false}`, "enable"},
		{`{"enabled":true}`, "enable"},
		{`{"key":"ssh-ed25519 AAAA me","enabled":false}`, "add ssh-ed25519 AAAA me"}, // the first field wins
	} {
		w := a.req(t, "POST", "/api/ssh", r.body)
		wantCode(t, w, http.StatusOK, "ssh "+r.body)
		if !strings.Contains(w.Body.String(), `"host_key":"SHA256:abc"`) {
			t.Errorf("ssh answer: %s", w.Body)
		}
	}
	if strings.Join(f.sshCalls, " | ") != "add ssh-ed25519 AAAA me | remove SHA256:x | enable | enable | add ssh-ed25519 AAAA me" {
		t.Errorf("calls: %v", f.sshCalls)
	}
	w := a.req(t, "POST", "/api/ssh", `{"enabled":false,"remove":"x"}`) // the first field in the struct's order: remove
	if f.sshCalls[len(f.sshCalls)-1] != "remove x" {
		t.Errorf("remove before enabled: %v", f.sshCalls)
	}
	// nothing to do, bad JSON, oversize, a refusal
	w = a.req(t, "POST", "/api/ssh", `{}`)
	wantCode(t, w, http.StatusBadRequest, "nothing")
	if !strings.Contains(w.Body.String(), "key, remove or enabled") {
		t.Errorf("nothing: %s", w.Body)
	}
	w = soundDo(a.h, a.cookie, "POST", "/api/ssh", &endlessReader{}, nil)
	wantCode(t, w, http.StatusBadRequest, "oversize ssh")
	f.sshErr = errors.New("that key is already there")
	w = a.req(t, "POST", "/api/ssh", `{"key":"ssh-ed25519 AAAA me"}`)
	wantCode(t, w, http.StatusBadRequest, "ssh refused")
	if !strings.Contains(w.Body.String(), "already there") {
		t.Errorf("ssh refused: %s", w.Body)
	}
	// DLNA
	if m := jsonOf(t, a.req(t, "GET", "/api/dlna", "")); m["server"] != true || m["drive"] != true {
		t.Errorf("dlna: %v", m)
	}
	// without the backend
	a2 := newAPITest(t, &fakeRadio{})
	for _, r := range []struct{ m, p string }{{"GET", "/api/ssh"}, {"POST", "/api/ssh"}, {"GET", "/api/dlna"}} {
		wantCode(t, a2.req(t, r.m, r.p, "{}"), http.StatusNotFound, r.m+" "+r.p+" without the backend")
	}
}

// ---- face, processes, mic, captures, clips ----

func TestFaceProcsMicRoutes(t *testing.T) {
	f := &fakeAPI{face: map[string]any{"live": true, "a": []int{1, 2, 3, 4, 5, 6}, "b": []int{6, 5, 4, 3, 2, 1}, "brightness": 10,
		"leds": [][3]int{{255, 0, 0}}, "night_light": 0, "ms": 123, "moving": false},
		procs: map[string]any{"processes": []map[string]any{{"name": "clockd", "cpu": 2.5}}, "load": "0.1 0.2 0.3"},
		mic:   map[string]any{"peak_db": -20.5, "rms_db": -30.1, "clipped": false, "gain_db": 6, "muted": false, "fresh": true}}
	a := newAPITest(t, f)
	// the fields the page's picture and the TUI read
	m := jsonOf(t, a.req(t, "GET", "/api/face", ""))
	for _, k := range []string{"live", "a", "b", "brightness", "leds", "night_light", "ms", "moving"} {
		if _, ok := m[k]; !ok {
			t.Errorf("face: no %q in %v", k, m)
		}
	}
	if a6, ok := m["a"].([]any); !ok || len(a6) != 6 || m["leds"].([]any)[0].([]any)[0] != float64(255) {
		t.Errorf("face: %v", m)
	}
	m = jsonOf(t, a.req(t, "GET", "/api/mic", ""))
	for _, k := range []string{"peak_db", "rms_db", "clipped", "gain_db", "muted", "fresh"} {
		if _, ok := m[k]; !ok {
			t.Errorf("mic: no %q in %v", k, m)
		}
	}
	if m["peak_db"] != -20.5 || m["fresh"] != true {
		t.Errorf("mic: %v", m)
	}
	m = jsonOf(t, a.req(t, "GET", "/api/procs", ""))
	if m["load"] != "0.1 0.2 0.3" {
		t.Errorf("procs: %v", m)
	}
	// a capture: a WAV stream (the headers at the first byte), the seconds bounded
	var gotMax time.Duration
	f.capture = func(ctx context.Context, max time.Duration, w io.Writer, flush func()) error {
		gotMax = max
		w.Write([]byte("RIFF"))
		flush()
		return nil
	}
	w := a.req(t, "GET", "/api/capture?seconds=10", "")
	if w.Code != 200 || w.Header().Get("Content-Type") != "audio/wav" || w.Header().Get("Cache-Control") != "no-store" || gotMax != 10*time.Second {
		t.Errorf("capture: %d %q %v", w.Code, w.Header().Get("Content-Type"), gotMax)
	}
	if !strings.HasPrefix(w.Header().Get("Content-Disposition"), `attachment; filename="capture-`) || w.Body.String() != "RIFF" {
		t.Errorf("capture: %q %q", w.Header().Get("Content-Disposition"), w.Body)
	}
	a.req(t, "GET", "/api/capture", "")
	if gotMax != 1800*time.Second {
		t.Errorf("default seconds: %v", gotMax)
	}
	a.req(t, "GET", "/api/capture?seconds=9999", "")
	if gotMax != 1800*time.Second {
		t.Errorf("over the maximum: %v", gotMax)
	}
	a.req(t, "GET", "/api/capture?seconds=-5", "")
	if gotMax != 1800*time.Second {
		t.Errorf("negative: %v", gotMax)
	}
	// a capture that can't start: 409 with the clock's message, JSON (nothing was written)
	f.capture = func(context.Context, time.Duration, io.Writer, func()) error { return errors.New("microphone busy") }
	w = a.req(t, "GET", "/api/capture", "")
	wantCode(t, w, http.StatusConflict, "capture refused")
	if !strings.Contains(w.Body.String(), "microphone busy") || w.Header().Get("Content-Type") != "application/json" {
		t.Errorf("capture refused: %q %s", w.Header().Get("Content-Type"), w.Body)
	}
	// a clip: the file as WAV; unknown 404
	clip := filepath.Join(t.TempDir(), "a.wav")
	os.WriteFile(clip, []byte("RIFFclip"), 0o644)
	f.clipPath = clip
	w = a.req(t, "GET", "/api/clip?name=a", "")
	if w.Code != 200 || w.Header().Get("Content-Type") != "audio/wav" || w.Body.String() != "RIFFclip" {
		t.Errorf("clip: %d %q %q", w.Code, w.Header().Get("Content-Type"), w.Body)
	}
	f.clipPath = ""
	wantCode(t, a.req(t, "GET", "/api/clip?name=nope", ""), http.StatusNotFound, "clip unknown")
	// without the backend
	a2 := newAPITest(t, &fakeRadio{})
	for _, p := range []string{"/api/face", "/api/procs", "/api/capture", "/api/clip?name=a", "/api/mic"} {
		wantCode(t, a2.req(t, "GET", p, ""), http.StatusNotFound, p+" without the backend")
	}
}

// ---- Wi-Fi: the wpa_supplicant answers through the manager's Exec ----

// wpa answers like wpa_cli: a status, two saved networks (one current) and a
// successful change.
func wpa(args ...string) (string, error) {
	switch args[0] {
	case "status":
		return "wpa_state=COMPLETED\nssid=home\nid=0\nip_address=192.0.2.58\nfreq=2412\n", nil
	case "signal_poll":
		return "RSSI=-52\n", nil
	case "list_networks":
		return "network id / ssid / bssid / flags\n0	home		[CURRENT]\n1	cabin		\n", nil
	case "scan", "scan_results", "remove_network", "save_config", "enable_network", "select_network", "set_network":
		return "OK\n", nil
	}
	return "FAIL", errors.New("wpa_supplicant " + args[0] + ": FAIL")
}

func TestWifiRoutes(t *testing.T) {
	a := newAPITest(t, &fakeAPI{})
	// no wpa_supplicant: 502 with the manager's message
	w := a.req(t, "GET", "/api/wifi", "")
	wantCode(t, w, http.StatusBadGateway, "wifi down")
	if !strings.Contains(w.Body.String(), "wpa_supplicant") || !strings.Contains(w.Body.String(), `"error":`) {
		t.Errorf("wifi down: %s", w.Body)
	}
	wantCode(t, a.req(t, "POST", "/api/wifi/scan", ""), http.StatusBadGateway, "scan down")
	wantCode(t, a.req(t, "POST", "/api/wifi/switch?id=1", ""), http.StatusBadRequest, "switch down")
	wantCode(t, a.req(t, "POST", "/api/wifi/forget?id=1", ""), http.StatusBadRequest, "forget down")
	// a scan that runs out of time: the context's error, 502
	a.wifi.Exec = func(args ...string) (string, error) {
		if args[0] == "scan" {
			return "ok", nil
		}
		return "", errors.New("FAIL-BUSY")
	}
	r := httptest.NewRequest("POST", "/api/wifi/scan", nil)
	r.Host = "10.0.0.219"
	r.AddCookie(a.cookie)
	ctx, cancel := context.WithTimeout(r.Context(), 200*time.Millisecond)
	defer cancel()
	wr := httptest.NewRecorder()
	a.h.ServeHTTP(wr, r.WithContext(ctx))
	wantCode(t, wr, http.StatusBadGateway, "scan timeout")
	// wpa_supplicant answering: the status and the saved networks. The
	// manager runs a change on its own goroutine, so the record is locked.
	var mu sync.Mutex
	var cmds []string
	record, seen := func(args []string) {
		mu.Lock()
		defer mu.Unlock()
		cmds = append(cmds, strings.Join(args, " "))
	}, func() string {
		mu.Lock()
		defer mu.Unlock()
		return strings.Join(cmds, "\n")
	}
	a.wifi.Exec = func(args ...string) (string, error) {
		record(args)
		if args[0] == "scan" {
			return "", errors.New("FAIL-BUSY") // a scan is already running
		}
		if args[0] == "scan_results" {
			return "bssid / frequency / signal level / flags / ssid\n00:11:22:33:44:55	2412	-45	[WPA2-PSK-CCMP]	home\n00:11:22:33:44:66	2437	-70	[ESS]	cafe\n", nil
		}
		return wpa(args...)
	}
	m := jsonOf(t, a.req(t, "GET", "/api/wifi", ""))
	if st, ok := m["status"].(map[string]any); !ok || st["ssid"] != "home" || st["state"] != "COMPLETED" || st["signal"] != float64(-52) {
		t.Errorf("status: %v", m)
	}
	if saved, ok := m["saved"].([]any); !ok || len(saved) != 2 || saved[0].(map[string]any)["current"] != true || saved[1].(map[string]any)["id"] != float64(1) {
		t.Errorf("saved: %v", m)
	}
	// connect: the body's fields reach the clock's change (it runs on its
	// own; here wpa_supplicant refuses the new network, so the job ends
	// failed with its name); an invalid name or password is refused at once
	w = a.req(t, "POST", "/api/wifi/connect", `{"ssid":"cabin","password":"correct horse","hidden":true}`)
	wantCode(t, w, http.StatusOK, "connect")
	var j wifi.Job
	for i := 0; i < 200; i++ { // the change runs on its own
		if j = a.wifi.Job(); j.State == "failed" || j.State == "connected" {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if j.SSID != "cabin" || j.State != "failed" || !strings.Contains(j.Message, "add_network") {
		t.Errorf("connect job: %+v", j)
	}
	w = a.req(t, "POST", "/api/wifi/connect", `{"ssid":"","password":"12345678"}`)
	wantCode(t, w, http.StatusBadRequest, "connect without a name")
	if !strings.Contains(w.Body.String(), "network name") {
		t.Errorf("connect refused: %s", w.Body)
	}
	w = a.req(t, "POST", "/api/wifi/connect", `{"ssid":"x","password":"short"}`)
	wantCode(t, w, http.StatusBadRequest, "connect with a short password")
	w = soundDo(a.h, a.cookie, "POST", "/api/wifi/connect", &endlessReader{}, nil)
	wantCode(t, w, http.StatusBadRequest, "oversize connect")
	// switch and forget: the id from the query; a bad id or no such network 400
	w = a.req(t, "POST", "/api/wifi/switch?id=abc", "")
	wantCode(t, w, http.StatusBadRequest, "switch with a bad id")
	w = a.req(t, "POST", "/api/wifi/switch?id=9", "")
	wantCode(t, w, http.StatusBadRequest, "switch to an unknown network")
	w = a.req(t, "POST", "/api/wifi/forget?id=0", "")
	wantCode(t, w, http.StatusBadRequest, "forget the current network")
	if !strings.Contains(w.Body.String(), "using") {
		t.Errorf("forget current: %s", w.Body)
	}
	w = a.req(t, "POST", "/api/wifi/forget?id=1", "")
	wantCode(t, w, http.StatusOK, "forget")
	if all := seen(); !strings.Contains(all, "remove_network 1") || !strings.Contains(all, "save_config") {
		t.Errorf("forget: %s", all)
	}
	w = a.req(t, "POST", "/api/wifi/forget?id=9", "")
	wantCode(t, w, http.StatusBadRequest, "forget an unknown network")
	if !strings.Contains(w.Body.String(), "no such network") {
		t.Errorf("forget unknown: %s", w.Body)
	}
	// a scan that finishes (about 5 s with a settled list)
	if testing.Short() {
		t.Skip("the scan takes 5 s: -short")
	}
	a.wifi.Exec = func(args ...string) (string, error) {
		if args[0] == "scan_results" {
			return "bssid / frequency / signal level / flags / ssid\n00:11:22:33:44:55\t2412\t-45\t[WPA2-PSK-CCMP]\thome\n00:11:22:33:44:66\t2437\t-70\t[ESS]\tcafe\n", nil
		}
		return wpa(args...)
	}
	m = jsonOf(t, a.req(t, "POST", "/api/wifi/scan", ""))
	nets, _ := m["networks"].([]any)
	if len(nets) != 2 || nets[0].(map[string]any)["ssid"] != "home" || nets[0].(map[string]any)["current"] != true || nets[1].(map[string]any)["security"] != "open" {
		t.Errorf("scan: %v", m)
	}
}

// ---- logout: the one login route auth_test.go's flows don't pass through ----

// Logout ends the session (the cookie cleared, the session gone).
func TestLogoutRoute(t *testing.T) {
	a := newAPITest(t, &fakeAPI{})
	w := a.req(t, "POST", "/api/auth/logout", "")
	wantCode(t, w, http.StatusOK, "logout")
	if c := w.Result().Cookies(); len(c) != 1 || c[0].Name != cookieName || c[0].Value != "" || c[0].MaxAge >= 0 {
		t.Errorf("the cookie is not cleared: %+v", w.Result().Cookies())
	}
	if w := soundDo(a.h, a.cookie, "GET", "/api/status", nil, nil); w.Code != http.StatusUnauthorized {
		t.Errorf("the session still works after the logout: %d", w.Code)
	}
	// without a session it is refused (not an open route), and it touches nothing
	b := newAPITest(t, &fakeAPI{})
	if w := soundDo(b.h, nil, "POST", "/api/auth/logout", nil, nil); w.Code != http.StatusUnauthorized {
		t.Errorf("logout without a session: %d", w.Code)
	}
	if w := soundDo(b.h, b.cookie, "GET", "/api/status", nil, nil); w.Code != http.StatusOK {
		t.Errorf("a logout without a session ended another: %d", w.Code)
	}
}

// ---- the page itself ----

func TestStaticRoutes(t *testing.T) {
	a := newAPITest(t, &fakeAPI{}) // no session: the page is public
	w := soundDo(a.h, nil, "GET", "/", nil, nil)
	if w.Code != 200 || !strings.HasPrefix(strings.ToLower(w.Body.String()), "<!doctype html>") || w.Header().Get("Cache-Control") != "no-cache" {
		t.Errorf("index: %d %q %q", w.Code, w.Header().Get("Content-Type"), w.Header().Get("Cache-Control"))
	}
	w = soundDo(a.h, nil, "GET", "/index.html", nil, nil)
	if w.Code != http.StatusMovedPermanently || w.Header().Get("Location") != "./" {
		t.Errorf("index.html: %d %q", w.Code, w.Header().Get("Location"))
	}
	w = soundDo(a.h, nil, "GET", "/favicon.svg", nil, nil)
	if w.Code != 200 || !strings.HasPrefix(w.Body.String(), "<svg") {
		t.Errorf("favicon: %d %q", w.Code, w.Body.String()[:min(20, w.Body.Len())])
	}
	w = soundDo(a.h, nil, "GET", "/setup.html", nil, nil)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "<html") {
		t.Errorf("setup.html: %d", w.Code)
	}
	w = soundDo(a.h, nil, "GET", "/nope.html", nil, nil)
	if w.Code != http.StatusNotFound {
		t.Errorf("unknown file: %d", w.Code)
	}
	// an api path nobody registered is behind the login like any other, then the file server's 404
	w = soundDo(a.h, nil, "GET", "/api/nope", nil, nil)
	if w.Code != http.StatusUnauthorized {
		t.Errorf("unknown api path without a session: %d", w.Code)
	}
	w = soundDo(a.h, a.cookie, "GET", "/api/nope", nil, nil)
	if w.Code != http.StatusNotFound {
		t.Errorf("unknown api path: %d", w.Code)
	}
	// the setup page's endpoints don't exist on the home network (setup_test.go has the hotspot)
	w = soundDo(a.h, a.cookie, "GET", "/api/setup", nil, nil)
	if w.Code != http.StatusNotFound {
		t.Errorf("/api/setup on the LAN: %d", w.Code)
	}
}

// ---- the local socket (clockd -tui in a root shell) ----

// RunLocal serves the same API on a Unix socket; root at the other end is
// logged in, anyone else meets the login. A stale socket file is replaced.
func TestRunLocal(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "clockd-tui.sock")
	os.WriteFile(path, []byte("left by an earlier run"), 0o600) // a plain file, not a socket: kept (not ours to remove)
	s := &Server{Backend: &fakeAPI{status: map[string]any{"version": "local"}}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Auth: &Auth{Path: filepath.Join(dir, "s.json")}, Logs: NewRing(3)}
	if err := s.RunLocal(path); err == nil {
		t.Fatal("a plain file in the way should not be listened on")
	}
	os.Remove(path)
	go s.RunLocal(path) // serves until the test binary exits
	cl := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", path)
	}}}
	var res *http.Response
	var err error
	for i := 0; i < 50; i++ { // the listener comes up in its own goroutine
		res, err = cl.Get("http://localhost/api/auth/methods")
		if err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	if res.StatusCode != 200 {
		t.Errorf("open route on the socket: %d", res.StatusCode)
	}
	if fi, err := os.Lstat(path); err != nil || fi.Mode().Perm() != 0o600 || fi.Mode()&fs.ModeSocket == 0 {
		t.Errorf("socket: %v %v, want a 0600 socket", fi.Mode(), err)
	}
	if left, _ := filepath.Glob(filepath.Join(dir, ".clockd-sock-*")); len(left) > 0 {
		t.Errorf("temporary dir left behind: %v", left)
	}
	res, err = cl.Get("http://localhost/api/status")
	if err != nil {
		t.Fatal(err)
	}
	res.Body.Close()
	want := http.StatusUnauthorized
	if os.Geteuid() == 0 {
		want = 200
	}
	if res.StatusCode != want {
		t.Errorf("uid %d on the socket: %d, want %d", os.Geteuid(), res.StatusCode, want)
	}
	if fi, err := os.Stat(path); err != nil || fi.Mode()&os.ModeSocket == 0 || fi.Mode().Perm() != 0o600 {
		t.Errorf("socket: %v %v", fi, err)
	}
}

// The license notices are served without a login, as plain text.
func TestLicensesPage(t *testing.T) {
	s := &Server{Backend: &fakeAPI{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Auth: &Auth{Path: filepath.Join(t.TempDir(), "s.json")}, Logs: NewRing(3)}
	rec := httptest.NewRecorder()
	req := httptest.NewRequest("GET", "/licenses.txt", nil)
	req.Host = "192.0.2.10" // an address, as a browser on the LAN sends it (names get the rebinding check)
	s.Handler().ServeHTTP(rec, req)
	if rec.Code != 200 || !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/plain") ||
		!strings.Contains(rec.Body.String(), "GNU GENERAL PUBLIC LICENSE") || !strings.Contains(rec.Body.String(), "go-esphome-device") {
		t.Fatalf("/licenses.txt: %d %q, %d bytes", rec.Code, rec.Header().Get("Content-Type"), rec.Body.Len())
	}
}
