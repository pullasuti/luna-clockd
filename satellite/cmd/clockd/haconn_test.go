package main

import (
	"bufio"
	"context"
	"crypto/sha256"
	"crypto/x509"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"google.golang.org/protobuf/proto"

	esphome "github.com/ygelfand/go-esphome-device"
	"github.com/ygelfand/go-esphome-device/api"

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
	// the host is remembered: the next fetch goes to the peer at once
	host := "127.0.0.2:" + strconv.Itoa(port)
	if !unreachable.known(host) {
		t.Fatal("the unreachable host is not remembered")
	}
	if err := fetchAudioVia(log, u, "127.0.0.1", output.NewBuffer(5), 10*time.Second); err != nil || !unreachable.known(host) {
		t.Fatalf("the second fetch: %v (remembered %v)", err, unreachable.known(host))
	}
	// the peer failing too: forgotten, the URL as it is (still a dial error)
	httpClient.Transport.(*http.Transport).CloseIdleConnections() // a pooled connection for the URL's host is the peer's
	if err := fetchAudioVia(log, u, "127.0.0.3", output.NewBuffer(5), 10*time.Second); err == nil || unreachable.known(host) {
		t.Errorf("the peer gone too: %v, remembered %v", err, unreachable.known(host))
	}
	// an old mark runs out
	unreachable.mark(host)
	unreachable.mu.Lock()
	unreachable.m[host] = time.Now().Add(-unreachableFor - time.Second)
	unreachable.mu.Unlock()
	if unreachable.known(host) {
		t.Error("a mark older than unreachableFor still counts")
	}
	for in, want := range map[string]bool{
		"http://172.30.32.1:8123/api/tts_proxy/x.flac": true,
		"http://172.30.32.1:8123/media/local/a.mp3":    true,
		"http://radio.example/stream.mp3":              false,
	} {
		if haMediaURL(in) != want {
			t.Errorf("haMediaURL(%q) = %v", in, !want)
		}
	}
	if urlHostPort("https://ha.example/x") != "ha.example:443" || urlHostPort("http://10.0.0.5:8123/a") != "10.0.0.5:8123" {
		t.Error("urlHostPort")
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

// ---- the voice hold after a network cut (voiceHold; apiListener's idle timeout) ----

// apiClient is a minimal Home Assistant: the plaintext native API on one TCP connection.
type apiClient struct {
	t     testing.TB
	c     net.Conn
	r     *bufio.Reader
	pings atomic.Int64 // PingRequests from the device, read so far
	deaf  bool         // and never answered: Home Assistant has vanished behind a network cut
}

func dialAPIClient(t testing.TB, addr string) *apiClient {
	t.Helper()
	c, err := net.DialTimeout("tcp", addr, 2*time.Second)
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	p := &apiClient{t: t, c: c, r: bufio.NewReader(c)}
	t.Cleanup(func() { _ = c.Close() })
	return p
}

// write sends one message; send fails the test when that doesn't work.
func (p *apiClient) write(msg proto.Message) error {
	info, ok := esphome.Lookup(msg)
	if !ok {
		return fmt.Errorf("no api id for %T", msg)
	}
	data, err := proto.Marshal(msg)
	if err != nil {
		return err
	}
	b := binary.AppendUvarint(nil, 0) // the plaintext frame indicator
	b = binary.AppendUvarint(b, uint64(len(data)))
	b = binary.AppendUvarint(b, uint64(info.ID))
	_, err = p.c.Write(append(b, data...))
	return err
}

func (p *apiClient) send(msg proto.Message) {
	p.t.Helper()
	if err := p.write(msg); err != nil {
		p.t.Fatalf("write %T: %v", msg, err)
	}
}

// read returns the next message, or the read error (a timeout when nothing came within wait).
// Like aioesphomeapi, a PingRequest from the device is answered with a PingResponse before
// anything else, and counted in pings; a deaf client gets the PingRequest instead.
func (p *apiClient) read(wait time.Duration) (proto.Message, error) {
	_ = p.c.SetReadDeadline(time.Now().Add(wait))
	defer func() { _ = p.c.SetReadDeadline(time.Time{}) }()
	marker, err := binary.ReadUvarint(p.r)
	if err != nil {
		return nil, err
	}
	if marker != 0 {
		return nil, fmt.Errorf("frame indicator %d, want 0", marker)
	}
	n, err := binary.ReadUvarint(p.r)
	if err != nil {
		return nil, err
	}
	id, err := binary.ReadUvarint(p.r)
	if err != nil {
		return nil, err
	}
	data := make([]byte, n)
	if _, err := io.ReadFull(p.r, data); err != nil {
		return nil, err
	}
	msg, ok := esphome.NewMessage(uint32(id))
	if !ok {
		return nil, fmt.Errorf("unknown message id %d", id)
	}
	if err := proto.Unmarshal(data, msg); err != nil {
		return nil, err
	}
	if _, ok := msg.(*api.PingRequest); !ok {
		return msg, nil
	}
	p.pings.Add(1)
	if p.deaf {
		return msg, nil
	}
	if err := p.write(&api.PingResponse{}); err != nil {
		return nil, err
	}
	return p.read(wait)
}

// expect fails unless a message of that protobuf name arrives within wait.
func (p *apiClient) expect(wait time.Duration, name string) proto.Message {
	p.t.Helper()
	msg, err := p.read(wait)
	if err != nil {
		p.t.Fatalf("waiting for %s: %v", name, err)
	}
	if got := string(msg.ProtoReflect().Descriptor().Name()); got != name {
		p.t.Fatalf("got %s, want %s", got, name)
	}
	return msg
}

func (p *apiClient) hello() {
	p.t.Helper()
	p.send(&api.HelloRequest{ClientInfo: "test Home Assistant", ApiVersionMajor: 1, ApiVersionMinor: 12})
	p.expect(2*time.Second, "HelloResponse")
}

// subscribeVoice is what Home Assistant sends once per connection and never again on it.
func (p *apiClient) subscribeVoice() {
	p.t.Helper()
	p.send(&api.SubscribeVoiceAssistantRequest{
		Subscribe: true,
		Flags:     uint32(api.VoiceAssistantSubscribeFlag_VOICE_ASSISTANT_SUBSCRIBE_API_AUDIO),
	})
}

// subscribeStates takes entity state updates and reads the ones sent at once.
func (p *apiClient) subscribeStates() {
	p.t.Helper()
	p.send(&api.SubscribeStatesRequest{})
	p.expect(2*time.Second, "SwitchStateResponse")
}

// ping gets its pong: the connection is still served. Everything sent before it has
// been handled by then (one read loop per connection).
func (p *apiClient) ping() {
	p.t.Helper()
	p.send(&api.PingRequest{})
	p.expect(2*time.Second, "PingResponse")
}

// subEvents records the satellite's OnSubscribed notifications from any goroutine.
type subEvents struct {
	mu sync.Mutex
	v  []bool
}

func (s *subEvents) add(on bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.v = append(s.v, on)
}

func (s *subEvents) get() []bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return slices.Clone(s.v)
}

// logRecorder keeps the warnings and errors a test server logs; the one about plaintext at
// start is expected. A message the chain has no case for (Home Assistant's PingResponse) must
// pass through silently.
type logRecorder struct {
	mu  sync.Mutex
	bad []string
}

func (r *logRecorder) Enabled(_ context.Context, l slog.Level) bool { return l >= slog.LevelWarn }

func (r *logRecorder) Handle(_ context.Context, rec slog.Record) error {
	if !strings.HasPrefix(rec.Message, "plaintext api") {
		r.mu.Lock()
		r.bad = append(r.bad, rec.Message)
		r.mu.Unlock()
	}
	return nil
}

func (r *logRecorder) WithAttrs([]slog.Attr) slog.Handler { return r }
func (r *logRecorder) WithGroup(string) slog.Handler      { return r }

func (r *logRecorder) messages() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.bad)
}

