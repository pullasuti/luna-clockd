package main

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/capture"
	"lenovo-satellite/internal/localmic"
)

// Microphone sources (config voice.mic_source):
//   - webrtc: the raw PDM microphones + the open WebRTC audio processing (apmd:
//     the modules iot_audio_capture is built on: AEC3, noise suppression, AGC2)
//     with clockd's own mix as the reference; needs <state>/aec/apmd (the default)
//   - vendor: iot_audio_capture's echo-cancelled stream (as shipped)
//
// The web UI has no choice since v0.84.4: webrtc is the pipeline and vendor the
// automatic fallback. The setting stays in the config and the API for the test
// rig (tools/wwtest compares the two) and as the manual way back.
//
// A third one, LocalVQE (vqed), is disabled since v0.84.3: behind the two-mic
// null it measured no better than WebRTC (docs/notes.md, 2026-11-10), so it
// left the web UI and the package. The code path stays: with the flag file
// <state>/use-localvqe, and <state>/aec/vqed + model.gguf on the clock, the
// "webrtc" setting runs LocalVQE instead. An old "local" setting means webrtc.
//
// The capture is clockd's own; the vendor service is the fallback only: start.sh
// stops it at boot (flag file use-iot_audio keeps it running until clockd takes
// the microphones), and clockd starts it whenever it leaves its own source
// (the "vendor" setting, a failure, clockd exiting), so going back to
// iot_audio_capture is always one setting away.
//
// The Echo Dot 2 has none of this: no vendor service. Its one source is the
// microphone array with the hardware loopback as the echo reference
// (localmic array.go; runArray below): the plain seven-mic average, the
// two-input null as the echo canceller, then apmd for noise suppression and
// gain when the package brought it (<state>/aec/apmd, the armv7 build; see
// arrayHelper), else our gain, and the wake word and Home Assistant after
// that as on the clock. The mic_source setting is not consulted there.
//
// The Echo Dot 3 (board.Donut) runs the same loop (runArray) on its own
// capture: the four TDM microphones averaged, with no echo canceller until
// its playback reference is clockd's (localmic tdm.go), then apmd
// as on the Dot 2.
type micSource struct {
	d        *daemon
	aecDir   string
	mu       sync.Mutex
	active   string // what really runs now
	err      string // why local is not running, if it was asked for
	local    *localmic.Mic
	vendorOn bool // we know iot_audio_capture is running (or we started it)

	// The Echo Dot 2's apmd (runArray's goroutine only): apmdFailed after it
	// failed once (the plain array until clockd restarts), apmdNoted once the
	// fallback is logged.
	apmdFailed, apmdNoted bool
}

// The Echo Dot 2's apmd: noise suppression (very high, as on the clock) and
// AGC2, no echo canceller (the null already cancels the echo, with the
// hardware loopback). arrayAPMGainDB lifts the array's mono into it: speech at
// 1 m peaks around -38 dBFS there, -26 dBFS with it, and the loudest sound
// measured (-30 dBFS) keeps 18 dB of headroom. AGC2 does the rest of the
// gain: on synthetic speech in room noise it kept the speech at our gain's
// level (distant, 1 m and close) where our gain behind the suppressor lost
// 3-7 dB (measured 2026-12-10).
var arrayAPMArgs = []string{"--no-aec"}

const arrayAPMGainDB = 12

func (ms *micSource) status() (active, err string, filtering bool, filtered, passed uint64) {
	ms.mu.Lock()
	active, err, l := ms.active, ms.err, ms.local
	ms.mu.Unlock()
	if l != nil && active != "vendor" {
		filtering, filtered, passed = l.Stats()
	}
	return
}

func (ms *micSource) set(active, err string, l *localmic.Mic) {
	ms.mu.Lock()
	ms.active, ms.err, ms.local = active, err, l
	ms.mu.Unlock()
}

func initService(verb string) error {
	return exec.Command("/system/bin/"+verb, "iot_audio").Run()
}

