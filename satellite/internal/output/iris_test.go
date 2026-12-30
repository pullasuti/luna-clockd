package output

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/yobert/alsa"
	"golang.org/x/sys/unix"

	"lenovo-satellite/internal/board"
)

// The Smart Clock with Alexa's speaker is the Essential's stream on another
// device: hw:0,0 as the stock player opens it (S32_LE, 48 kHz), asked for
// exactly what the Essential asks its hw:0,2 (period, ring), with the same
// volume curve and the same encode, the Essential's functions and not copies
// of them. Nothing else of the Essential's is on this card: no amp gate
// (there is no Dummy Power control), no route, no jack; an underrun ends the
// session and the device is opened again, as there. The Essential's and the
// Dots' profiles are as before.
func TestIrisProfile(t *testing.T) {
	p := profileFor(board.Iris)
	if p.none() || p.name != "hw:0,0" || p.device != 0 || p.format != alsa.S32_LE || p.sample != 4 || p.period != period || p.buffer != bufferFrames {
		t.Fatalf("the Smart Clock with Alexa's profile: %+v", p)
	}
	if p.rate != 0 || p.ring != 0 || p.mix != 0 || p.mono || p.gate || p.routeFirst != nil || p.setup != nil || p.upsample || p.keepOpen || p.jack != nil {
		t.Errorf("a field for a gate, a route, a jack or a Dot's: rate %d ring %d mix %d mono %v gate %v routeFirst %v setup %v upsample %v keepOpen %v jack %v",
			p.rate, p.ring, p.mix, p.mono, p.gate, p.routeFirst != nil, p.setup != nil, p.upsample, p.keepOpen, p.jack != nil)
	}
	// shared, not copied: the same functions
	if reflect.ValueOf(p.curve).Pointer() != reflect.ValueOf(luna.curve).Pointer() || reflect.ValueOf(p.encode).Pointer() != reflect.ValueOf(luna.encode).Pointer() {
		t.Error("the curve or the encode is a copy, not the Essential's function")
	}
	// what the open asks the device is the Essential's, to the byte
	if p.devFormat() != luna.devFormat() {
		t.Errorf("the open asks for %s, the Essential for %s", p.devFormat(), luna.devFormat())
	}
	if p.latency() != 80*time.Millisecond || p.mixPeriod() != period {
		t.Errorf("latency %v (want 80 ms), a mix step %d frames (want %d)", p.latency(), p.mixPeriod(), period)
	}
	d := &fakeDev{lo: p.buffer, hi: p.buffer, frame: 8}
	if err := commit(d, p.devFormat()); err != nil || !same(d.calls, []string{"channels [2]", "rate [48000]", "format [S32_LE]", "period [480]", "buffer [3840]", "prepare"}) {
		t.Errorf("the open's calls: %v (%v)", d.calls, err)
	}

	// the other boards keep their profiles
	if profileFor(board.Luna).name != "hw:0,2" || profileFor(board.Biscuit).name != "hw:0,23" || profileFor(board.Donut).name != "hw:0,6" || profileFor(board.Kind(9)).name != "hw:0,2" {
		t.Error("the Essential's, a Dot's or an unknown board's profile changed")
	}
	for k, want := range map[board.Kind]profile{board.Luna: luna, board.Biscuit: biscuit, board.Donut: donut} {
		if got := profileFor(k); got.name != want.name || got.device != want.device || got.period != want.period || got.buffer != want.buffer || got.gate != want.gate || got.keepOpen != want.keepOpen {
			t.Errorf("%v: profile changed", k)
		}
	}
}

// irisStream is a session's PCM for the tests: writes counted, no queue.
type irisStream struct{ writes atomic.Int32 }

func (s *irisStream) write([]byte, int) error {
	s.writes.Add(1)
	time.Sleep(200 * time.Microsecond)
	return nil
}
func (s *irisStream) delay() (int, error)  { return 0, nil }
func (s *irisStream) xrun(err error) error { return err }
func (s *irisStream) close()               {}

// amixer never runs on the Smart Clock with Alexa: its card has no Dummy
// Power control, so the gate that switches the Essential's amplifier is not
// there. A Run on the profile, through failed opens and a playing session,
// runs no program called amixer (one that would record itself is the only
// one in the PATH), where the Essential's gate would run it at the start and
// at every switch.
func TestIrisNoAmixer(t *testing.T) {
	dir := t.TempDir()
	mark := filepath.Join(dir, "ran")
	if err := os.WriteFile(filepath.Join(dir, "amixer"), []byte("#!/bin/sh\ntouch "+mark+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", dir)
	ran := func() bool { _, err := os.Stat(mark); return err == nil }

	oldCards, oldStream := openCards, openStream
	t.Cleanup(func() { openCards, openStream = oldCards, oldStream })
	openCards = func() ([]*alsa.Card, error) { return nil, errors.New("no cards on this machine") }
	o := New(slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil)))
	o.prof = profileFor(board.Iris)
	ctx, cancel := context.WithTimeout(context.Background(), 5*reopenWait)
	if err := o.Run(ctx); !errors.Is(err, context.DeadlineExceeded) || ran() {
		t.Fatalf("failed opens: %v, amixer ran %v", err, ran())
	}
	cancel()

	// a playing session: the gate would be asked with every period's silence
	s := &irisStream{}
	openStream = func(*Output, profile, devFormat) (playback, error) { return s, nil }
	ctx, cancel = context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = o.Run(ctx) }()
	deadline := time.Now().Add(5 * time.Second)
	for s.writes.Load() < 10 && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if s.writes.Load() < 10 || ran() {
		t.Errorf("%d writes, amixer ran %v", s.writes.Load(), ran())
	}
}

