package haapi

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"lenovo-satellite/internal/config"
)

// pinned is setup() with the test server's certificate pinned.
func pinned(t *testing.T, h http.Handler) (*Manager, *httptest.Server, *config.Store) {
	t.Helper()
	m, srv, cfg := setup(t, h)
	sum := sha256.Sum256(srv.Certificate().Raw)
	cfg.Update(func(c *config.Config) { c.HA.TLSFingerprint = hex.EncodeToString(sum[:]) })
	return m, srv, cfg
}

// fakeSpeech is the speech half of Home Assistant: tts_get_url answers a
// clip named after the engine ("tts.<name>" -> /api/tts_proxy/<name>.mp3"),
// and the proxy serves it.
type fakeSpeech struct {
	mu    sync.Mutex
	got   []map[string]any // the tts_get_url bodies
	audio int              // clip reads
	auth  string           // the Authorization the last clip read carried
}

const fakeToken = "tok123"

func (f *fakeSpeech) handler(t *testing.T) http.Handler {
	mp3, err := os.ReadFile(filepath.Join("..", "output", "testdata", "tone44s2.mp3"))
	if err != nil {
		t.Fatal(err)
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+fakeToken {
			w.WriteHeader(401)
			return
		}
		switch {
		case r.Method == "POST" && r.URL.Path == "/api/tts_get_url":
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				w.WriteHeader(400)
				return
			}
			f.mu.Lock()
			f.got = append(f.got, body)
			f.mu.Unlock()
			engine, _ := body["engine_id"].(string)
			name := strings.TrimPrefix(engine, "tts.")
			switch name {
			case "refuses":
				w.WriteHeader(400)
				w.Write([]byte(`{"message": "invalid options for ` + fakeToken + `\nplease check"}`))
			case "noURL":
				w.Write([]byte(`{"url": ""}`))
			case "urlOnly":
				w.Write([]byte(`{"url": "http://elsewhere.invalid:8123/api/tts_proxy/ok.mp3?token=` + fakeToken + `"}`))
			case "badPath":
				w.Write([]byte(`{"path": "http://elsewhere.invalid/api/tts_proxy/ok.mp3"}`))
			case "weirdPath":
				w.Write([]byte(`{"path": "/lovelace/ok.mp3"}`))
			default:
				w.Write([]byte(`{"url": "` + r.Host + `/api/tts_proxy/` + name + `.mp3", "path": "/api/tts_proxy/` + name + `.mp3"}`))
			}
		case r.Method == "GET" && strings.HasPrefix(r.URL.Path, "/api/tts_proxy/"):
			f.mu.Lock()
			f.audio++
			f.auth = r.Header.Get("Authorization")
			f.mu.Unlock()
			switch strings.TrimPrefix(r.URL.Path, "/api/tts_proxy/") {
			case "ok.mp3":
				w.Header().Set("Content-Length", strconv.Itoa(len(mp3)))
				w.Write(mp3)
			case "slow.mp3":
				w.Write(mp3[:1024])
				w.(http.Flusher).Flush()
				<-r.Context().Done()        // the rest never comes,
				panic(http.ErrAbortHandler) // nor a proper end: a client on a busy machine could still read that
			case "redirect.mp3":
				http.Redirect(w, r, "http://elsewhere.invalid/api/tts_proxy/ok.mp3", http.StatusFound)
			default:
				w.WriteHeader(404)
				w.Write([]byte(`{"message": "not found"}`))
			}
		default:
			w.WriteHeader(404)
		}
	})
}