// vendorRunning: init still has iot_audio_capture up (unknown counts as yes).
func vendorRunning() bool {
	out, err := exec.Command("/system/bin/getprop", "init.svc.iot_audio").Output()
	return err != nil || strings.TrimSpace(string(out)) != "stopped"
}

func (ms *micSource) want() string {
	switch s := ms.d.cfg.Get().Voice.MicSource; s {
	case "local", "webrtc":
		return "webrtc"
	}
	return "vendor"
}

// installed reports whether a source's helper files are present.
func (ms *micSource) installed(src string) bool {
	files := map[string][]string{"local": {"vqed", "model.gguf"}, "webrtc": {"apmd"}}[src]
	for _, f := range files {
		if _, err := os.Stat(filepath.Join(ms.aecDir, f)); err != nil {
			return false
		}
	}
	return len(files) > 0
}

// useLocalVQE: the flag file that brings the disabled LocalVQE source back.
func (ms *micSource) useLocalVQE() bool {
	_, err := os.Stat(filepath.Join(filepath.Dir(ms.aecDir), "use-localvqe"))
	return err == nil && ms.installed("local")
}

// The two sources run() picks between; variables for the tests.
var (
	dotMics   = (*micSource).runArray
	clockMics = (*micSource).runClock
)

// run is the microphone source until ctx ends; the board says which: both
// Echo Dots run theirs (runArray: runLocal's "array" is the Dot 2's array
// or the Dot 3's TDM), the clock its own sources. The Smart Clock with
// Alexa's microphones are card 0's PDM capture (hw:0,2: two mics and the
// speaker signal in one stream; hw:0,1 the raw pair), not the Essential's
// hw:0,3 nor its vendor service, so until localmic opens them nothing runs
// there: one line, then the loop waits like a source that is off.
func (ms *micSource) run(ctx context.Context) {
	switch ms.d.board {
	case board.Donut, board.Biscuit:
		dotMics(ms, ctx) // the Dots' one source (below); no vendor service there
	case board.Iris:
		ms.d.notYet("microphones")
		<-ctx.Done()
	default:
		clockMics(ms, ctx)
	}
}

// runClock is run() on the clock: iot_audio_capture (the vendor service) as
// the source and the fallback, clockd's own capture in front of it.
func (ms *micSource) runClock(ctx context.Context) {
	log := ms.d.log
	ms.vendorOn = false // "start" it once anyway: a hard crash on local may have left it stopped
	defer func() {
		if !ms.vendorOn {
			log.Info("starting iot_audio_capture again (clockd exiting)")
			initService("start")
		}
	}()
	failed := false // the local source failed: stay on vendor until the setting changes
	for ctx.Err() == nil {
		asked := ms.want()
		run := asked
		if run != "vendor" && (failed || !ms.installed(run)) {
			run = "vendor" // not installed on this clock: the original, without an error
		}
		// Muted: our own sources don't run at all (no capture, no apmd/vqed), which
		// saves most of their CPU; they start again on unmute (about a second).
		if run != "vendor" && ms.d.isMuted() {
			ms.set(run, "", nil)
			for ctx.Err() == nil && ms.d.isMuted() && ms.want() == asked {
				time.Sleep(300 * time.Millisecond)
			}
			continue
		}
		sctx, cancel := context.WithCancel(ctx)
		go func() { // end this round when the setting changes
			t := time.NewTicker(time.Second)
			defer t.Stop()
			for {
				select {
				case <-sctx.Done():
					return
				case <-t.C:
					if ms.want() != asked || (run != "vendor" && ms.d.isMuted()) {
						cancel()
						return
					}
				}
			}
		}()
		if run != "vendor" {
			if err := ms.runLocal(sctx, run); err != nil && sctx.Err() == nil && ms.want() == run { // not when we stopped it (setting change, mute)
				log.Error("local audio processing failed; back to iot_audio_capture", "source", run, "err", err)
				ms.set("vendor", err.Error(), nil)
				failed = true
			}
		} else {
			if !ms.vendorOn {
				log.Info("starting iot_audio_capture")
				if err := initService("start"); err != nil {
					log.Error("start iot_audio", "err", err)
				}
				ms.vendorOn = true
			}
			if !failed {
				ms.set("vendor", "", nil)
			}
			mic := &capture.Client{Stream: capture.StreamEchoCancelled, Log: log}
			mic.Run(sctx, ms.d.onMic)
		}
		cancel()
		if ms.want() != asked {
			failed = false
		}
	}
}

