package main

import (
	"context"
	"log/slog"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"lenovo-satellite/internal/wifi"
)

func testDHCP(t *testing.T) (*dhcpClient, *int) {
	t.Helper()
	dir := t.TempDir()
	sent := 0
	d := &dhcpClient{pidFile: filepath.Join(dir, "pid"), stamp: filepath.Join(dir, "lease"), watcher: filepath.Join(dir, "watch"),
		signal:  func(int) error { sent++; return nil },
		hasAddr: func() bool { return true }}
	return d, &sent
}

// A change to another network on the same subnet keeps the old address on
// wlan0 the whole time: only the DHCP answer (the stamp dhcp.sh rewrites)
// says the new network works.
func TestDHCPWaitNeedsAnAnswerNotJustAnAddress(t *testing.T) {
	d, sent := testDHCP(t)
	// "udhcpc" must be in the pid's command line: this test binary's own is not
	os.WriteFile(d.pidFile, []byte(strconv.Itoa(os.Getpid())), 0o644)
	if d.renew() {
		t.Fatal("signalled a process that is not udhcpc")
	}
	// without our udhcpc (use-dhcpcd) an address is all there is to wait for
	if _, err := d.wait(context.Background()); err != nil {
		t.Fatal(err)
	}

	// pretend a renew went out when the stamp was last written
	os.WriteFile(d.stamp, []byte("bound 192.0.2.9\n"), 0o644)
	old := time.Now().Add(-time.Minute)
	os.Chtimes(d.stamp, old, old)
	d.sentAt, d.before = time.Now(), d.stampTime()

	ctx, cancel := context.WithTimeout(context.Background(), 400*time.Millisecond)
	defer cancel()
	if _, err := d.wait(ctx); err == nil {
		t.Fatal("an address without an answer from the network counted as connected")
	}
	go func() {
		time.Sleep(150 * time.Millisecond)
		os.WriteFile(d.stamp, []byte("renew 192.0.2.9\n"), 0o644) // same address, new answer
	}()
	ctx2, cancel2 := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel2()
	if _, err := d.wait(ctx2); err != nil {
		t.Fatal("the answer was not noticed:", err)
	}
	if *sent != 0 {
		t.Fatalf("signals sent: %d", *sent)
	}
}

func TestPidOfChecksTheCommand(t *testing.T) {
	f := filepath.Join(t.TempDir(), "pid")
	os.WriteFile(f, []byte(strconv.Itoa(os.Getpid())+"\n"), 0o644)
	if pidOf(f, ".test") != os.Getpid() { // go test binaries are named <pkg>.test
		t.Fatal("own pid not found by command")
	}
	if pidOf(f, "udhcpc") != 0 {
		t.Fatal("a reused pid of another program was accepted")
	}
	os.WriteFile(f, []byte("1"), 0o644)
	if pidOf(f, "") != 0 {
		t.Fatal("pid 1 accepted")
	}
}

// On a network without an address: asked for again at the second check in a row,
// not while the address is there or the clock is on no network.
func TestLostAddress(t *testing.T) {
	d, sent := testDHCP(t)
	udhcpc := exec.Command("sh", "-c", "sleep 30; :", "udhcpc") // the name is in its command line
	if err := udhcpc.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { udhcpc.Process.Kill(); udhcpc.Wait() })
	os.WriteFile(d.pidFile, []byte(strconv.Itoa(udhcpc.Process.Pid)), 0o644)
	for i := 0; pidOf(d.pidFile, "udhcpc") == 0; i++ { // /proc may show the new command line a moment later
		if i == 500 {
			t.Fatal("the stand-in for udhcpc did not start")
		}
		time.Sleep(10 * time.Millisecond)
	}
	addr, state := true, "COMPLETED"
	d.hasAddr = func() bool { return addr }
	w := &wifiWatch{log: slog.New(slog.DiscardHandler), dhcp: d}
	check := func(what string, want int) {
		t.Helper()
		w.lostAddress(func() wifi.Status { return wifi.Status{State: state} })
		if *sent != want {
			t.Fatalf("%s: asked %d times, want %d", what, *sent, want)
		}
	}
	check("an address", 0)
	addr = false
	check("gone, first check", 0)
	addr = true
	check("back by itself", 0)
	addr, state = false, "SCANNING"
	check("no network", 0)
	check("still no network", 0)
	state = "COMPLETED"
	check("on a network, no address", 1)
	d.sentAt = time.Time{} // the time between two checks
	check("the next check waits for the answer", 1)
	check("no answer: again", 2)
}
