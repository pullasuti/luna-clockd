package output

import (
	"bytes"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"runtime"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"unsafe"

	"github.com/yobert/alsa"
	"golang.org/x/sys/unix"

	"lenovo-satellite/internal/board"
)

// yobert/alsa's open file is where RecoverPCM looks for it (the library
// has no accessor): found by name on this version, and reported as "not
// open" on a device that was never opened rather than crashing.
func TestPcmFd(t *testing.T) {
	d := &alsa.Device{}
	if _, err := pcmFd(d); !errors.Is(err, errNotOpen) {
		t.Errorf("a closed device: %v, want %v", err, errNotOpen)
	}
	if _, err := pcmFd(nil); !errors.Is(err, errNotOpen) {
		t.Errorf("no device: %v, want %v", err, errNotOpen)
	}
}

// The status file's state and avail_max, by the path; nothing to read on a
// machine without the card (the on-card test reads the real one).
func TestPCMStatusPath(t *testing.T) {
	if s, a := PCMStatus(&alsa.Device{Path: "/dev/snd/pcmC0D23p"}); s != "" || a != "" {
		t.Errorf("a status without the card: %q %q", s, a)
	}
	if _, _, ok := pcmStatus(nil); ok {
		t.Error("no device is no status")
	}
	for _, p := range []string{"", "/dev/snd/controlC0", "/dev/snd/pcm", "/dev/snd/pcm23p"} {
		if _, _, ok := pcmStatus(&alsa.Device{Path: p}); ok {
			t.Errorf("%q: a status", p)
		}
	}
}

// A write error on the clock is what it always was: the session ends and
// Run reopens the device, nothing counted, nothing recovered, no line. On
// the Dot the stream's state decides: an xrun (XRUN, SUSPENDED) is counted
// and recovered on the open device (here: no device, so the recovery fails
// and the session ends as well, one INFO and one WARN line); a RUNNING
// stream was not xrunned: nothing counted, the write is tried again.
func TestXrunPolicy(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	boom := errors.New("ioctl write (24 bytes) 0x4150 failed: broken pipe")

	o := &Output{Log: log, prof: profileFor(board.Luna)}
	if err := o.recoverXrun(nil, boom); !errors.Is(err, boom) || o.Xruns() != 0 || buf.Len() != 0 {
		t.Errorf("clock: a write error must end the session as before: %v, xruns %d, log %q", err, o.Xruns(), buf.String())
	}

	o = &Output{Log: log, prof: profileFor(board.Biscuit)}
	for _, state := range []string{"XRUN", "SUSPENDED"} {
		buf.Reset()
		if err := o.recover(nil, boom, state, "8192"); !errors.Is(err, boom) || o.Xruns() < 1 {
			t.Errorf("%s: the failed recovery ends the session: %v, xruns %d", state, err, o.Xruns())
		}
		l := buf.String()
		if n := strings.Count(l, "\n"); n != 2 || !strings.Contains(l, "playback xrun: recovering on the open device") ||
			!strings.Contains(l, "state="+state) || !strings.Contains(l, "avail_max=8192") || !strings.Contains(l, "prepare failed, reopening the device") {
			t.Errorf("%s: one INFO line for the xrun, one WARN for the failed recovery: %q", state, l)
		}
	}
	n := o.Xruns()
	buf.Reset()
	if err := o.recover(nil, boom, "RUNNING", "4096"); err != nil || o.Xruns() != n || buf.Len() != 0 {
		t.Errorf("RUNNING: an interrupted write is tried again, not an xrun: %v, xruns %d, log %q", err, o.Xruns(), buf.String())
	}
	buf.Reset()
	if err := o.recover(nil, boom, "", ""); !errors.Is(err, boom) || o.Xruns() != n || strings.Count(buf.String(), "\n") != 1 ||
		!strings.Contains(buf.String(), "write failed, reopening the device (route kept)") {
		t.Errorf("no state: the session ends, the route kept: %v, log %q", err, buf.String())
	}
	// a burst: the device does not stay running; the session ends instead
	o = &Output{Log: log, prof: profileFor(board.Biscuit)}
	buf.Reset()
	var last error
	for i := 0; i < xrunBurst+1; i++ {
		last = o.recover(nil, boom, "XRUN", "0")
	}
	if !errors.Is(last, boom) || o.Xruns() != xrunBurst+1 || strings.Count(buf.String(), "too many in a row, reopening the device") != 1 {
		t.Errorf("burst: %v, xruns %d, log %q", last, o.Xruns(), buf.String())
	}
}

