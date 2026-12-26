package main

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"lenovo-satellite/internal/board"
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