// voiceTestServer serves the satellite the way clockd does: through apiListener with idle as its
// idle time and a pinger with ping as its quiet time, with one switch entity; it returns the
// switch and the address. A warning or error the server logs fails the test.
func voiceTestServer(t testing.TB, sat *esphome.VoiceSatellite, idle, ping time.Duration) (*esphome.Switch, string) {
	t.Helper()
	ents := esphome.NewEntities()
	sw := &esphome.Switch{Base: esphome.Base{ObjectID: "mute", Name: "Mute"}}
	if err := ents.Add(sw); err != nil {
		t.Fatal(err)
	}
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	rec := &logRecorder{}
	srv := &esphome.Server{
		Info:         esphome.Info{Name: "test-clock"},
		WriteTimeout: apiWriteTimeout,
		Handler: esphome.Chain(newAPIPinger(slog.New(rec), ping), ents,
			&voiceHold{sat: sat, log: slog.New(slog.DiscardHandler)}),
		Logger: slog.New(rec),
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = srv.Serve(ctx, apiListener{Listener: ln, peer: &atomic.Value{}, idle: idle})
	}()
	t.Cleanup(func() {
		cancel()
		<-done
		if bad := rec.messages(); len(bad) > 0 {
			t.Errorf("the server logged: %q", bad)
		}
	})
	return sw, ln.Addr().String()
}