// The board's route (the Dot's speaker path, amplifier off and on) runs at
// the first session and again after a session that did not last startGrace
// (a start that failed: the reopen sets it up as before). A session that
// ran, then ended in an xrun, is reopened with the route as it is. A setup
// that fails is run again on the next open.
func TestRouteAfterXrunKept(t *testing.T) {
	n := 0
	o := &Output{Log: slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)),
		prof: profile{setup: func(*Output) error { n++; return nil }}}
	o.route() // the first session
	if n != 1 || !o.routeUp {
		t.Fatalf("first session: %d setups, routeUp %v", n, o.routeUp)
	}
	o.started = time.Now().Add(-time.Minute) // it ran for a minute, then xran
	if err := o.route(); err != nil || n != 1 {
		t.Fatalf("reopen after a minute: %v, %d setups (want 1: the route kept)", err, n)
	}
	o.started = time.Now().Add(-time.Second) // the next start failed at once
	if err := o.route(); err != nil || n != 2 {
		t.Fatalf("reopen after a second: %v, %d setups (want 2: the route set up again)", err, n)
	}
	refused := errors.New("no mixer")
	o = &Output{Log: slog.Default(), prof: profile{setup: func(*Output) error { n++; return refused }}}
	if err := o.route(); !errors.Is(err, refused) || o.routeUp {
		t.Fatalf("a refused setup: %v, routeUp %v", err, o.routeUp)
	}
	o.prof.setup = func(*Output) error { n++; return nil }
	o.started = time.Now().Add(-time.Minute)
	if err := o.route(); err != nil || !o.routeUp || n != 4 {
		t.Fatalf("the next open runs it again: %v routeUp %v n %d", err, o.routeUp, n)
	}
	o = &Output{Log: slog.Default(), prof: luna} // the clock has no route
	o.started = time.Now().Add(-time.Second)
	if err := o.route(); err != nil || o.routeUp {
		t.Fatalf("clock: %v routeUp %v", err, o.routeUp)
	}
}

// On the Echo Dot 2 (CLOCKD_PCM=1, both devices free: clockd stopped): the
// ring's sizes and the recovery on the open PCM. Writes silence only.
func TestDotXrunOnCard(t *testing.T) {
	if os.Getenv("CLOCKD_PCM") == "" {
		t.Skip("set CLOCKD_PCM=1 on the Dot to run it")
	}
	const proc = "/proc/asound/card0/pcm23p/sub0/"
	// the writes run like the playback loop's: on a real-time thread (a
	// plain thread on the loaded Dot is starved for longer than the ring,
	// and the stream underruns before the test can look at it)
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := RealtimeThread(40); err != nil {
		t.Logf("real-time: %v", err)
	}
	if b, err := os.ReadFile(fmt.Sprintf("/proc/self/task/%d/stat", syscall.Gettid())); err == nil {
		if _, rest, ok := strings.Cut(string(b), ") "); ok {
			if f := strings.Fields(rest); len(f) > 40 {
				t.Logf("thread policy %s (1 = SCHED_FIFO), rt_priority %s, nice %s", f[38], f[37], f[16])
			}
		}
	}
	status := func() string {
		s, a := PCMStatus(&alsa.Device{Path: "/dev/snd/pcmC0D23p"})
		if a != "" {
			s += " avail_max=" + a
		}
		return s
	}
	for _, size := range [][2]int{{1024, 4096}, {2048, 8192}, {2048, 4096}, {3072, 12288}, {4096, 16384}} {
		p := biscuit
		p.period, p.buffer = size[0], size[1]
		dev, cards, err := openDevice(p, p.devFormat())
		if err != nil {
			t.Logf("period %d x buffer %d: %v", size[0], size[1], err)
			continue
		}
		hw, _ := os.ReadFile(proc + "hw_params")
		t.Logf("period %d x buffer %d: %s", size[0], size[1], strings.Join(strings.Fields(string(hw)), " "))
		dev.Close()
		alsa.CloseCards(cards)
	}

	p := biscuit
	dev, cards, err := openDevice(p, p.devFormat())
	if err != nil {
		t.Fatal(err)
	}
	defer alsa.CloseCards(cards)
	defer dev.Close()
	pcm, err := PCMFile(dev)
	if err != nil {
		t.Fatal(err)
	}
	silence := make([]byte, p.period*Channels*p.sample)
	write := func() error { return WriteFrames(pcm, silence, p.period, dev.BytesPerFrame()) }
	period := p.latency()
	t0 := time.Now()
	for i := 0; i < p.buffer/p.period; i++ { // the ring fills: the stream starts
		if err := write(); err != nil {
			t.Fatal(err)
		}
	}
	t.Logf("the fill took %v (the stream started at its last write)", time.Since(t0))
	if s := status(); !strings.HasPrefix(s, "RUNNING") {
		t.Fatalf("after the fill: %s", s)
	}
	// the writer stalls longer than the ring: the underrun. (A Go timer
	// on the Dot wakes 140 ms late even on this real-time thread: it is
	// served by the runtime's other threads; a write blocks in the kernel
	// and is woken by the interrupt. Only this deliberate stall sleeps.)
	time.Sleep(2*period + 100*time.Millisecond)
	err = write()
	if err == nil { // the driver kept the ring going without declaring it
		if e := pcmIoctl(pcm.Fd(), 0x4148); e != nil { // SNDRV_PCM_IOCTL_XRUN: declare it
			t.Fatal(e)
		}
		err = write()
	}
	s := status()
	t.Logf("after the stall: write %v, %s", err, s)
	if err == nil {
		t.Fatal("no xrun after the stall")
	}
	if !strings.HasPrefix(s, "XRUN") {
		t.Errorf("state %s, want XRUN", s)
	}
	if err := RecoverPCM(dev); err != nil {
		t.Fatalf("recover: %v", err)
	}
	if s := status(); !strings.HasPrefix(s, "PREPARED") {
		t.Errorf("after prepare: %s, want PREPARED", s)
	}
	// refilled, then five more periods: as the playback loop writes, each
	// behind the last waiting in the kernel for room
	t0 = time.Now()
	for i := 0; i < p.buffer/p.period+5; i++ {
		if err := write(); err != nil {
			t.Fatalf("write %d after the recovery: %v", i, err)
		}
	}
	if s := status(); !strings.HasPrefix(s, "RUNNING") {
		t.Errorf("after the refill: %s, want RUNNING", s)
	}
	hw, _ := os.ReadFile(proc + "hw_params")
	t.Logf("recovered on the open PCM: %s | %s | refill and 5 periods in %v", status(), strings.Join(strings.Fields(string(hw)), " "), time.Since(t0).Round(time.Millisecond))

	// why the recovery looks at the state first: on the running stream the
	// prepare is refused and changes nothing (never RESUME here: see RecoverPCM)
	if err := RecoverPCM(dev); err == nil {
		t.Errorf("prepare on a running stream must be refused")
	}
	if s := status(); !strings.HasPrefix(s, "RUNNING") {
		t.Errorf("after the refused prepare: %s, want RUNNING", s)
	}
	if err := write(); err != nil {
		t.Errorf("write after the refused prepare: %v", err)
	}
}

