package web

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lenovo-satellite/internal/haapi"
)

// fakeSounds stands in for the clock's sound store (cmd/clockd alarmsound.go
// and alarmtts.go).
type fakeSounds struct {
	Backend
	list    map[string]any
	upload  func(name, role string, body io.Reader) (map[string]any, error)
	del     func(id string) error
	role    func(id, role string) (map[string]any, error)
	tts     func(ctx context.Context, req TTSRequest) (map[string]any, error)
	engines func(ctx context.Context) ([]TTSEngine, error)
}

func (f *fakeSounds) Sounds() map[string]any { return f.list }
func (f *fakeSounds) SoundUpload(name, role string, body io.Reader) (map[string]any, error) {
	return f.upload(name, role, body)
}
func (f *fakeSounds) SoundDelete(id string) error { return f.del(id) }
func (f *fakeSounds) SoundRole(id, role string) (map[string]any, error) {
	return f.role(id, role)
}
func (f *fakeSounds) SoundTTS(ctx context.Context, req TTSRequest) (map[string]any, error) {
	return f.tts(ctx, req)
}
func (f *fakeSounds) TTSEngines(ctx context.Context) ([]TTSEngine, error) { return f.engines(ctx) }

// soundsServer is the API behind a login with one approved session, whose
// cookie goes with every request that should pass.
func soundsServer(t *testing.T, b Backend) (http.Handler, *http.Cookie) {
	t.Helper()
	tok := strings.Repeat("ab", 32)
	now := time.Now()
	a := &Auth{Path: filepath.Join(t.TempDir(), "sessions.json"), loaded: true,
		sessions: []Session{{ID: "test", Hash: hashToken(tok), Created: now, LastSeen: now, Method: "button"}}}
	s := &Server{Backend: b, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Auth: a}
	return s.Handler(), &http.Cookie{Name: cookieName, Value: tok}
}

