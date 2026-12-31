package main

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/localmic"
	"lenovo-satellite/internal/output"
)

func arrayTestSource(t *testing.T) (*micSource, *syncBuf) {
	t.Helper()
	buf := &syncBuf{}
	d := &daemon{log: quietLog(buf), board: board.Biscuit}
	return &micSource{d: d, aecDir: t.TempDir()}, buf
}

// Without apmd the Dot's array runs as before it: no helper, +12 dB and up
// to +12 dB of our automatic gain; logged once.
func TestArraySourceWithoutAPMD(t *testing.T) {
	ms, buf := arrayTestSource(t)
	for range 2 {
		l := &localmic.Mic{}
		ms.arrayHelper(l)
		if l.Helper != "" || l.Always || l.Args != nil || l.HelperGainDB != 0 || l.PostGainDB != 12 || l.AGCMaxDB != 12 {
			t.Fatalf("without apmd: %+v", l)
		}
	}
	if n := strings.Count(buf.String(), "without noise suppression"); n != 1 {
		t.Fatalf("logged %d times, want once:\n%s", n, buf.String())
	}
}

// With apmd in the aec directory: apmd on every block, no echo canceller
// (the null is it), +12 dB into it, its AGC2 instead of our gain.
func TestArraySourceAPMDArgs(t *testing.T) {
	ms, buf := arrayTestSource(t)
	p := filepath.Join(ms.aecDir, "apmd")
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	l := &localmic.Mic{}
	ms.arrayHelper(l)
	if l.Helper != p || !l.Always || !slices.Equal(l.Args, []string{"--no-aec"}) || l.HelperGainDB != 12 ||
		l.PostGainDB != 0 || l.AGCMaxDB != 0 || l.Model != "" || l.ErrLog == nil {
		t.Fatalf("with apmd: %+v", l)
	}
	if strings.Contains(buf.String(), "without noise suppression") {
		t.Fatalf("logged a fallback with apmd there:\n%s", buf.String())
	}
}