// The request is struct snd_xferi, one C long a field, and the ioctl numbers
// carry its size: 12 bytes on the Dot (its log: "ioctl read  (12 bytes)
// 0x4151"), 24 on the clock.
func TestXferiNumbers(t *testing.T) {
	ptr := int(unsafe.Sizeof(uintptr(0)))
	if size := int(unsafe.Sizeof(xferi{})); size != 3*ptr {
		t.Fatalf("struct snd_xferi is %d bytes, want three longs (%d)", size, 3*ptr)
	}
	for _, c := range []struct {
		req   uintptr
		nr    uintptr
		dir   uintptr
		onArm uintptr
	}{
		{iocWriteI, 0x50, 1, 0x400c4150},
		{iocReadI, 0x51, 2, 0x800c4151},
	} {
		if c.req>>30 != c.dir || c.req&0xff != c.nr || c.req>>8&0xff != 'A' || int(c.req>>16&0x3fff) != 3*ptr {
			t.Errorf("%#x: dir %d nr %#x type %c size %d", c.req, c.req>>30, c.req&0xff, c.req>>8&0xff, c.req>>16&0x3fff)
		}
		if ptr == 4 && c.req != c.onArm {
			t.Errorf("32-bit: %#x, want %#x (the number the Dot's log shows)", c.req, c.onArm)
		}
	}
}

// What the kernel moves is frames * frameBytes: more than buf holds never
// reaches the ioctl, and a file that is not a PCM answers the ioctl with an
// error, not a crash.
func TestXferFits(t *testing.T) {
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	buf := make([]byte, 100)
	for _, c := range []struct {
		f                  *os.File
		frames, frameBytes int
	}{{w, 51, 2}, {w, 1, 101}, {r, 0, 2}, {w, 1, 0}} {
		err := xfer(c.f, iocWriteI, buf, c.frames, c.frameBytes)
		if err == nil || !strings.Contains(err.Error(), "into a buffer of 100 bytes") {
			t.Errorf("%d frames of %d bytes: %v, want the buffer refused", c.frames, c.frameBytes, err)
		}
	}
	if err := ReadFrames(nil, buf, 1, 2); !errors.Is(err, errNotOpen) {
		t.Errorf("no file: %v, want %v", err, errNotOpen)
	}
	if err := WriteFrames(w, buf[:8], 2, 4); !errors.Is(err, unix.ENOTTY) || !strings.Contains(err.Error(), "PCM write: ") {
		t.Errorf("a pipe: %v, want PCM write: inappropriate ioctl for device", err)
	}
	if err := ReadFrames(r, buf[:8], 2, 4); !errors.Is(err, unix.ENOTTY) || !strings.Contains(err.Error(), "PCM read: ") {
		t.Errorf("a pipe: %v, want PCM read: inappropriate ioctl for device", err)
	}
}

