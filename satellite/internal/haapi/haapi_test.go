package haapi

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"runtime"
	"sync/atomic"
	"testing"
	"time"

	"lenovo-satellite/internal/config"
)

func setup(t *testing.T, h http.Handler) (*Manager, *httptest.Server, *config.Store) {
	t.Helper()
	srv := httptest.NewTLSServer(h)
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	cfg, err := config.Load(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Update(func(c *config.Config) { c.HA.URL = srv.URL })
	m := &Manager{Cfg: cfg, TokenPath: filepath.Join(dir, "ha_token")}
	if err := m.SetToken("tok123"); err != nil {
		t.Fatal(err)
	}
	return m, srv, cfg
}

func fakeHA(t *testing.T) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer tok123" {
			w.WriteHeader(401)
			return
		}
		switch r.URL.Path {
		case "/api/":
			w.Write([]byte(`{"message":"API running."}`))
		case "/api/states":
			w.Write([]byte(`[{"entity_id":"weather.b","state":"sunny","attributes":{"friendly_name":"Beta"}},
			 {"entity_id":"light.x","state":"on","attributes":{}},
			 {"entity_id":"weather.a","state":"rainy","attributes":{"friendly_name":"Alpha"}}]`))
		default:
			w.WriteHeader(404)
		}
	})
}

func TestPinningAndEntities(t *testing.T) {
	m, srv, cfg := setup(t, fakeHA(t))
	ctx := context.Background()

	// self-signed: untrusted until pinned, error carries the fingerprint
	err := m.Test(ctx)
	var ce *CertError
	if !errors.As(err, &ce) {
		t.Fatalf("want CertError, got %v", err)
	}
	sum := sha256.Sum256(srv.Certificate().Raw)
	if ce.Fingerprint != hex.EncodeToString(sum[:]) {
		t.Fatalf("fingerprint %s", ce.Fingerprint)
	}
	cfg.Update(func(c *config.Config) { c.HA.TLSFingerprint = ce.Fingerprint })
	if err := m.Test(ctx); err != nil {
		t.Fatalf("pinned: %v", err)
	}
	list, err := m.Entities(ctx, "weather")
	if err != nil || len(list) != 2 || list[0].ID != "weather.a" || list[1].Name != "Beta" {
		t.Fatalf("entities %v %v", list, err)
	}

	// wrong pin is rejected
	cfg.Update(func(c *config.Config) { c.HA.TLSFingerprint = "00" + ce.Fingerprint[2:] })
	if err := m.Test(ctx); !errors.As(err, &ce) {
		t.Fatalf("wrong pin accepted: %v", err)
	}
	cfg.Update(func(c *config.Config) { c.HA.TLSFingerprint = ce.Fingerprint })

	// bad token
	m.SetToken("nope")
	if err := m.Test(ctx); err == nil {
		t.Fatal("bad token accepted")
	}
	// no token
	m.SetToken("")
	if m.Configured() || m.Test(ctx) == nil {
		t.Fatal("works without token")
	}
}

func TestHTTPPolicy(t *testing.T) {
	if _, err := ValidateURL("http://ha:8123", false); err == nil {
		t.Fatal("plain http accepted without opt-in")
	}
	if _, err := ValidateURL("http://ha:8123", true); err != nil {
		t.Fatal(err)
	}
	if _, err := ValidateURL("ftp://ha", true); err == nil {
		t.Fatal("ftp accepted")
	}
	if NormalizeFingerprint("AB:cd") != "" {
		t.Fatal("short fingerprint accepted")
	}
}

// pinned is a manager whose Home Assistant (a TLS test server counting its
// connections in conns) is trusted by fingerprint.
func pinnedCounting(t *testing.T, conns *atomic.Int32) (*Manager, *config.Store, string) {
	t.Helper()
	srv := httptest.NewUnstartedServer(fakeHA(t))
	srv.Config.ConnState = func(_ net.Conn, s http.ConnState) {
		if s == http.StateNew {
			conns.Add(1)
		}
	}
	srv.StartTLS()
	t.Cleanup(srv.Close)
	dir := t.TempDir()
	cfg, err := config.Load(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	cfg.Update(func(c *config.Config) { c.HA.URL = srv.URL })
	m := &Manager{Cfg: cfg, TokenPath: filepath.Join(dir, "ha_token")}
	t.Cleanup(m.Close)
	if err := m.SetToken("tok123"); err != nil {
		t.Fatal(err)
	}
	sum := sha256.Sum256(srv.Certificate().Raw)
	pin := hex.EncodeToString(sum[:])
	cfg.Update(func(c *config.Config) { c.HA.TLSFingerprint = pin })
	return m, cfg, pin
}

// TestOneConnection: many calls use one keep-alive connection. A transport
// per call (the old way) opened one per call and left each open, with its
// goroutines and socket, until Home Assistant hung up.
func TestOneConnection(t *testing.T) {
	var conns atomic.Int32
	m, cfg, pin := pinnedCounting(t, &conns)
	ctx := context.Background()
	if err := m.Test(ctx); err != nil { // the first call makes the connection
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond) // its goroutines are up
	before := runtime.NumGoroutine()
	for i := range 20 {
		if _, err := m.Entities(ctx, fmt.Sprintf("domain%d", i)); err != nil { // no cache hit: a call each
			t.Fatal(err)
		}
	}
	time.Sleep(50 * time.Millisecond)
	if n := conns.Load(); n != 1 {
		t.Fatalf("%d connections to Home Assistant for 21 calls, want 1 (reused)", n)
	}
	if grew := runtime.NumGoroutine() - before; grew > 3 {
		t.Fatalf("%d more goroutines after 20 calls: a connection left open per call", grew)
	}

	// the pin changed: a new transport (the wrong pin connects, then fails
	// the handshake), and the old connection is closed
	cfg.Update(func(c *config.Config) { c.HA.TLSFingerprint = "00" + pin[2:] })
	var ce *CertError
	if err := m.Test(ctx); !errors.As(err, &ce) {
		t.Fatalf("wrong pin accepted: %v", err)
	}
	cfg.Update(func(c *config.Config) { c.HA.TLSFingerprint = pin })
	if err := m.Test(ctx); err != nil {
		t.Fatal(err)
	}
	if n := conns.Load(); n != 3 {
		t.Fatalf("%d connections after a pin change, want 3 (reused, refused, the new one's)", n)
	}
}

// TestEntitiesCachePrunes: an answer nobody asks for again doesn't stay in
// the cache forever (it used to: one entry per distinct ?domain= of the UI).
func TestEntitiesCachePrunes(t *testing.T) {
	var conns atomic.Int32
	m, _, _ := pinnedCounting(t, &conns)
	old := entitiesCache
	entitiesCache = 50 * time.Millisecond
	t.Cleanup(func() { entitiesCache = old })
	ctx := context.Background()
	for i := range 10 {
		if _, err := m.Entities(ctx, fmt.Sprintf("d%d", i)); err != nil {
			t.Fatal(err)
		}
	}
	m.mu.Lock()
	n := len(m.cache)
	m.mu.Unlock()
	if n != 10 {
		t.Fatalf("%d cached, want 10", n)
	}
	time.Sleep(80 * time.Millisecond)
	if _, err := m.Entities(ctx, "fresh"); err != nil {
		t.Fatal(err)
	}
	m.mu.Lock()
	n = len(m.cache)
	m.mu.Unlock()
	if n != 1 {
		t.Fatalf("%d cached after the answers expired, want 1 (the fresh one)", n)
	}
}
