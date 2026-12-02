package apidrift

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"log/slog"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"lenovo-satellite/internal/alarms"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/tui"
	"lenovo-satellite/internal/web"
)

// clock stands in for cmd/clockd's webBackend (package main, so not
// importable) on the routes the TUI round trips, with the same shapes:
// Alarms() is the map webBackend.Alarms builds (cmd/clockd/alarms.go),
// SetAlarms decodes the body into alarms.List exactly as webBackend does,
// ApplyConfig stands in for the whole-config replace (*x = c), and the
// radio answers are radioStatus's keys (cmd/clockd/radio.go). The
// handlers themselves are the real web.Server's, behind a real web.Auth
// with one approved session; the client is the real tui.Client.
type clock struct {
	mu    sync.Mutex
	cfg   config.Config
	list  alarms.List
	radio map[string]any
	got   struct {
		cfg  *config.Config
		list alarms.List
		favs []int
	}
}

func (c *clock) Status() map[string]any       { return map[string]any{} }
func (c *clock) Config() config.Config        { return c.cfg }
func (c *clock) Action(string, float64) error { return nil }
func (c *clock) ShowText(string, int)         {}
func (c *clock) PlayURL(string) error         { return nil }
func (c *clock) APIKey() string               { return "" }

// WakeWords is GET /api/config's top-level list: id and phrase per model
// (webBackend.WakeWords), which the TUI reads but never posts back.
func (c *clock) WakeWords() []web.WakeWord {
	return []web.WakeWord{{ID: c.cfg.WakeWords[0], Phrase: "phrase of " + c.cfg.WakeWords[0]}}
}

// ApplyConfig is what the clock kept of POST /api/config.
func (c *clock) ApplyConfig(cfg config.Config) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.cfg = cfg
	c.got.cfg = &cfg
	return nil
}

func (c *clock) Alarms() any {
	c.mu.Lock()
	defer c.mu.Unlock()
	return map[string]any{
		"radio_stick": true, "usb_mode": "host",
		"today": time.Now().Format(time.DateOnly), "alarms": c.list,
		"next": map[string]any{}, "snoozed_until": "", "ringing": false,
		"all_off": false, "time_known": true, "max": alarms.Max,
	}
}

// SetAlarms decodes the way cmd/clockd's webBackend does (the list is
// cleaned after that, which never adds a field).
func (c *clock) SetAlarms(raw json.RawMessage) error {
	var l alarms.List
	if err := json.Unmarshal(raw, &l); err != nil {
		return err
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.list, c.got.list = l, l
	return nil
}

func (c *clock) Radio() map[string]any { return c.radio }
func (c *clock) RadioPlay(int) error   { return nil }
func (c *clock) RadioRetune(int) error { return nil }
func (c *clock) RadioStop()            {}
func (c *clock) RadioSearch() error    { return nil }

func (c *clock) RadioSetFavs(favs []int) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.got.favs = favs
	return nil
}

// keptConfig, keptAlarms, keptFavs: what the clock last received.
func (c *clock) keptConfig() config.Config {
	c.mu.Lock()
	defer c.mu.Unlock()
	return *c.got.cfg
}

func (c *clock) keptAlarms() alarms.List {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.got.list
}

func (c *clock) keptFavs() []int {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.got.favs
}

// session is the TUI's session store with one token (tui.Client loads it
// in NewClient and sends it as the cookie).
type session string

func (s session) Load(string) (string, error) { return string(s), nil }
func (session) Save(string, string) error     { return nil }
func (session) Clear(string) error            { return nil }

// newClock serves c behind the real handlers and logs the TUI in. The
// session file is the one web.Auth writes (a JSON array of Session; Hash
// is the sha256 of the token), so the login rules run as on the clock.
func newClock(t *testing.T, c *clock) (*tui.Client, func()) {
	t.Helper()
	tok := strings.Repeat("7f", 32)
	h := sha256.Sum256([]byte(tok))
	now := time.Now()
	sessions, err := json.Marshal([]web.Session{{ID: "apidrift", Hash: hex.EncodeToString(h[:]), Label: "apidrift", IP: "127.0.0.1", Created: now, LastSeen: now, Method: "button"}})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "sessions.json")
	if err := os.WriteFile(path, sessions, 0o600); err != nil {
		t.Fatal(err)
	}
	s := &web.Server{Backend: c, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Auth: &web.Auth{Path: path}}
	srv := httptest.NewServer(s.Handler())
	cl, err := tui.NewClient(srv.URL, "apidrift/test", session(tok))
	if err != nil {
		srv.Close()
		t.Fatal(err)
	}
	return cl, srv.Close
}

var ctx = context.Background()