// SNDRV_PCM_IOCTL_DELAY's request number carries the size of a C long,
// which the kernel dispatches on: a 32-bit process asks another one than
// a 64-bit build, and gets back that many bytes. pcmDelay asks with the
// size of what it reads the answer into, which must be the target's.
func TestDelayRequest(t *testing.T) {
	if got := iocDelay(4); got != 0x80044121 {
		t.Errorf("a 4-byte long: %#x, want 0x80044121", got)
	}
	if got := iocDelay(8); got != 0x80084121 {
		t.Errorf("an 8-byte long: %#x, want 0x80084121", got)
	}
	long := uintptr(8)
	switch runtime.GOARCH {
	case "arm", "386", "mips", "mipsle":
		long = 4
	}
	if got := iocDelay(unsafe.Sizeof(int(0))); got != iocDelay(long) {
		t.Errorf("%s: the request pcmDelay sends is for a %d-byte long, want %d", runtime.GOARCH, unsafe.Sizeof(int(0)), long)
	}

	if _, err := pcmDelay(nil); !errors.Is(err, errNotOpen) {
		t.Errorf("no file: %v, want %v", err, errNotOpen)
	}
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	defer w.Close()
	if _, err := pcmDelay(r); !errors.Is(err, unix.ENOTTY) || !strings.Contains(err.Error(), "PCM delay: ") {
		t.Errorf("a pipe: %v, want PCM delay: inappropriate ioctl for device", err)
	}
}

// inCall is set for the duration of xferBlockingRead: the test's collection
// runs then.
var inCall atomic.Bool

// xferBlockingRead stands in for the transfer: the kernel blocks in the call
// and, like snd_pcm_xferi_frames_ioctl, writes to p when it is done (the byte
// read).
//
//go:noinline
func xferBlockingRead(fd, p uintptr) error {
	inCall.Store(true)
	_, _, e := syscall.Syscall(syscall.SYS_READ, fd, p, 1)
	inCall.Store(false)
	if e != 0 {
		return e
	}
	return nil
}

// the library's shape: the address in a local, the pointer dead.
//
//go:noinline
func xferByUintptr(fd uintptr, x *xferi) error {
	u := uintptr(unsafe.Pointer(x))
	return xferBlockingRead(fd, u)
}

// pcm.go's shape: referenced until the call returns.
//
//go:noinline
func xferKept(fd uintptr, x *xferi) error {
	defer runtime.KeepAlive(x)
	return xferBlockingRead(fd, uintptr(unsafe.Pointer(x)))
}

// xferTracked is a request whose collection signals on freed.
//
//go:noinline
func xferTracked(freed chan<- struct{}) *xferi {
	x := &xferi{}
	runtime.SetFinalizer(x, func(*xferi) { freed <- struct{}{} })
	return x
}

// Why ReadFrames and WriteFrames exist rather than yobert/alsa's Device.Read
// and Device.Write. Both hand the kernel a request (struct snd_xferi) and sleep
// in the ioctl for a period; the kernel writes the result into the request
// when it is done (snd_pcm_xferi_frames_ioctl). The library's ioctl() keeps no
// pointer to the request by then, only its address as a uintptr in a local, so
// a collection during the sleep frees it and the kernel's write lands in
// whatever was allocated there since. Here the same two shapes on a blocking
// read of a pipe, with a collection forced during the call: the object whose
// address travels as a plain uintptr is collected, the one kept alive until
// the call returns is not.
func TestXferRequestLiveness(t *testing.T) {
	for _, c := range []struct {
		name      string
		call      func(fd uintptr, x *xferi) error
		collected bool
	}{{"the library's shape", xferByUintptr, true}, {"pcm.go's shape", xferKept, false}} {
		r, w, err := os.Pipe()
		if err != nil {
			t.Fatal(err)
		}
		freed := make(chan struct{}, 1)
		gcDone := make(chan struct{})
		go func() {
			for !inCall.Load() {
				runtime.Gosched()
			}
			runtime.GC()
			runtime.GC()
			w.Write([]byte{0}) // the transfer is done
			close(gcDone)
		}()
		x := xferTracked(freed) // not referred to again once the call is under way
		err = c.call(r.Fd(), x)
		<-gcDone
		select {
		case <-freed:
			if !c.collected {
				t.Errorf("%s: the request was collected under the call", c.name)
			}
		case <-time.After(2 * time.Second): // the finalizer of a collected request runs at the end of that collection
			if c.collected {
				t.Errorf("%s: the request was not collected under the call (err %v)", c.name, err)
			}
		}
		r.Close()
		w.Close()
	}
}
