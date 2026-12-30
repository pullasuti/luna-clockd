package main

import (
	"bytes"
	"context"
	"fmt"
	"log/slog"
	"net"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"lenovo-satellite/internal/board"
)

func TestAdvertisedIPs(t *testing.T) {
	ip := net.ParseIP
	for _, c := range []struct {
		in   map[string][]net.IP
		want string
	}{
		// setup only: phones on the hotspot find the clock by name
		{map[string][]net.IP{"uap0": {ip("192.168.255.249"), ip("fe80::1")}}, "[192.168.255.249]"},
		// joined the home network while the hotspot is still up: home address only
		{map[string][]net.IP{"uap0": {ip("192.168.255.249")}, "wlan0": {ip("192.0.2.10"), ip("fe80::2"), ip("2001:db8::5")}},
			"[192.0.2.10 2001:db8::5]"},
		{map[string][]net.IP{"wlan0": {ip("192.0.2.10")}, "lo": {ip("127.0.0.1")}}, "[192.0.2.10]"},
		// the USB cable's network: never, also not before the Wi-Fi has its address
		{map[string][]net.IP{"usb0": {ip("198.51.100.1")}, "wlan0": {ip("192.0.2.10")}}, "[192.0.2.10]"},
		{map[string][]net.IP{"usb0": {ip("198.51.100.1")}, "wlan0": {ip("fe80::2")}}, "[]"},
		{map[string][]net.IP{"usb0": {ip("198.51.100.1")}}, "[]"},
		{map[string][]net.IP{}, "[]"},
	} {
		if got := fmt.Sprint(advertisedIPs(c.in)); got != c.want {
			t.Errorf("%v: %s, want %s", c.in, got, c.want)
		}
	}
}

// fakeRegistered stands in for zeroconf's Server: the TXT records it was
// given, in order, and whether it was shut down.
type fakeRegistered struct {
	texts  [][]string
	closed bool
}

func (f *fakeRegistered) SetText(txt []string) { f.texts = append(f.texts, txt) }
func (f *fakeRegistered) Shutdown()            { f.closed = true }

// txtLogSink is a log sink the test reads while the logged goroutine runs.
type txtLogSink struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (s *txtLogSink) Write(p []byte) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.Write(p)
}
func (s *txtLogSink) String() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.buf.String()
}

// A TXT change reaches the registered service live (zeroconf's SetText, as
// runMDNS's watcher does it): the new records, announced once; a signal
// that changes nothing, or while nothing is registered (no address yet),
// announces nothing; the records given at the registration count as on the
// air. This is the label's path from a save to the other clocks' pickers
// without a restart.
func TestTXTChangeReachesTheService(t *testing.T) {
	label := ""
	get := func() []string { return peerTXT("halo-7a8b", "Echo Dot 7A8B", label, board.Biscuit) }
	changed, done := make(chan struct{}), make(chan struct{}, 1)
	var reg extraReg
	var mu sync.Mutex
	buf := &txtLogSink{}
	log := slog.New(slog.NewTextHandler(buf, nil))
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go watchTXT(ctx, log, changed, get, func(txt []string) bool {
		mu.Lock()
		defer mu.Unlock()
		defer func() { done <- struct{}{} }() // the signal was handled
		return reg.setText(txt)
	}, peerService)
	kick := func() { changed <- struct{}{}; <-done }
	// nothing registered yet (no address): a change is not announced, and
	// the next registration reads the current records
	label = "Living room"
	kick()
	mu.Lock()
	got := reg.txt
	mu.Unlock()
	if got != nil {
		t.Errorf("announced without a server: %v", got)
	}
	srv := &fakeRegistered{}
	mu.Lock()
	reg = extraReg{srv: srv, txt: get()}
	mu.Unlock()
	kick() // the same records as at the registration: nothing
	if len(srv.texts) != 0 {
		t.Errorf("an unchanged signal announced %v", srv.texts)
	}
	label = "Bedroom"
	kick()
	if len(srv.texts) != 1 || !slices.Contains(srv.texts[0], "label=Bedroom") || hasRecord(srv.texts[0], "label=Living") {
		t.Errorf("the new label was not announced alone: %v", srv.texts)
	}
	// the watcher logs after it announced: give it a moment
	waitFor(t, "the change's log line", 2*time.Second, func() bool { return strings.Contains(buf.String(), "TXT records changed") })
	if strings.Count(buf.String(), "TXT records changed") != 1 || !strings.Contains(buf.String(), "service=_http._tcp") {
		t.Errorf("one log line per change, naming the service, got %q", buf.String())
	}
	label = "" // the label removed: the records without it
	kick()
	if len(srv.texts) != 2 || hasRecord(srv.texts[1], "label") || !slices.Contains(srv.texts[1], "kind=dot") {
		t.Errorf("a removed label: %v", srv.texts)
	}
	cancel()
	srv.Shutdown()
	if !srv.closed {
		t.Error("Shutdown reaches the server")
	}
}