// A device another program holds (the stock player, until it is stopped):
// the open fails with EBUSY, Run says so once and waits for the device
// quietly, one try every busyWait and nothing in the log between; once the
// device is clockd's the "playback open" line follows. Any other failure is
// logged per attempt, as on every board, and ends the quiet wait.
func TestIrisBusyDevice(t *testing.T) {
	// the seams are set once, before Run: what they answer changes with
	// two flags (the race detector reads a seam swap as a race on Run)
	oldCards, oldStream, oldWait := openCards, openStream, busyWait
	busyWait = 60 * time.Millisecond
	t.Cleanup(func() { openCards, openStream, busyWait = oldCards, oldStream, oldWait })

	var opens atomic.Int32
	var held, there atomic.Bool // the device held by another program; the card present
	held.Store(true)
	openCards = func() ([]*alsa.Card, error) {
		opens.Add(1)
		if held.Load() {
			return nil, fmt.Errorf("open /dev/snd/pcmC0D0p: %w", unix.EBUSY)
		}
		return nil, errors.New("no cards on this machine")
	}
	openStream = func(o *Output, p profile, f devFormat) (playback, error) {
		if !there.Load() {
			return o.openPlayback(p, f) // the real open, with the cards as scripted
		}
		return &irisStream{}, nil
	}
	var buf logBuf
	o := New(slog.New(slog.NewTextHandler(&buf, nil)))
	o.prof = profileFor(board.Iris)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { defer close(done); _ = o.Run(ctx) }()
	time.Sleep(5*busyWait + 20*time.Millisecond)
	if n := opens.Load(); n < 3 || n > 7 {
		t.Errorf("%d tries in %v, want one every %v", n, 5*busyWait+20*time.Millisecond, busyWait)
	}
	if n := strings.Count(buf.String(), "another program holds the device"); n != 1 || !strings.Contains(buf.String(), "device=hw:0,0") {
		t.Errorf("the busy device is said %d times, want once and with its name:\n%s", n, buf.String())
	}
	if strings.Contains(buf.String(), "playback session ended") || strings.Count(buf.String(), "level=DEBUG") > 0 {
		t.Errorf("a busy device logged per try:\n%s", buf.String())
	}

	// free, but no card here: the ordinary failure, logged per attempt
	held.Store(false)
	deadline := time.Now().Add(3 * reopenWait)
	for time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if n := strings.Count(buf.String(), "playback session ended, reopening"); n < 2 {
		t.Errorf("after the busy: %d attempts logged, want one per attempt:\n%s", n, buf.String())
	}

	// free, with the device: the session opens and plays, said once
	buf.Reset()
	there.Store(true)
	deadline = time.Now().Add(5 * time.Second)
	for !strings.Contains(buf.String(), "playback open") && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	cancel()
	<-done
	if !strings.Contains(buf.String(), `msg="playback open" device=hw:0,0 format=S32_LE rate=48000`) || strings.Contains(buf.String(), "another program holds") {
		t.Errorf("the free device:\n%s", buf.String())
	}
}

// logBuf is a log buffer a test may read while Run writes to it.
type logBuf struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *logBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *logBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

func (l *logBuf) Reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.b.Reset()
}

// What a device offers is read out of the library's hw params: the ranges
// and the formats as the first refine left them, each a range or its one
// value, with the kernel's names for the packed formats the library cannot
// ask for; a device without them, or whose library moved them, offers "".
func TestHWOffer(t *testing.T) {
	if s := HWOffer(nil); s != "" {
		t.Errorf("no device offers %q", s)
	}
	d := &alsa.Device{}
	if s := HWOffer(d); s != "channels 0 rate 0 formats none period 0 buffer 0" {
		t.Errorf("a device before Open offers %q, want its empty ranges", s)
	}
	poke(d, hwParamChannels, 2, 2)
	poke(d, hwParamRate, 8000, 48000)
	poke(d, hwParamPeriodSize, 16, 4096)
	poke(d, hwParamBufferSize, 32, 65536)
	pokeBits(d, hwMaskFormat, 1<<alsa.S16_LE|1<<alsa.S32_LE, 1) // S16_LE, S32_LE and S24_3LE (32)
	want := "channels 2 rate 8000-48000 formats S16_LE S32_LE S24_3LE period 16-4096 buffer 32-65536"
	if s := HWOffer(d); s != want {
		t.Errorf("offer %q, want %q", s, want)
	}
	poke(d, hwParamRate, 10, 0) // an empty range
	if s := HWOffer(d); !strings.Contains(s, "rate none") {
		t.Errorf("an empty range: %q", s)
	}
	if rng(5, 5) != "5" || rng(1, 9) != "1-9" || rng(9, 1) != "none" {
		t.Error("a range is not shown as the value, the span or none")
	}
	if formatName(int(alsa.S24_LE)) != "S24_LE" || formatName(32) != "S24_3LE" || formatName(44) != "format44" {
		t.Errorf("format names: %q %q %q", formatName(int(alsa.S24_LE)), formatName(32), formatName(44))
	}
	// what the open was asked for, as the refusal says it
	if s := iris.devFormat().String(); s != "S32_LE 48000 Hz, 2 ch, period 480, buffer 3840" {
		t.Errorf("asked %q", s)
	}
}

// pokeBits sets one mask of the device's hw params as the kernel's refine
// would write it back.
func pokeBits(d *alsa.Device, i int, words ...uint32) {
	e := reflect.ValueOf(d).Elem().FieldByName("hwparams").FieldByName("Masks").Index(i).FieldByName("Bits")
	w := reflect.NewAt(e.Type(), unsafe.Pointer(e.UnsafeAddr())).Elem()
	for j, v := range words {
		w.Index(j).SetUint(uint64(v))
	}
}
