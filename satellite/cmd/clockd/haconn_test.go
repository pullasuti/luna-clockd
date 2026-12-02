package main

import (
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"lenovo-satellite/internal/haapi"
	"lenovo-satellite/internal/output"
)

func TestOtherHost(t *testing.T) {
	for _, c := range []struct {
		in, ip string
		want   bool
	}{
		{"http://172.30.232.1:8123/api/tts_proxy/abc.flac", "192.0.2.50", true},
		{"https://homeassistant.local/api/x?y=1", "192.0.2.50", true},
		{"http://192.0.2.50:8123/a", "192.0.2.50", false}, // already there
		{"http://192.0.2.50:8123/a", "", false},           // no peer yet
	} {
		if got := otherHost(c.in, c.ip); got != c.want {
			t.Errorf("otherHost(%q, %q) = %v", c.in, c.ip, got)
		}
	}
}

// An answer URL whose host refuses is fetched again on the API peer's
// address, same port and path.
func TestFetchAudioViaPeer(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(wavHeader(16000, 1, 3200))
		w.Write(make([]byte, 3200))
	}))
	srv.Listener = ln
	srv.Start()
	defer srv.Close()
	port := ln.Addr().(*net.TCPAddr).Port
	u := "http://127.0.0.2:" + strconv.Itoa(port) + "/api/tts_proxy/x.wav" // nothing listens there
	log := slog.New(slog.DiscardHandler)

	buf := output.NewBuffer(5)
	if err := fetchAudio(log, u, buf, 10*time.Second); err == nil || !dialFailed(err) {
		t.Fatalf("without a second address: err %v, want a dial error", err)
	}
	buf = output.NewBuffer(5)
	if err := fetchAudioVia(log, u, "127.0.0.1", buf, 10*time.Second); err != nil {
		t.Fatalf("via the peer: %v", err)
	}
	if w, _ := buf.Progress(); w == 0 {
		t.Error("no audio via the peer")
	}
}

// HTTPS audio: a self-signed Home Assistant plays when its certificate is
// pinned, and the retry at the peer's address still checks the URL's name
// (the pin passes it; a certificate for another name does not).
func TestFetchAudioHTTPS(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Write(wavHeader(16000, 1, 3200))
		w.Write(make([]byte, 3200))
	}))
	srv.Listener = ln
	srv.StartTLS()
	defer srv.Close()
	pin := haapi.NormalizeFingerprint(hex.EncodeToString(sha256Of(srv.Certificate().Raw)))
	oldPin, oldRoots := mediaPin, haapi.Roots
	defer func() { mediaPin, haapi.Roots = oldPin, oldRoots }()
	haapi.Roots = func() *x509.CertPool { return x509.NewCertPool() }
	httpClient.Transport.(*http.Transport).CloseIdleConnections()
	log := slog.New(slog.DiscardHandler)
	port := strconv.Itoa(ln.Addr().(*net.TCPAddr).Port)
	direct := "https://127.0.0.1:" + port + "/api/tts_proxy/x.wav"
	moved := "https://127.0.0.2:" + port + "/api/tts_proxy/x.wav" // nothing listens there

	mediaPin = func() string { return "" }
	var ce *haapi.CertError
	if err := fetchAudio(log, direct, output.NewBuffer(5), 10*time.Second); !errors.As(err, &ce) {
		t.Fatalf("self-signed, no pin: %v, want a certificate error", err)
	}
	mediaPin = func() string { return pin }
	buf := output.NewBuffer(5)
	if err := fetchAudio(log, direct, buf, 10*time.Second); err != nil {
		t.Fatalf("pinned: %v", err)
	}
	if w, _ := buf.Progress(); w == 0 {
		t.Error("no audio")
	}
	httpClient.Transport.(*http.Transport).CloseIdleConnections()
	if err := fetchAudioVia(log, moved, "127.0.0.1", output.NewBuffer(5), 10*time.Second); err != nil {
		t.Fatalf("pinned, via the peer: %v", err)
	}
	// no pin, the test cert trusted as a CA: valid for 127.0.0.1, not for
	// 127.0.0.2, so the retry at the peer must still fail on the name
	mediaPin = func() string { return "" }
	trusted := x509.NewCertPool()
	trusted.AddCert(srv.Certificate())
	haapi.Roots = func() *x509.CertPool { return trusted }
	httpClient.Transport.(*http.Transport).CloseIdleConnections()
	if err := fetchAudioVia(log, moved, "127.0.0.1", output.NewBuffer(5), 10*time.Second); !errors.As(err, &ce) {
		t.Fatalf("via the peer, cert for another name: %v, want a certificate error", err)
	}
	if err := fetchAudio(log, direct, output.NewBuffer(5), 10*time.Second); err != nil {
		t.Fatalf("trusted CA, right name: %v", err)
	}
}

func sha256Of(b []byte) []byte {
	s := sha256.Sum256(b)
	return s[:]
}

// A full queue drops instead of blocking the caller (the mic goroutine).
func TestHAQueueDrops(t *testing.T) {
	q := &haQueue{log: slog.New(slog.DiscardHandler), ch: make(chan func(), 2)} // no sender: stalled
	done := make(chan struct{})
	go func() {
		for i := 0; i < 5; i++ {
			q.send(func() {})
		}
		close(done)
	}()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("send blocked on a full queue")
	}
	if n := q.dropped.Load(); n != 3 {
		t.Errorf("dropped %d, want 3", n)
	}
}

func TestDialFailed(t *testing.T) {
	if dialFailed(errors.New("500 Internal Server Error")) {
		t.Error("an HTTP error counted as a dial failure")
	}
	_, err := net.DialTimeout("tcp", "127.0.0.2:1", time.Second)
	if err == nil || !dialFailed(err) {
		t.Errorf("refused connection: %v not a dial failure", err)
	}
}
