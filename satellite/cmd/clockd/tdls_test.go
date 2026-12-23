package main

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"strings"
	"testing"
)

// fakeWL is the chip's TDLS switch behind a stand-in wl tool.
type fakeWL struct {
	on        string // what a read answers
	sets      int
	stuck     bool // a set does not take
	readError bool
}

func (f *fakeWL) run(_ context.Context, args ...string) (string, error) {
	if len(args) == 2 {
		f.sets++
		if !f.stuck {
			f.on = args[1]
		}
		return "", nil
	}
	if f.readError {
		return "", errors.New("wl: not found")
	}
	return f.on, nil
}

func newTestGuard(f *fakeWL) (*tdlsGuard, *bytes.Buffer) {
	var buf bytes.Buffer
	g := newTDLSGuard(slog.New(slog.NewTextHandler(&buf, nil)), func() error { return nil })
	g.wl = f.run
	return g, &buf
}

func TestTDLSGuardSwitchesOff(t *testing.T) {
	f := &fakeWL{on: "1"}
	g, log := newTestGuard(f)
	g.check(context.Background())
	if f.on != "0" || f.sets != 1 {
		t.Fatalf("after the first check: on=%s sets=%d, want 0 and 1", f.on, f.sets)
	}
	if !strings.Contains(log.String(), "level=INFO") || !strings.Contains(log.String(), "switched off") {
		t.Fatalf("first switch-off should log Info: %s", log)
	}
	// off already: a read only, no write
	g.check(context.Background())
	if f.sets != 1 {
		t.Fatalf("a check while off wrote again: sets=%d", f.sets)
	}
	// the driver switched it on again (chip restart): off again, and a warning
	f.on = "1"
	log.Reset()
	g.check(context.Background())
	if f.on != "0" || f.sets != 2 || !strings.Contains(log.String(), "were on again") {
		t.Fatalf("re-enable: on=%s sets=%d log=%s", f.on, f.sets, log)
	}
}

func TestTDLSGuardFailuresLogRarely(t *testing.T) {
	f := &fakeWL{readError: true}
	g, log := newTestGuard(f)
	for i := 0; i < 61; i++ {
		g.check(context.Background())
	}
	if n := strings.Count(log.String(), "could not read"); n != 2 {
		t.Fatalf("61 failed reads logged %d times, want 2 (the first and the 61st)", n)
	}
	// a set that does not take is a failure, not a success
	f2 := &fakeWL{on: "1", stuck: true}
	g2, log2 := newTestGuard(f2)
	g2.check(context.Background())
	if g2.off || !strings.Contains(log2.String(), "could not set") {
		t.Fatalf("stuck set: off=%v log=%s", g2.off, log2)
	}
	// an answer that is neither 0 nor 1 is never written over
	f3 := &fakeWL{on: "wl: Unsupported"}
	g3, _ := newTestGuard(f3)
	g3.check(context.Background())
	if f3.sets != 0 {
		t.Fatalf("an odd answer led to a write")
	}
}

// The chip's switch alone does not hold: wpa_supplicant's answer to a phone's
// question switches it on again (clock #3, 2026-12-23).
func TestTDLSGuardHasWPAIgnoreRequests(t *testing.T) {
	f := &fakeWL{on: "1"}
	g, log := newTestGuard(f)
	var calls []string
	g.wl = func(ctx context.Context, args ...string) (string, error) {
		calls = append(calls, "wl")
		return f.run(ctx, args...)
	}
	g.wpa = func() error { calls = append(calls, "wpa"); return nil }
	g.check(context.Background())
	if len(calls) < 2 || calls[0] != "wpa" || f.on != "0" {
		t.Fatalf("calls %v, chip %s: want wpa_supplicant told first, then the chip switched off", calls, f.on)
	}
	// every time, also when the chip is off: a restarted wpa_supplicant has forgotten it
	calls = nil
	g.check(context.Background())
	if len(calls) != 2 || calls[0] != "wpa" {
		t.Fatalf("the second check: calls %v, want wpa, wl", calls)
	}
	// no wpa_supplicant (the setup hotspot): the chip is still switched off, one line in the log
	g.wpa = func() error { return errors.New("connection refused") }
	log.Reset()
	for range 3 {
		f.on = "1"
		g.check(context.Background())
		if f.on != "0" {
			t.Fatal("the chip was left on when wpa_supplicant could not be reached")
		}
	}
	if n := strings.Count(log.String(), "could not have wpa_supplicant"); n != 1 {
		t.Fatalf("3 failures in a row logged %d times, want once: %s", n, log)
	}
	// back, and gone again: a new line
	g.wpa = func() error { return nil }
	g.check(context.Background())
	g.wpa = func() error { return errors.New("no reply") }
	g.check(context.Background())
	if n := strings.Count(log.String(), "could not have wpa_supplicant"); n != 2 {
		t.Fatalf("a second row of failures: %d lines, want 2", n)
	}
}

func TestTDLSGuardNilHook(t *testing.T) {
	var g *tdlsGuard
	g.associated() // the Dot and use-tdls: no guard, the hook must not panic
	g2, _ := newTestGuard(&fakeWL{on: "0"})
	g2.associated()
	g2.associated() // a full kick channel never blocks
}