func waitFor(t testing.TB, what string, timeout time.Duration, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for !cond() {
		if time.Now().After(deadline) {
			t.Fatalf("timed out waiting for %s", what)
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// startTurnGoesTo starts a turn and checks that its start reaches newClient, the connection
// that must hold the voice assistant, and that oldClient gets nothing (silence, or the closed
// connection's EOF).
func startTurnGoesTo(t *testing.T, sat *esphome.VoiceSatellite, newClient, oldClient *apiClient) {
	t.Helper()
	if err := sat.StartTurn("hey clock", nil); err != nil {
		t.Fatal(err)
	}
	req, ok := newClient.expect(2*time.Second, "VoiceAssistantRequest").(*api.VoiceAssistantRequest)
	if !ok || !req.GetStart() || req.GetWakeWordPhrase() != "hey clock" {
		t.Fatalf("turn start = %v", req)
	}
	if msg, err := oldClient.read(200 * time.Millisecond); err == nil {
		t.Fatalf("the old connection got %s, want silence", msg.ProtoReflect().Descriptor().Name())
	}
	newClient.send(&api.VoiceAssistantEventResponse{EventType: api.VoiceAssistantEvent_VOICE_ASSISTANT_RUN_END})
}

// The network cut as seen on the Dot (echo_dot_2/docs/halo-m5.md): Home Assistant's old
// connection still holds the voice assistant when its new connection subscribes, and the
// library refuses the new one. The new subscription takes the hold over and gets the turns;
// the old connection keeps everything else.
func TestVoiceHoldMovesToNewConnection(t *testing.T) {
	events := &subEvents{}
	sat := &esphome.VoiceSatellite{OnSubscribed: events.add}
	sw, addr := voiceTestServer(t, sat, time.Hour, time.Hour) // only the takeover is under test here

	a := dialAPIClient(t, addr)
	a.hello()
	a.subscribeStates()
	a.subscribeVoice()
	waitFor(t, "the first subscription", 2*time.Second, sat.Subscribed)

	b := dialAPIClient(t, addr) // Home Assistant's connection after the cut
	b.hello()
	b.subscribeStates()
	b.subscribeVoice()
	b.ping() // the subscription has been handled by now

	startTurnGoesTo(t, sat, b, a)
	a.ping()
	b.ping()
	sw.Set(true)
	a.expect(2*time.Second, "SwitchStateResponse")
	b.expect(2*time.Second, "SwitchStateResponse")
	if got := events.get(); !slices.Equal(got, []bool{true, false, true}) {
		t.Errorf("notifications %v, want the old holder's loss and the new one's gain", got)
	}
}

// Home Assistant resets the old connection a while later (15 s on the Dot): the new one keeps
// the hold.
func TestVoiceHoldSurvivesOldConnectionClose(t *testing.T) {
	events := &subEvents{}
	sat := &esphome.VoiceSatellite{OnSubscribed: events.add}
	_, addr := voiceTestServer(t, sat, time.Hour, time.Hour)

	a := dialAPIClient(t, addr)
	a.hello()
	a.subscribeVoice()
	waitFor(t, "the first subscription", 2*time.Second, sat.Subscribed)
	b := dialAPIClient(t, addr)
	b.hello()
	b.subscribeVoice()
	b.ping()
	startTurnGoesTo(t, sat, b, a)

	a.c.Close()
	time.Sleep(200 * time.Millisecond) // the server's read loop has seen the close
	if !sat.Subscribed() {
		t.Fatal("the hold was released with the old connection")
	}
	startTurnGoesTo(t, sat, b, a)
	if got := events.get(); !slices.Equal(got, []bool{true, false, true}) {
		t.Errorf("notifications %v, want none for the old connection's close", got)
	}
}

// The old connection unsubscribing (Home Assistant does that when it shuts a connection down)
// is not the holder's unsubscribe: a third connection still takes the assistant over.
func TestVoiceHoldIgnoresOldConnectionUnsubscribe(t *testing.T) {
	events := &subEvents{}
	sat := &esphome.VoiceSatellite{OnSubscribed: events.add}
	_, addr := voiceTestServer(t, sat, time.Hour, time.Hour)

	a := dialAPIClient(t, addr)
	a.hello()
	a.subscribeVoice()
	waitFor(t, "the first subscription", 2*time.Second, sat.Subscribed)
	b := dialAPIClient(t, addr)
	b.hello()
	b.subscribeVoice()
	b.ping()
	startTurnGoesTo(t, sat, b, a)

	a.send(&api.SubscribeVoiceAssistantRequest{})
	a.ping()
	if !sat.Subscribed() {
		t.Fatal("the old connection's unsubscribe released the voice assistant")
	}

	c := dialAPIClient(t, addr)
	c.hello()
	c.subscribeVoice()
	c.ping()
	startTurnGoesTo(t, sat, c, b)
	if got := events.get(); !slices.Equal(got, []bool{true, false, true, false, true}) {
		t.Errorf("notifications %v, want none for the old connection's unsubscribe", got)
	}
}

// A connection whose peer vanished behind a network cut (nothing comes back, not even to a
// ping) is dropped after the idle timeout instead of holding the voice assistant until something
// is written to it: the pings went out first, so it is the silence that closes it, not the
// pinger. One that keeps pinging itself (Home Assistant: every 20 s) is kept.
func TestIdleConnectionReleasesVoice(t *testing.T) {
	sat := &esphome.VoiceSatellite{}
	_, addr := voiceTestServer(t, sat, 600*time.Millisecond, 200*time.Millisecond)

	a := dialAPIClient(t, addr)
	a.hello()
	a.subscribeVoice()
	waitFor(t, "the subscription", 2*time.Second, sat.Subscribed)
	// Silent and deaf from here: the socket stays open, nothing is answered, no FIN.
	a.deaf = true
	start := time.Now()
	for {
		msg, err := a.read(3 * time.Second)
		if err != nil {
			break
		}
		if _, ok := msg.(*api.PingRequest); !ok {
			t.Fatalf("the silent connection got %s, want the pings only", msg.ProtoReflect().Descriptor().Name())
		}
	}
	waitFor(t, "the silent connection to be dropped", 3*time.Second, func() bool { return !sat.Subscribed() })
	if quiet := time.Since(start); quiet < 500*time.Millisecond {
		t.Errorf("dropped after %v, before the idle time (600 ms)", quiet)
	}
	if a.pings.Load() == 0 {
		t.Error("the device never pinged the silent connection")
	}

	b := dialAPIClient(t, addr)
	b.hello()
	b.subscribeVoice()
	b.ping()
	for end := time.Now().Add(600 * time.Millisecond); time.Now().Before(end); {
		b.ping()
		time.Sleep(50 * time.Millisecond)
	}
	if !sat.Subscribed() {
		t.Fatal("a pinging connection was dropped")
	}
}

// A device that reports often never gets a ping from Home Assistant: aioesphomeapi pings only
// when it has received nothing for 20 s, and any frame from the device cancels the pending ping
// (connection.py). So its connection reached the idle time without a frame in either direction,
// was closed, Home Assistant reconnected, and so on. clockd now pings a Home Assistant that has
// been silent for the ping time, and its PingResponse renews the idle time. The client here is
// that Home Assistant: nothing on its own, a PingResponse to every PingRequest, and it reads the
// device's state changes.
func TestChattyDeviceKeepsASilentHomeAssistant(t *testing.T) {
	sat := &esphome.VoiceSatellite{}
	sw, addr := voiceTestServer(t, sat, 600*time.Millisecond, 200*time.Millisecond)

	a := dialAPIClient(t, addr)
	a.hello()
	a.subscribeStates()
	a.subscribeVoice()
	waitFor(t, "the subscription", 2*time.Second, sat.Subscribed)

	// The device's traffic: a state change every 50 ms, read as Home Assistant reads it.
	readErr := make(chan error, 1)
	go func() {
		for {
			msg, err := a.read(2 * time.Second)
			if err != nil {
				readErr <- err
				return
			}
			if _, ok := msg.(*api.SwitchStateResponse); !ok {
				readErr <- fmt.Errorf("got %s, want a state", msg.ProtoReflect().Descriptor().Name())
				return
			}
		}
	}()
	for v, end := false, time.Now().Add(3*time.Second); time.Now().Before(end); v = !v {
		sw.Set(v)
		time.Sleep(50 * time.Millisecond)
	}
	if !sat.Subscribed() {
		t.Fatal("Home Assistant's connection was dropped: silent, but answering")
	}
	if n := a.pings.Load(); n < 5 || n > 20 {
		t.Errorf("answered %d pings in 3 s, want one per 200 ms of silence (about 15)", n)
	}
	select {
	case err := <-readErr:
		t.Fatalf("reading: %v", err)
	default:
	}
}

// A clean disconnect releases the hold at once, not after the idle timeout.
func TestDisconnectReleasesVoiceAtOnce(t *testing.T) {
	sat := &esphome.VoiceSatellite{}
	_, addr := voiceTestServer(t, sat, time.Hour, time.Hour)

	a := dialAPIClient(t, addr)
	a.hello()
	a.subscribeVoice()
	waitFor(t, "the subscription", 2*time.Second, sat.Subscribed)
	a.send(&api.DisconnectRequest{})
	a.expect(2*time.Second, "DisconnectResponse")
	waitFor(t, "the release", 2*time.Second, func() bool { return !sat.Subscribed() })

	b := dialAPIClient(t, addr)
	b.hello()
	b.subscribeVoice()
	b.ping()
	startTurnGoesTo(t, sat, b, a)
}