// runArray is run() on the Echo Dots: their own microphone capture (the Dot
// 2's array, the Dot 3's TDM: runLocal's "array") for as long as nothing
// mutes it, restarted after a failure (there is nothing to fall back to).
// Muted, the capture does not run at all, as on the clock.
func (ms *micSource) runArray(ctx context.Context) {
	log := ms.d.log
	if err := os.MkdirAll(ms.aecDir, 0o755); err != nil { // the echo canceller keeps what it learned there
		log.Warn("aec directory", "err", err)
	}
	for ctx.Err() == nil {
		if ms.d.isMuted() {
			ms.set("array", "", nil)
			for ctx.Err() == nil && ms.d.isMuted() {
				time.Sleep(300 * time.Millisecond)
			}
			continue
		}
		sctx, cancel := context.WithCancel(ctx)
		go func() { // end this round on mute
			t := time.NewTicker(300 * time.Millisecond)
			defer t.Stop()
			for {
				select {
				case <-sctx.Done():
					return
				case <-t.C:
					if ms.d.isMuted() {
						cancel()
						return
					}
				}
			}
		}()
		if err := ms.runLocal(sctx, "array"); err != nil && sctx.Err() == nil && !ms.d.isMuted() {
			if ms.apmdFailedNow(err) { // the array as before apmd, at once
				cancel()
				continue
			}
			log.Error("microphone array failed; retrying", "err", err)
			ms.set("array", err.Error(), nil)
			time.Sleep(3 * time.Second)
		}
		cancel()
	}
}

// feedRaw is localmic.Mic.Level for the local sources: it feeds the wake
// vote's level meter with the block as it was before the helper (apmd's
// noise suppression and AGC) and before the automatic gain, the only level
// devices compare the same way (wakevote.go). It runs on the mic goroutine
// just before onMic and takes micMu like it: wakeLvl has no lock of its
// own, and a source switch can briefly overlap two mic goroutines. Not
// stopped on mute: the local sources stop within a second of one
// (micSource.run), and until then this is simply the room.
func (d *daemon) feedRaw(raw []int16) {
	d.micMu.Lock()
	defer d.micMu.Unlock()
	d.wakeLvl.feed(raw)
	d.roomLvl.feed(raw) // the room sound level (off: an atomic load, nothing else)
	d.sound.feed(raw)   // the sound events (the same)
}

// arrayHelper sets up the Echo Dot 2's chain after the null: apmd when it is
// installed and has not failed, else the plain array as before apmd came (no
// helper, +12 dB and up to +12 dB more from our automatic gain). The helper
// runs on every block (its noise suppression is wanted in a quiet room too).
func (ms *micSource) arrayHelper(l *localmic.Mic) {
	p := filepath.Join(ms.aecDir, "apmd")
	_, err := os.Stat(p)
	if err != nil || ms.apmdFailed {
		if !ms.apmdNoted {
			ms.d.log.Info("microphone array without noise suppression: no apmd", "path", p)
			ms.apmdNoted = true
		}
		l.PostGainDB, l.AGCMaxDB = 12, 12
		return
	}
	l.Helper, l.Args, l.Always = p, arrayAPMArgs, true
	l.HelperGainDB = arrayAPMGainDB // AGC2 sets the output level: no post gain, no AGC of ours
	l.ErrLog = func(line string) { ms.d.log.Info("apmd", "msg", line) }
}