func soundDo(h http.Handler, cookie *http.Cookie, method, url string, body io.Reader, mod func(*http.Request)) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, url, body)
	r.Host = "10.0.0.219"
	if cookie != nil {
		r.AddCookie(cookie)
	}
	if mod != nil {
		mod(r)
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func wantCode(t *testing.T, w *httptest.ResponseRecorder, code int, what string) {
	t.Helper()
	if w.Code != code {
		t.Errorf("%s: %d %s, want %d", what, w.Code, w.Body, code)
	}
}

// The sound routes: behind the login; the refusals keep their status and
// the JSON error style; the entry and the list come back as the backend
// gives them.
func TestSoundRoutes(t *testing.T) {
	list := map[string]any{"sounds": []map[string]any{{"id": "0123456789abcdef", "sound": "upload:0123456789abcdef",
		"name": "Wake Up.mp3", "bytes": 49002, "seconds": 3.0, "format": "mp3", "used_by": []string{"07:00"}, "role": "message"}},
		"bytes": map[string]int64{"used": 49002, "max": 30 << 20}}
	entry := map[string]any{"id": "0123456789abcdef", "name": "Wake Up.mp3"}
	var gotName, gotRole string
	var gotBody []byte
	f := &fakeSounds{list: list, upload: func(name, role string, body io.Reader) (map[string]any, error) {
		gotName, gotRole = name, role
		gotBody, _ = io.ReadAll(body)
		return entry, nil
	}, del: func(id string) error { return nil }}
	h, cookie := soundsServer(t, f)
	for _, m := range []string{"GET", "POST", "DELETE"} {
		path := "/api/sounds"
		if m == "DELETE" {
			path += "/0123456789abcdef"
		}
		wantCode(t, soundDo(h, nil, m, path, nil, nil), http.StatusUnauthorized, m+" without a session")
	}
	// the list (the role comes through as the backend gives it)
	w := soundDo(h, cookie, "GET", "/api/sounds", nil, nil)
	wantCode(t, w, http.StatusOK, "GET")
	var got map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got["bytes"].(map[string]any)["max"].(float64) != 30<<20 {
		t.Errorf("GET: %v %s", err, w.Body)
	}
	if e := got["sounds"].([]any)[0].(map[string]any); e["role"] != "message" {
		t.Errorf("GET entry role: %v", e)
	}
	if w.Header().Get("Content-Type") != "application/json" {
		t.Errorf("GET content type %q", w.Header().Get("Content-Type"))
	}
	// an upload: the body as the file, the query as the name and the role
	// (absent: ""), the entry back
	in := strings.NewReader("ID3 the file")
	w = soundDo(h, cookie, "POST", "/api/sounds?name=Wake+Up.mp3&role=message", in, func(r *http.Request) {
		r.Header.Set("Content-Type", "application/octet-stream") // ignored
	})
	wantCode(t, w, http.StatusOK, "POST")
	if gotName != "Wake Up.mp3" || gotRole != "message" || string(gotBody) != "ID3 the file" {
		t.Errorf("the backend got name %q role %q body %q", gotName, gotRole, gotBody)
	}
	if err := json.Unmarshal(w.Body.Bytes(), &got); err != nil || got["id"] != "0123456789abcdef" {
		t.Errorf("POST answer: %v %s", err, w.Body)
	}
	in.Reset("ID3 the file")
	wantCode(t, soundDo(h, cookie, "POST", "/api/sounds", in, nil), http.StatusOK, "POST without a role")
	if gotRole != "" {
		t.Errorf("an upload without ?role= gave the role %q", gotRole)
	}
	f.tts = func(context.Context, TTSRequest) (map[string]any, error) { return entry, nil }
	f.engines = func(context.Context) ([]TTSEngine, error) { return []TTSEngine{}, nil }
	// refusals keep their status and the error style
	for _, tc := range []struct {
		code int
		err  error
	}{
		{http.StatusUnsupportedMediaType, &StatusError{Code: http.StatusUnsupportedMediaType, Err: errors.New("not an MP3, FLAC or WAV file: it starts with \"\\x89PNG\"")}},
		{http.StatusConflict, &StatusError{Code: http.StatusConflict, Err: errors.New("another sound is uploading; try again when it is done")}},
		{http.StatusRequestEntityTooLarge, &StatusError{Code: http.StatusRequestEntityTooLarge, Err: errors.New("not enough of the music budget left: it needs about 10 MB and 2 MB of the 30 MB budget are left")}},
		{http.StatusBadRequest, errors.New("disk full")},
		{http.StatusBadRequest, errors.New("role \"tune\": want music or message")},
	} {
		f.upload = func(_, _ string, _ io.Reader) (map[string]any, error) { return nil, tc.err }
		w = soundDo(h, cookie, "POST", "/api/sounds", strings.NewReader("x"), nil)
		wantCode(t, w, tc.code, "POST refused")
		var e map[string]string
		if json.Unmarshal(w.Body.Bytes(), &e) != nil || e["error"] != tc.err.Error() {
			t.Errorf("POST refused: %s", w.Body)
		}
	}
	// delete: the list back; in use 409; unknown 404; a backend without sounds 404
	w = soundDo(h, cookie, "DELETE", "/api/sounds/0123456789abcdef", nil, nil)
	wantCode(t, w, http.StatusOK, "DELETE")
	if !strings.Contains(w.Body.String(), "\"used_by\":[\"07:00\"]") {
		t.Errorf("DELETE answer: %s", w.Body)
	}
	f.del = func(id string) error {
		return &StatusError{Code: http.StatusConflict, Err: errors.New("the sound is used by an alarm: the alarms at 07:00, 08:30 (give them another sound first)")}
	}
	wantCode(t, soundDo(h, cookie, "DELETE", "/api/sounds/0123456789abcdef", nil, nil), http.StatusConflict, "DELETE in use")
	f.del = func(id string) error { return errors.New("no such sound") }
	wantCode(t, soundDo(h, cookie, "DELETE", "/api/sounds/nothex", nil, nil), http.StatusNotFound, "DELETE unknown")
	h2, _ := soundsServer(t, &fakeRadio{})
	wantCode(t, soundDo(h2, cookie, "GET", "/api/sounds", nil, nil), http.StatusNotFound, "GET without the backend")
}

// The body's hard limit: a declared length over it is refused before a byte
// is read; a body that runs over it while streaming is cut off with 413
// (the backend's read error from the limit is the signal).
func TestSoundUploadTooBig(t *testing.T) {
	read := false
	f := &fakeSounds{upload: func(_, _ string, body io.Reader) (map[string]any, error) {
		read = true
		_, err := io.Copy(io.Discard, body)
		return nil, err
	}}
	h, cookie := soundsServer(t, f)
	req := func(cl int64) *httptest.ResponseRecorder {
		return soundDo(h, cookie, "POST", "/api/sounds?name=a.wav", &endlessReader{}, func(r *http.Request) { r.ContentLength = cl })
	}
	w := req(maxSoundBody + 1)
	wantCode(t, w, http.StatusRequestEntityTooLarge, "declared over the limit")
	if read || !strings.Contains(w.Body.String(), "60 MB") {
		t.Errorf("the declared length was read (%v) or the error is unclear: %s", read, w.Body)
	}
	w = req(-1)
	wantCode(t, w, http.StatusRequestEntityTooLarge, "streamed over the limit")
	if !read || !strings.Contains(w.Body.String(), "60 MB") {
		t.Errorf("not read (%v) or the error is unclear: %s", read, w.Body)
	}
}

// endlessReader gives zeros for ever (a browser sending more than the limit).
type endlessReader struct{}

func (endlessReader) Read(p []byte) (int, error) {
	for i := range p {
		p[i] = 0
	}
	return len(p), nil
}

// The role route: behind the login; the id and the body's role reach the
// backend, the list comes back; the backend's refusals keep the error
// style (a bad role is a plain 400, an unknown id 404); bad JSON and an
// oversize body are 400 without asking; a backend without sounds 404.
func TestSoundRoleRoute(t *testing.T) {
	list := map[string]any{"sounds": []map[string]any{{"id": "0123456789abcdef", "role": "message"}}, "bytes": map[string]int64{"used": 1, "max": 30 << 20}}
	var gotID, gotRole string
	f := &fakeSounds{list: list, role: func(id, role string) (map[string]any, error) {
		gotID, gotRole = id, role
		return list, nil
	}}
	h, cookie := soundsServer(t, f)
	wantCode(t, soundDo(h, nil, "POST", "/api/sounds/0123456789abcdef/role", strings.NewReader(`{"role":"message"}`), nil), http.StatusUnauthorized, "role without a session")
	w := soundDo(h, cookie, "POST", "/api/sounds/0123456789abcdef/role", strings.NewReader(`{"role":"message","extra":1}`), nil)
	wantCode(t, w, http.StatusOK, "role")
	if gotID != "0123456789abcdef" || gotRole != "message" {
		t.Errorf("the backend got id %q role %q", gotID, gotRole)
	}
	if !strings.Contains(w.Body.String(), `"sounds":[{"id":"0123456789abcdef","role":"message"}]`) {
		t.Errorf("role answer: %s", w.Body)
	}
	// refusals: a bad role (the backend's plain error), an unknown id
	for _, tc := range []struct {
		code int
		err  error
	}{
		{http.StatusBadRequest, errors.New(`role "tune": want music or message`)},
		{http.StatusBadRequest, errors.New(`role "": want music or message`)},
		{http.StatusNotFound, &StatusError{Code: http.StatusNotFound, Err: errors.New("no such sound")}},
	} {
		f.role = func(string, string) (map[string]any, error) { return nil, tc.err }
		w = soundDo(h, cookie, "POST", "/api/sounds/0123456789abcdef/role", strings.NewReader(`{"role":"tune"}`), nil)
		wantCode(t, w, tc.code, "role refused")
		var e map[string]string
		if json.Unmarshal(w.Body.Bytes(), &e) != nil || e["error"] != tc.err.Error() {
			t.Errorf("role refused: %s", w.Body)
		}
	}
	// bad JSON and a body over the limit: 400, the backend not asked
	asked := false
	f.role = func(string, string) (map[string]any, error) { asked = true; return nil, nil }
	wantCode(t, soundDo(h, cookie, "POST", "/api/sounds/0123456789abcdef/role", strings.NewReader(`{nope`), nil), http.StatusBadRequest, "bad JSON")
	wantCode(t, soundDo(h, cookie, "POST", "/api/sounds/0123456789abcdef/role", &endlessReader{}, nil), http.StatusBadRequest, "oversize body")
	if asked {
		t.Error("the backend was asked for a body it should not have seen")
	}
	h2, _ := soundsServer(t, &fakeRadio{})
	wantCode(t, soundDo(h2, cookie, "POST", "/api/sounds/0123456789abcdef/role", strings.NewReader(`{"role":"music"}`), nil), http.StatusNotFound, "role without the backend")
}

// The speech routes: behind the login; the request reaches the backend as
// it was posted; Home Assistant's refusals keep their status (503 with the
// fixed text, 502, 415, 409, 413) and the rest is a bad request; the
// engines come back under "engines" as entity_id/name.
func TestSoundTTSRoutes(t *testing.T) {
	entry := map[string]any{"id": "0123456789abcdef", "sound": "upload:0123456789abcdef", "kind": "tts",
		"name": "Good morning", "text": "Good morning", "engine": "tts.piper", "voice": "lessac", "language": "en-US"}
	var got TTSRequest
	var gotCtx bool
	f := &fakeSounds{
		tts: func(ctx context.Context, req TTSRequest) (map[string]any, error) {
			got, gotCtx = req, ctx != nil
			return entry, nil
		},
		engines: func(context.Context) ([]TTSEngine, error) {
			return []TTSEngine{{EntityID: "tts.piper", Name: "Piper"}}, nil
		},
	}
	h, cookie := soundsServer(t, f)
	for _, m := range []string{"POST", "GET"} {
		path := "/api/sounds/tts"
		if m == "GET" {
			path += "/engines"
		}
		wantCode(t, soundDo(h, nil, m, path, strings.NewReader("{}"), nil), http.StatusUnauthorized, m+" without a session")
	}
	// a render: the body's fields as they are, the entry back
	w := soundDo(h, cookie, "POST", "/api/sounds/tts",
		strings.NewReader(`{"text": "  Good morning ", "engine": "tts.piper", "voice": "lessac", "language": "en-US", "extra": 1}`), nil)
	wantCode(t, w, http.StatusOK, "render")
	if got.Text != "  Good morning " || got.Engine != "tts.piper" || got.Voice != "lessac" || got.Language != "en-US" || !gotCtx {
		t.Errorf("the backend got %+v (ctx %v)", got, gotCtx)
	}
	var m map[string]any
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil || m["kind"] != "tts" || m["text"] != "Good morning" {
		t.Errorf("render answer: %v %s", err, w.Body)
	}
	// bad JSON, and a body over the limit: 400, the backend not asked
	asked := false
	f.tts = func(context.Context, TTSRequest) (map[string]any, error) { asked = true; return nil, nil }
	wantCode(t, soundDo(h, cookie, "POST", "/api/sounds/tts", strings.NewReader("{nope"), nil), http.StatusBadRequest, "bad JSON")
	wantCode(t, soundDo(h, cookie, "POST", "/api/sounds/tts", &endlessReader{}, nil), http.StatusBadRequest, "oversize body")
	if asked {
		t.Error("the backend was asked for a body it should not have seen")
	}
	// refusals keep their status and the error style
	for _, tc := range []struct {
		code int
		err  error
		text string
	}{
		{http.StatusServiceUnavailable, haapi.ErrNotConfigured, "Home Assistant API not set up: add a token in Home Assistant › API"},
		{http.StatusServiceUnavailable, fmt.Errorf("render: %w", haapi.ErrNotConfigured), "Home Assistant API not set up: add a token in Home Assistant › API"},
		{http.StatusBadGateway, &StatusError{Code: http.StatusBadGateway, Err: errors.New("Home Assistant answered 400 Bad Request: invalid options")}, ""},
		{http.StatusUnsupportedMediaType, &StatusError{Code: http.StatusUnsupportedMediaType, Err: errors.New("not an MP3, FLAC or WAV file: tts.x gives Ogg (Vorbis or Opus)")}, ""},
		{http.StatusConflict, &StatusError{Code: http.StatusConflict, Err: errors.New("another sound is uploading; try again when it is done")}, ""},
		{http.StatusRequestEntityTooLarge, &StatusError{Code: http.StatusRequestEntityTooLarge, Err: errors.New("not enough of the music budget left")}, ""},
		{http.StatusBadRequest, errors.New("the text is empty"), ""},
	} {
		f.tts = func(context.Context, TTSRequest) (map[string]any, error) { return nil, tc.err }
		w = soundDo(h, cookie, "POST", "/api/sounds/tts", strings.NewReader(`{"text":"x","engine":"tts.a"}`), nil)
		wantCode(t, w, tc.code, "render refused")
		var e map[string]string
		want := tc.text
		if want == "" {
			want = tc.err.Error()
		}
		if json.Unmarshal(w.Body.Bytes(), &e) != nil || e["error"] != want {
			t.Errorf("render refused: %s", w.Body)
		}
	}
	// the engines
	w = soundDo(h, cookie, "GET", "/api/sounds/tts/engines", nil, nil)
	wantCode(t, w, http.StatusOK, "engines")
	if !strings.Contains(w.Body.String(), `"engines":[{"entity_id":"tts.piper","name":"Piper"}]`) {
		t.Errorf("engines answer: %s", w.Body)
	}
	f.engines = func(context.Context) ([]TTSEngine, error) { return nil, haapi.ErrNotConfigured }
	w = soundDo(h, cookie, "GET", "/api/sounds/tts/engines", nil, nil)
	wantCode(t, w, http.StatusServiceUnavailable, "engines not set up")
	if !strings.Contains(w.Body.String(), "Home Assistant API not set up: add a token in Home Assistant › API") {
		t.Errorf("engines 503: %s", w.Body)
	}
	f.engines = func(context.Context) ([]TTSEngine, error) {
		return nil, errors.New("Home Assistant answered 500 Internal Server Error")
	}
	wantCode(t, soundDo(h, cookie, "GET", "/api/sounds/tts/engines", nil, nil), http.StatusBadGateway, "engines refused")
	h2, _ := soundsServer(t, &fakeRadio{})
	wantCode(t, soundDo(h2, cookie, "GET", "/api/sounds/tts/engines", nil, nil), http.StatusNotFound, "engines without the backend")
	wantCode(t, soundDo(h2, cookie, "POST", "/api/sounds/tts", strings.NewReader(`{}`), nil), http.StatusNotFound, "render without the backend")
}
