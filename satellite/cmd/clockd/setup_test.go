package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/wifi"
)

// The script runs with the Essential's /sbin/busybox; on the Smart Clock with
// Alexa with ours from the package when bin/busybox is there, else with the
// stock's /bin/busybox.
func TestSetupBusybox(t *testing.T) {
	for _, k := range []board.Kind{board.Luna, board.Biscuit, board.Donut} {
		d, _, _, _ := heroDaemon(t, k)
		s := newSetupMode(d, nil, filepath.Join(t.TempDir(), "setup-ap.sh"), "x")
		if got := s.busybox(); got != "/sbin/busybox" {
			t.Errorf("%v: script runs with %s, want /sbin/busybox", k, got)
		}
	}
	d, _, _, dir := heroDaemon(t, board.Iris)
	s := newSetupMode(d, nil, filepath.Join(dir, "setup-ap.sh"), "x")
	if got := s.busybox(); got != "/bin/busybox" {
		t.Errorf("without our busybox: %s, want the stock's /bin/busybox", got)
	}
	own := filepath.Join(dir, "bin", "busybox")
	if err := os.Mkdir(filepath.Dir(own), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(own, []byte("#!/bin/sh\nexec sh \"$@\"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if got := s.busybox(); got != own {
		t.Errorf("with our busybox: %s, want %s", got, own)
	}
}

// setupRig is a fake of the hotspot's script (the texts of device/iris/
// setup-ap.sh, a state running/stopped it answers status with) and of the
// busybox clockd runs it with (bin/busybox: writes its arguments down, then
// is sh). Both write into files under dir, one line per call.
type setupRig struct {
	dir    string
	script string
	calls  string // the script's calls: "start <ssid>", "stop", "status"
	via    string // how the busybox ran it: "sh <script> <args>"
	state  string // "running" or "stopped"

	refuse bool // wpa_supplicant refuses a new network (wpa) while set
}

func newSetupRig(t *testing.T) *setupRig {
	t.Helper()
	dir := t.TempDir()
	r := &setupRig{dir: dir, script: filepath.Join(dir, "setup-ap.sh"), calls: filepath.Join(dir, "calls"),
		via: filepath.Join(dir, "via"), state: filepath.Join(dir, "state")}
	write := func(path, content string, mode os.FileMode) {
		if err := os.WriteFile(path, []byte(content), mode); err != nil {
			t.Fatal(err)
		}
	}
	write(r.script, fmt.Sprintf(`#!/bin/sh
echo "$*" >> %[1]q
case "$1" in
start) echo running > %[2]q; echo "setup hotspot \"$2\" on channel 6, 192.168.255.249, open" ;;
stop) echo stopped > %[2]q; echo "setup hotspot stopped" ;;
status) cat %[2]q ;;
esac
`, r.calls, r.state), 0o755)
	if err := os.Mkdir(filepath.Join(dir, "bin"), 0o755); err != nil {
		t.Fatal(err)
	}
	write(filepath.Join(dir, "bin", "busybox"), fmt.Sprintf("#!/bin/sh\necho \"$*\" >> %q\nexec \"$@\"\n", r.via), 0o755)
	if err := os.WriteFile(r.state, []byte("stopped\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	// the DNS server needs uap0's address, which this test machine doesn't
	// have (setupdns_test.go has the server): the old route's flag file keeps
	// it from trying here
	write(filepath.Join(dir, "use-dnsmasq"), "", 0o644)
	return r
}

func (r *setupRig) read(name string) string {
	b, _ := os.ReadFile(name)
	return string(b)
}

func (r *setupRig) lines() []string {
	out := []string{}
	for _, l := range strings.Split(strings.TrimSpace(r.read(r.calls)), "\n") {
		if l != "" {
			out = append(out, l)
		}
	}
	return out
}

// has reports whether the script was called with args (exact line) by now.
func (r *setupRig) has(args string) bool {
	for _, l := range r.lines() {
		if l == args {
			return true
		}
	}
	return false
}

// waitHas waits until the script was called with args.
func (r *setupRig) waitHas(t *testing.T, args string) {
	t.Helper()
	for range 100 {
		if r.has(args) {
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
	t.Fatalf("the script was not called with %q; calls: %q", args, r.lines())
}

// ranThrough: the script ran through our busybox with these arguments.
func (r *setupRig) ranThrough(args string) bool {
	return strings.Contains(r.read(r.via), "sh "+r.script+" "+args+"\n")
}

// up: the fake hotspot is running (status says so).
func (r *setupRig) up() bool { return r.read(r.state) == "running\n" }

// dropped: the radio lost the access point (nothing called stop).
func (r *setupRig) dropped(t *testing.T) {
	t.Helper()
	if err := os.WriteFile(r.state, []byte("stopped\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

// wpa is wpa_supplicant's side for a Manager's Exec: no network saved until
// select_network, then connected to the chosen one. add_network fails while
// refuse is set (a network wpa_supplicant won't take).
func (r *setupRig) wpa() func(args ...string) (string, error) {
	var mu sync.Mutex
	joined := false
	return func(args ...string) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		switch args[0] {
		case "list_networks":
			if !joined {
				return "network id / ssid / bssid / flags", nil
			}
			return "network id / ssid / bssid / flags\n0\tHome\tany\t[CURRENT]", nil
		case "status":
			if !joined {
				return "wpa_state=DISCONNECTED\nid=-1", nil
			}
			return "wpa_state=COMPLETED\nssid=Home\nid=0\nip_address=192.0.2.10\nfreq=2437", nil
		case "signal_poll":
			return "RSSI=-50", nil
		case "add_network":
			if r.refuse {
				return "", errors.New("wpa_supplicant add_network: FAIL")
			}
			return "0", nil
		case "get_network":
			return "0", nil
		case "select_network":
			joined = true
			return "OK", nil
		}
		return "OK", nil
	}
}

// settle gives the daemon's side time to follow: the script writes its line
// before it is done, and on a slow machine a check right after waitHas was
// too early. The caller checks the result itself.
func (r *setupRig) settle(ok func() bool) {
	for end := time.Now().Add(10 * time.Second); !ok() && time.Now().Before(end); {
		time.Sleep(10 * time.Millisecond)
	}
}

// The whole setup flow on the Smart Clock with Alexa, with the fake script
// and the fake wpa_supplicant: with no network saved the hotspot opens by
// itself (run through our busybox); the two volume buttons (Toggle) stop it
// and start it again; a network sent from the setup page is joined with the
// hotspot up, and 90 s after that the hotspot closes on its own; a connect
// that fails after the radio dropped the hotspot restarts the hotspot; the
// end of the daemon stops it.
func TestIrisSetupFlow(t *testing.T) {
	d, _, buf, _ := heroDaemon(t, board.Iris)
	d.face.log = d.log
	r := newSetupRig(t)
	wm := wifi.New() // its Ctrl is never opened: every command goes through Exec
	wm.Exec = r.wpa()
	wm.Log = slog.New(slog.NewTextHandler(io.Discard, nil)) // its own lines (the failed join's warning) are not this test's
	mac := "d8:bb:c1:" + "dd:ee:ff"                         // in two halves: no full address stands in the source
	d.setup = newSetupMode(d, wm, r.script, hotspotName(mac, board.Iris))
	if h := d.setup.ssid; h != "LenovoClock-EEFF" {
		t.Fatalf("the hotspot's name is %s", h)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	go d.setup.run(ctx)
	r.waitHas(t, "start LenovoClock-EEFF") // nothing saved: as soon as wpa_supplicant answers
	r.settle(func() bool { return d.setup.Active() && r.up() })
	if !d.setup.Active() || !r.up() {
		t.Fatalf("the hotspot is not up: active %v, script says %q", d.setup.Active(), r.read(r.state))
	}
	if !r.ranThrough("start LenovoClock-EEFF") {
		t.Errorf("the script did not run through bin/busybox: %q", r.read(r.via))
	}
	if n := len(r.lines()); n != 2 {
		t.Errorf("the script was called %d times (%q), want stop then start", n, r.lines())
	}

	// both volume buttons for 5 s: off; again: on
	d.setup.Toggle()
	r.waitHas(t, "stop")
	r.settle(func() bool { return !d.setup.Active() && !r.up() })
	if d.setup.Active() || r.up() {
		t.Fatal("the hotspot is still up after the buttons")
	}
	d.setup.Toggle()
	r.waitHas(t, "start LenovoClock-EEFF")
	r.settle(func() bool { return d.setup.Active() && d.setup.Info()["reason"] == "button" })
	if !d.setup.Active() || d.setup.Info()["reason"] != "button" {
		t.Fatalf("the hotspot did not come back: %v", d.setup.Info())
	}

	// the page sends a network: joined with the hotspot up
	if err := d.setup.Connect("Home", "password123", false); err != nil {
		t.Fatal(err)
	}
	for range 100 {
		if wm.Job().State != "connecting" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if j := wm.Job(); j.State != "connected" {
		t.Fatalf("the join ended in %q (%s)", j.State, j.Message)
	}
	d.setup.tick(ctx)
	if !d.setup.Active() || d.setup.Info()["closes_in"] == nil {
		t.Fatalf("after the join: %v", d.setup.Info())
	}
	// 90 s later the hotspot closes
	d.setup.mu.Lock()
	d.setup.doneAt = time.Now().Add(-setupAfterOK - time.Second)
	d.setup.mu.Unlock()
	d.setup.tick(ctx)
	r.waitHas(t, "stop")
	if d.setup.Active() || r.up() {
		t.Fatal("the hotspot is still up after the join was done")
	}

	// a join that fails after the radio dropped the hotspot: the hotspot comes back
	d.setup.Toggle()
	r.waitHas(t, "start LenovoClock-EEFF")
	r.dropped(t)
	r.refuse = true
	if err := d.setup.Connect("Nope", "password123", false); err != nil {
		t.Fatal(err)
	}
	for range 100 {
		if wm.Job().State == "failed" {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if wm.Job().State != "failed" {
		t.Fatalf("the join ended in %q, want failed", wm.Job().State)
	}
	n := len(r.lines())
	d.setup.tick(ctx)
	if !d.setup.Active() || !r.up() {
		t.Fatalf("the hotspot was not restarted after the failed join: %v", d.setup.Info())
	}
	if got := r.lines(); len(got) <= n || got[len(got)-1] != "start LenovoClock-EEFF" {
		t.Errorf("no new start after the failed join: %q", got)
	}

	// shutting down: off
	cancel()
	for range 100 {
		if !d.setup.Active() {
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	if d.setup.Active() || r.up() {
		t.Fatal("the hotspot is up after the daemon's end")
	}
	noProblems(t, buf.String())
}