// apmdFailedNow reports whether err is apmd's first failure on the Echo Dot
// 2 (it would not start or died): from now on the array runs without it
// (arrayHelper), logged here once.
func (ms *micSource) apmdFailedNow(err error) bool {
	if ms.apmdFailed || !localmic.IsHelperError(err) {
		return false
	}
	ms.d.log.Warn("apmd failed: the microphone array goes on without noise suppression until clockd restarts", "err", err)
	ms.apmdFailed, ms.apmdNoted = true, true
	return true
}

// localMic is the Mic runLocal runs for src, set up for it: the same hooks
// on every source, then the source's own.
func (ms *micSource) localMic(src string) *localmic.Mic {
	l := &localmic.Mic{Log: ms.d.log, SetReference: ms.d.out.SetReference,
		NullOn:   func() bool { return ms.d.cfg.Get().Voice.MicNull },
		NullHold: ms.d.nullHold.Load,
		NullPath: filepath.Join(ms.aecDir, "null.bin"),
		Level:    ms.d.feedRaw} // the vote's level: before any processing, on every source
	switch src {
	case "array":
		if ms.d.board == board.Donut {
			// The Dot 3: its four TDM microphones averaged (the Dot 2's
			// pre-gain, tdm.go), no echo canceller: there is no reference
			// yet, so the null stays off whatever the setting says. The
			// level into the helper is the Dot 2's, so it is arrayHelper's.
			l.TDM = true
			l.NullOn = nil
		} else {
			// The Dot 2: the null with the hardware loopback as its
			// reference is the echo canceller, so it is always on. The
			// array comes at the top 16 bits of 24 (+6 dB in
			// captureArray); speech at 1 m peaks around -38 dBFS there.
			l.Array = true
			l.NullOn = func() bool { return true }
		}
		// Then apmd (noise suppression, AGC2) or, without it, +12 dB and up
		// to +12 dB more for distant speech: arrayHelper.
		ms.arrayHelper(l)
	case "webrtc":
		// raw PDM -> +40 dB -> WebRTC (it brings its own AGC); runs on every block
		l.Helper, l.PreGainDB, l.Always = filepath.Join(ms.aecDir, "apmd"), 40, true
		l.ErrLog = func(line string) { ms.d.log.Info("apmd", "msg", line) }
		// developer hook: extra apmd options (e.g. "--no-aec") from <aec>/apmd.args
		if b, err := os.ReadFile(filepath.Join(ms.aecDir, "apmd.args")); err == nil {
			l.Args = strings.Fields(string(b))
			ms.d.log.Info("apmd extra options", "args", l.Args)
		}
	default:
		l.Helper, l.Model = filepath.Join(ms.aecDir, "vqed"), filepath.Join(ms.aecDir, "model.gguf")
		l.PreGainDB, l.PostGainDB, l.AGCMaxDB = 6, 18, 12
	}
	return l
}

func (ms *micSource) runLocal(ctx context.Context, src string) error {
	if ms.useLocalVQE() {
		src = "local"
	}
	l := ms.localMic(src)
	for _, p := range []string{l.Helper, l.Model} {
		if p == "" {
			continue
		}
		if _, err := os.Stat(p); err != nil {
			return err
		}
	}
	if src != "array" && vendorRunning() { // the Dot has no vendor service
		ms.d.log.Info("stopping iot_audio_capture for local audio processing", "source", src)
		if err := initService("stop"); err != nil {
			return err
		}
		time.Sleep(time.Second) // let it release the microphones
	}
	ms.vendorOn = false
	ms.set(src, "", l)
	ms.d.lvlRaw.Store(true) // the vote's level comes from the hook, not from onMic
	defer ms.d.lvlRaw.Store(false)
	err := l.Run(ctx, ms.d.onMic)
	if ctx.Err() != nil {
		return nil
	}
	return err
}