func TestTTSURL(t *testing.T) {
	f := &fakeSpeech{}
	m, _, _ := pinned(t, f.handler(t))
	ctx := context.Background()

	path, err := m.TTSURL(ctx, Speech{Engine: "tts.ok", Message: "Good morning", Voice: "lessac"})
	if err != nil || path != "/api/tts_proxy/ok.mp3" {
		t.Fatalf("TTSURL: %q %v", path, err)
	}
	// the body is what HA's tts_get_url takes: no format option until needed
	want := map[string]any{"engine_id": "tts.ok", "message": "Good morning", "options": map[string]any{"voice": "lessac"}}
	if len(f.got) != 1 || !reflect.DeepEqual(f.got[0], want) {
		t.Errorf("body: %v, want %v", f.got, want)
	}
	for _, s := range []Speech{
		{Engine: "tts.ok", Message: "x", Language: "de-DE", MP3: true},
		{Engine: "tts.ok", Message: "x", Voice: "v", MP3: true},
		{Engine: "tts.ok", Message: "x"},
	} {
		if _, err := m.TTSURL(ctx, s); err != nil {
			t.Fatalf("TTSURL %+v: %v", s, err)
		}
	}
	want2 := map[string]any{"engine_id": "tts.ok", "message": "x", "language": "de-DE", "options": map[string]any{"preferred_format": "mp3"}}
	want3 := map[string]any{"engine_id": "tts.ok", "message": "x", "options": map[string]any{"voice": "v", "preferred_format": "mp3"}}
	want4 := map[string]any{"engine_id": "tts.ok", "message": "x"}
	if !reflect.DeepEqual(f.got[1], want2) || !reflect.DeepEqual(f.got[2], want3) || !reflect.DeepEqual(f.got[3], want4) {
		t.Errorf("bodies: %v", f.got[1:])
	}
	// the url alone names the clip, by its path on this Home Assistant (its
	// query kept, its host ignored: the token goes only to the configured one)
	if p, err := m.TTSURL(ctx, Speech{Engine: "tts.urlOnly", Message: "x"}); err != nil || p != "/api/tts_proxy/ok.mp3?token="+fakeToken {
		t.Errorf("url only: %q %v", p, err)
	}
	// no clip on this Home Assistant: refused
	for _, e := range []string{"tts.noURL", "tts.badPath", "tts.weirdPath"} {
		if _, err := m.TTSURL(ctx, Speech{Engine: e, Message: "x"}); !errors.Is(err, ErrRefused) {
			t.Errorf("%s: %v, want refused", e, err)
		}
	}
	// a refusal carries HA's status and message: shortened, folded, no token
	_, err = m.TTSURL(ctx, Speech{Engine: "tts.refuses", Message: "x"})
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "400 Bad Request") || !strings.Contains(err.Error(), "invalid options for [token] please check") {
		t.Errorf("refused: %v", err)
	}
	if strings.Contains(err.Error(), fakeToken) {
		t.Errorf("the token is in the error: %v", err)
	}
	// a bad token: said so
	m.SetToken("nope")
	if _, err := m.TTSURL(ctx, Speech{Engine: "tts.ok", Message: "x"}); !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "rejected the token (401)") {
		t.Errorf("bad token: %v", err)
	}
	// not set up: 503's error
	m.SetToken("")
	if _, err := m.TTSURL(ctx, Speech{Engine: "tts.ok", Message: "x"}); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("without a token: %v", err)
	}
}

func TestAudio(t *testing.T) {
	f := &fakeSpeech{}
	m, srv, cfg := pinned(t, f.handler(t))
	ctx := context.Background()
	mp3, _ := os.ReadFile(filepath.Join("..", "output", "testdata", "tone44s2.mp3"))

	body, size, err := m.Audio(ctx, "/api/tts_proxy/ok.mp3", 20<<20)
	if err != nil {
		t.Fatal(err)
	}
	got, err := io.ReadAll(body)
	body.Close()
	if err != nil || !bytes.Equal(got, mp3) || size != int64(len(mp3)) {
		t.Errorf("the clip: %d bytes of %d, size %d, err %v", len(got), len(mp3), size, err)
	}
	if f.auth != "Bearer "+fakeToken {
		t.Errorf("the clip read carried %q", f.auth)
	}
	// over the limit: an error, not a silent end; at the limit: the end
	body, _, _ = m.Audio(ctx, "/api/tts_proxy/ok.mp3", int64(len(mp3)-1))
	_, err = io.ReadAll(body)
	body.Close()
	if !errors.Is(err, ErrAnswerTooLarge) || !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "47 KB") {
		t.Errorf("over the limit: %v", err)
	}
	body, _, _ = m.Audio(ctx, "/api/tts_proxy/ok.mp3", int64(len(mp3)))
	if _, err = io.ReadAll(body); err != nil {
		t.Errorf("exactly the limit: %v", err)
	}
	body.Close()
	// a missing clip, a redirect (never followed): the status, and HA's
	// message when it sent one
	for p, want := range map[string]string{
		"/api/tts_proxy/missing.mp3":  "404 Not Found: not found",
		"/api/tts_proxy/redirect.mp3": "302 Found",
	} {
		_, _, err := m.Audio(ctx, p, 1<<20)
		if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v, want %q", p, err, want)
		}
	}
	// an answer that stops mid-way: the caller's deadline ends it, as HA's error
	sctx, cancel := context.WithTimeout(ctx, 300*time.Millisecond)
	defer cancel()
	body, _, err = m.Audio(sctx, "/api/tts_proxy/slow.mp3", 20<<20)
	if err != nil {
		t.Fatal(err)
	}
	_, err = io.ReadAll(body)
	body.Close()
	cancel()
	if !errors.Is(err, ErrRefused) || !strings.Contains(err.Error(), "did not finish in time") {
		t.Errorf("a slow answer: %v", err)
	}
	// unreachable: HA's error, not a panic or a bare dial error
	srv.Close()
	if _, _, err := m.Audio(ctx, "/api/tts_proxy/ok.mp3", 1<<20); !errors.Is(err, ErrRefused) {
		t.Errorf("unreachable: %v", err)
	}
	// not set up
	cfg.Update(func(c *config.Config) { c.HA.URL = "" })
	if _, _, err := m.Audio(ctx, "/api/tts_proxy/ok.mp3", 1<<20); !errors.Is(err, ErrNotConfigured) {
		t.Errorf("without a URL: %v", err)
	}
}