// apmd failing (a helper error) switches the array to the plain chain for
// good, once; a capture error does not.
func TestArraySourceAPMDFails(t *testing.T) {
	ms, buf := arrayTestSource(t)
	if err := os.WriteFile(filepath.Join(ms.aecDir, "apmd"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	if ms.apmdFailedNow(errors.New("capture: EIO")) || ms.apmdFailed {
		t.Fatal("a capture error turned apmd off")
	}
	// the real thing: the script never greets
	l := &localmic.Mic{}
	ms.arrayHelper(l)
	err := l.Replay(t.Context(), make([]int16, 320), make([]int16, 320), make([]int16, 320), func(_, _, _ []int16) {})
	if !ms.apmdFailedNow(err) {
		t.Fatalf("apmd that does not start: %v not taken as its failure", err)
	}
	if ms.apmdFailedNow(err) {
		t.Fatal("the second failure counted again")
	}
	l = &localmic.Mic{}
	ms.arrayHelper(l)
	if l.Helper != "" || l.PostGainDB != 12 || l.AGCMaxDB != 12 {
		t.Fatalf("after apmd failed: %+v", l)
	}
	if n := strings.Count(buf.String(), "without noise suppression"); n != 1 {
		t.Fatalf("logged %d times, want once:\n%s", n, buf.String())
	}
}

// runLocal's Mic by board: on the Echo Dot 3 it is the TDM capture (TDM set,
// Array not) with no null whatever the setting says; on the Dot 2 the array
// with the null always on; the clock's webrtc is as before (apmd, +40 dB, no
// array). Every Mic is built with the same hooks (the Dot 3's Run never
// hooks the speaker mix: localmic's test), and both Dots take the same
// helper.
func TestLocalMicPerBoard(t *testing.T) {
	for _, b := range donutBoards {
		t.Run(b.why, func(t *testing.T) {
			d := statusDaemon(t, b.kind)
			var buf syncBuf
			d.out = output.New(quietLog(&buf))
			ms := &micSource{d: d, aecDir: t.TempDir()}
			src := "array"
			if b.kind == board.Luna {
				src = "webrtc"
			}
			l := ms.localMic(src)
			if l.Level == nil || l.SetReference == nil || l.Log == nil {
				t.Errorf("the hooks every source has: %+v", l)
			}
			switch b.kind {
			case board.Donut:
				if !l.TDM || l.Array || l.NullOn != nil || l.NullWanted() {
					t.Errorf("the Dot 3's Mic: TDM %v Array %v null set %v", l.TDM, l.Array, l.NullOn != nil)
				}
			case board.Biscuit:
				if !l.Array || l.TDM || l.NullOn == nil || !l.NullWanted() {
					t.Errorf("the Dot 2's Mic: TDM %v Array %v null set %v", l.TDM, l.Array, l.NullOn != nil)
				}
			default:
				if l.Array || l.TDM || l.NullOn == nil || !l.Always || l.PreGainDB != 40 ||
					l.Helper != filepath.Join(ms.aecDir, "apmd") {
					t.Errorf("the clock's webrtc source: %+v", l)
				}
				return
			}
			// the Dots without apmd: the plain array, as before apmd came
			if l.Helper != "" || l.PostGainDB != 12 || l.AGCMaxDB != 12 {
				t.Errorf("without apmd: %+v", l)
			}
			// with apmd: the Dot 2's helper on both (no echo canceller)
			if err := os.WriteFile(filepath.Join(ms.aecDir, "apmd"), []byte("#!/bin/sh\n"), 0o755); err != nil {
				t.Fatal(err)
			}
			l = ms.localMic(src)
			if l.Helper == "" || !l.Always || !slices.Equal(l.Args, arrayAPMArgs) || l.HelperGainDB != arrayAPMGainDB || l.ErrLog == nil {
				t.Errorf("with apmd: %+v", l)
			}
			if (l.TDM != (b.kind == board.Donut)) || (l.Array != (b.kind == board.Biscuit)) {
				t.Errorf("the source changed with apmd: TDM %v Array %v", l.TDM, l.Array)
			}
			if b.kind == board.Donut && l.NullWanted() {
				t.Error("the Dot 3's null is on with apmd")
			}
		})
	}
}

// ---- the Smart Clock with Alexa: its PDM pair through the clock's chain ----

// irisTestSource is the Smart Clock with Alexa's micSource, with the vendor
// service's calls failing the test (noVendor).
func irisTestSource(t *testing.T) (*micSource, *syncBuf) {
	t.Helper()
	noVendor(t)
	buf := &syncBuf{}
	d := statusDaemon(t, board.Iris)
	d.log = quietLog(buf)
	return &micSource{d: d, aecDir: t.TempDir()}, buf
}

// The Smart Clock with Alexa's chain without apmd: the clock's webrtc set-up
// (the raw PDM pair at +40 dB) on its own device (hw:0,1, a helper
// optional), and with no helper the plain capture as the Dot's array runs
// without apmd: +12 dB and up to +12 dB more of our automatic gain. Said
// once, with what is lost; the Essential's webrtc source is as before.
func TestPDMSourceWithoutAPMD(t *testing.T) {
	ms, buf := irisTestSource(t)
	for range 2 {
		l := ms.localMic("webrtc")
		if l.Device != 1 || !l.HelperOptional || l.Array || l.TDM {
			t.Errorf("the pair: device %d helper optional %v array %v tdm %v", l.Device, l.HelperOptional, l.Array, l.TDM)
		}
		if l.Helper != "" || l.Always || l.Args != nil || l.HelperGainDB != 0 || l.PreGainDB != 40 || l.PostGainDB != 12 || l.AGCMaxDB != 12 {
			t.Errorf("without apmd: helper %q always %v args %v helper gain %v pre %v post %v agc %v",
				l.Helper, l.Always, l.Args, l.HelperGainDB, l.PreGainDB, l.PostGainDB, l.AGCMaxDB)
		}
		if l.NullOn == nil || l.SetReference == nil || l.Level == nil || l.NullPath != filepath.Join(ms.aecDir, "null.bin") {
			t.Error("the hooks every source has are not the clock's")
		}
	}
	if n := strings.Count(buf.String(), "without apmd"); n != 1 || !strings.Contains(buf.String(), "no echo canceller") {
		t.Fatalf("logged %d times, want once and saying what is lost:\n%s", n, buf.String())
	}
	// the Essential's webrtc source, with the same directory: apmd's path,
	// the clock's device, no plain fallback
	ms.d.board = board.Luna
	l := ms.localMic("webrtc")
	if l.Device != 0 || l.HelperOptional || l.LoudCutDB != 0 || l.Helper != filepath.Join(ms.aecDir, "apmd") || !l.Always || l.PreGainDB != 40 || l.PostGainDB != 0 {
		t.Errorf("the clock's webrtc source: device %d optional %v helper %q always %v pre %v post %v",
			l.Device, l.HelperOptional, l.Helper, l.Always, l.PreGainDB, l.PostGainDB)
	}
}

// With apmd in the aec directory the Smart Clock with Alexa runs the
// Essential's webrtc source (apmd on every block with its echo canceller,
// +40 dB into it, no gain of ours but the cut while the speaker is loud), on
// its own pair. apmd that
// does not start switches the pair to the plain capture for good, once, and
// the apmd.args hook applies as on the clock.
func TestPDMSourceAPMD(t *testing.T) {
	ms, buf := irisTestSource(t)
	p := filepath.Join(ms.aecDir, "apmd")
	if err := os.WriteFile(p, []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil { // never greets: fails when run
		t.Fatal(err)
	}
	l := ms.localMic("webrtc")
	if l.Helper != p || !l.Always || l.Args != nil || l.HelperGainDB != 0 || l.PostGainDB != 0 || l.AGCMaxDB != 0 ||
		l.Model != "" || l.ErrLog == nil || l.Device != 1 || !l.HelperOptional || l.PreGainDB != 40 || l.LoudCutDB != 12 {
		t.Fatalf("with apmd: %+v", l)
	}
	if strings.Contains(buf.String(), "without apmd") {
		t.Fatalf("a fallback logged with apmd there:\n%s", buf.String())
	}
	// the developer's hook: extra options from apmd.args, as on the clock
	if err := os.WriteFile(filepath.Join(ms.aecDir, "apmd.args"), []byte("--no-aec\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if l = ms.localMic("webrtc"); !slices.Equal(l.Args, []string{"--no-aec"}) {
		t.Errorf("apmd.args: %v", l.Args)
	}
	// apmd failing: the plain capture from the next round on; the failure
	// is said once (apmdFailedNow), so the fallback is not said again
	err := l.Replay(t.Context(), make([]int16, 320), make([]int16, 320), make([]int16, 320), func(_, _, _ []int16) {})
	if !localmic.IsHelperError(err) || !ms.apmdFailedNow(err) {
		t.Fatalf("apmd that does not start: %v not taken as its failure", err)
	}
	l = ms.localMic("webrtc")
	if l.Helper != "" || l.Always || l.Args != nil || l.PostGainDB != 12 || l.AGCMaxDB != 12 || l.Device != 1 {
		t.Errorf("after apmd failed: helper %q always %v args %v post %v agc %v device %d", l.Helper, l.Always, l.Args, l.PostGainDB, l.AGCMaxDB, l.Device)
	}
	if n := strings.Count(buf.String(), "apmd failed"); n != 1 || !strings.Contains(buf.String(), "without their echo canceller") {
		t.Errorf("apmd's failure logged %d times, want once and saying what is lost:\n%s", n, buf.String())
	}
	if strings.Count(buf.String(), "without apmd") != 0 {
		t.Errorf("the fallback said again after the failure:\n%s", buf.String())
	}
	// the board has no vendor service to stop, whatever the source
	for _, b := range []struct {
		k board.Kind
		y bool
	}{{board.Luna, true}, {board.Biscuit, false}, {board.Donut, false}, {board.Iris, false}} {
		ms.d.board = b.k
		if got := ms.vendorService(); got != b.y {
			t.Errorf("%v: vendor service %v, want %v", b.k, got, b.y)
		}
	}
	// the LocalVQE flag file does not apply on the Smart Clock with Alexa,
	// with both of its files there
	ms.d.board = board.Iris
	for _, f := range []string{"vqed", "model.gguf"} {
		if err := os.WriteFile(filepath.Join(ms.aecDir, f), []byte("x"), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(ms.aecDir, "..", "use-localvqe"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if ms.useLocalVQE() {
		t.Error("the LocalVQE flag file applies on the Smart Clock with Alexa")
	}
	ms.d.board = board.Luna
	if !ms.useLocalVQE() {
		t.Error("the LocalVQE flag file no longer applies on the clock")
	}
}

// The loop on the Smart Clock with Alexa (runPDM): the source shows as
// "webrtc" whatever voice.mic_source says; mute ends a running capture
// within a second and none starts while it lasts; a failure is retried
// after micRetry with its error in the status meanwhile; apmd's failure is
// not retried with apmd but with the plain capture at once. No vendor call
// on any of it (the stubs fail the test).
func TestPDMSourceLoop(t *testing.T) {
	ms, buf := irisTestSource(t)
	ms.d.cfg.Update(func(c *config.Config) { c.Voice.MicSource = "vendor" })
	oldRetry, oldRun := micRetry, localRun
	micRetry = 400 * time.Millisecond
	t.Cleanup(func() { micRetry, localRun = oldRetry, oldRun })

	// the capture: as runLocal shows it (the source running), until ctx
	// ends, or ends at once with what is scripted
	runs := make(chan string, 16)
	scripted := make(chan error, 4)
	localRun = func(ms *micSource, ctx context.Context, src string) error {
		ms.set(src, "", &localmic.Mic{})
		runs <- src
		select {
		case err := <-scripted:
			return err
		case <-ctx.Done():
			return nil
		}
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() { ms.runPDM(ctx); close(done) }()
	defer func() { cancel(); <-done }()

	next := func(within time.Duration) string {
		t.Helper()
		select {
		case s := <-runs:
			return s
		case <-time.After(within):
			t.Fatalf("no capture started within %v:\n%s", within, buf.String())
			return ""
		}
	}
	// off is what the status shows: the source, its error, and whether a Mic runs
	off := func() (act, err string, running bool) {
		ms.mu.Lock()
		defer ms.mu.Unlock()
		return ms.active, ms.err, ms.local != nil
	}
	waitOff := func(yes func(act, err string, running bool) bool) {
		t.Helper()
		for deadline := time.Now().Add(2 * time.Second); ; time.Sleep(5 * time.Millisecond) {
			act, err, running := off()
			if yes(act, err, running) || time.Now().After(deadline) {
				if !yes(act, err, running) {
					t.Errorf("status %q %q running %v:\n%s", act, err, running, buf.String())
				}
				return
			}
		}
	}
	setMuted := func(m bool) {
		ms.d.mu.Lock()
		ms.d.muted = m
		ms.d.mu.Unlock()
	}

	if s := next(2 * time.Second); s != "webrtc" {
		t.Fatalf("source %q, want webrtc whatever the setting says", s)
	}
	waitOff(func(act, err string, running bool) bool { return act == "webrtc" && err == "" && running })

	// mute: the capture ends, none starts, the status says webrtc without an error
	setMuted(true)
	select {
	case s := <-runs:
		t.Fatalf("a capture %q started while muted", s)
	case <-time.After(700 * time.Millisecond):
	}
	waitOff(func(act, err string, running bool) bool { return act == "webrtc" && err == "" && !running })
	setMuted(false)
	if s := next(2 * time.Second); s != "webrtc" {
		t.Fatalf("after the mute: source %q", s)
	}

	// a failure: the error in the status, the retry after the pause
	scripted <- errors.New("hw:0,1 capture not found")
	waitOff(func(_, err string, _ bool) bool { return err == "hw:0,1 capture not found" })
	select {
	case <-runs:
		t.Fatal("retried before the pause")
	case <-time.After(micRetry / 4):
	}
	// during the pause apmd's failure is scripted for the next capture: it
	// is not retried with apmd but with the plain capture, at once
	scripted <- apmdFailure(t, ms)
	if s := next(micRetry + time.Second); s != "webrtc" {
		t.Fatalf("the retry: source %q", s)
	}
	if s := next(micRetry / 2); s != "webrtc" {
		t.Fatalf("after apmd's failure: no plain capture at once (%q)", s)
	}
	if n := strings.Count(buf.String(), "microphones failed; retrying"); n != 1 {
		t.Errorf("%d retries logged, want one:\n%s", n, buf.String())
	}
	if n := strings.Count(buf.String(), "apmd failed"); n != 1 || !ms.apmdFailed {
		t.Errorf("apmd's failure logged %d times, kept %v:\n%s", n, ms.apmdFailed, buf.String())
	}
	waitOff(func(act, err string, running bool) bool { return act == "webrtc" && err == "" && running })
}

// The real runLocal on the Smart Clock with Alexa, without apmd, on a
// machine without a sound card: the capture is asked for (and fails here
// for want of a card, which is the cards' own error), the Mic is set as the
// running source with its error to follow, and the vendor service is never
// asked about or stopped (the stubs fail the test).
func TestPDMRunLocalAsksNoVendor(t *testing.T) {
	if _, err := os.Stat("/dev/snd"); err == nil {
		t.Skip("a sound card exists here: the capture might open it")
	}
	ms, buf := irisTestSource(t)
	ms.d.out = output.New(quietLog(&syncBuf{}))
	err := ms.runLocal(t.Context(), "webrtc")
	if err == nil || !strings.Contains(err.Error(), "/dev/snd") {
		t.Fatalf("runLocal: %v, want the cards' error", err)
	}
	if act, _, _, _, _ := ms.status(); act != "webrtc" {
		t.Errorf("source %q, want webrtc", act)
	}
	if strings.Contains(buf.String(), "iot_audio_capture") || ms.vendorOn {
		t.Errorf("the vendor service was touched:\n%s", buf.String())
	}
}

// apmdFailure is apmd's own failure as the capture would hand it to the
// loop (it would not start), from the real helper path with a script that
// never greets.
func apmdFailure(t *testing.T, ms *micSource) error {
	t.Helper()
	if err := os.WriteFile(filepath.Join(ms.aecDir, "apmd"), []byte("#!/bin/sh\nexit 1\n"), 0o755); err != nil {
		t.Fatal(err)
	}
	l := ms.localMic("webrtc")
	err := l.Replay(t.Context(), make([]int16, 320), make([]int16, 320), make([]int16, 320), func(_, _, _ []int16) {})
	if !localmic.IsHelperError(err) {
		t.Fatalf("apmd that does not start: %v, want a helper error", err)
	}
	return err
}
