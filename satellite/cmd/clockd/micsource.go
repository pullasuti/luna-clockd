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
//
// The Smart Clock with Alexa (board.Iris) has no vendor service either: its
// PDM pair (hw:0,1) runs through the clock's "webrtc" chain (runPDM: the raw
// microphones at +40 dB, apmd's echo canceller and noise suppression with
// clockd's own mix as the reference, the two-mic null by the setting), and
// without apmd (not installed yet, or it failed) the plain capture, so the
// wake word works before the helper is. The source shows as "webrtc"
// whatever voice.mic_source says, and the LocalVQE flag file does not apply.
type micSource struct {
	d        *daemon
	aecDir   string
	mu       sync.Mutex
	active   string // what really runs now
	err      string // why local is not running, if it was asked for
	local    *localmic.Mic
	vendorOn bool // we know iot_audio_capture is running (or we started it)

	// apmd after it failed once (the Echo Dots' array, the Smart Clock with
	// Alexa's pair: the plain capture until clockd restarts), apmdNoted once
	// the fallback is logged.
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

// The vendor service (iot_audio_capture), as the clock's sources reach it;
// variables for the tests, where no vendor service exists on any board.
var (
	initService = func(verb string) error {
		return exec.Command("/system/bin/"+verb, "iot_audio").Run()
	}
	// vendorRunning: init still has iot_audio_capture up (unknown counts as yes).
	vendorRunning = func() bool {
		out, err := exec.Command("/system/bin/getprop", "init.svc.iot_audio").Output()
		return err != nil || strings.TrimSpace(string(out)) != "stopped"
	}
)

// vendorService reports whether the board runs iot_audio_capture, the vendor
// capture the clock's sources stop and fall back to: the Essential, and
// anything not recognised as the Essential. Neither Echo Dot nor the Smart
// Clock with Alexa has it; their own capture is their only source.
func (ms *micSource) vendorService() bool { return ms.d.board == board.Luna }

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
// Not on the Smart Clock with Alexa: its one chain is the webrtc one.
func (ms *micSource) useLocalVQE() bool {
	if ms.d.board == board.Iris {
		return false
	}
	_, err := os.Stat(filepath.Join(filepath.Dir(ms.aecDir), "use-localvqe"))
	return err == nil && ms.installed("local")
}

// The loops run() picks between, and the capture they run; variables for
// the tests.
var (
	dotMics   = (*micSource).runArray
	clockMics = (*micSource).runClock
	pdmMics   = (*micSource).runPDM
	localRun  = (*micSource).runLocal
)

// run is the microphone source until ctx ends; the board says which: both
// Echo Dots run theirs (runArray: runLocal's "array" is the Dot 2's array
// or the Dot 3's TDM), the Smart Clock with Alexa its PDM pair through the
// clock's webrtc chain without the vendor service (runPDM), the clock its
// own sources.
func (ms *micSource) run(ctx context.Context) {
	switch ms.d.board {
	case board.Donut, board.Biscuit:
		dotMics(ms, ctx) // the Dots' one source (below); no vendor service there
	case board.Iris:
		pdmMics(ms, ctx) // the pair through the clock's chain; no vendor service there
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
func (ms *micSource) runArray(ctx context.Context) { ms.runOwn(ctx, "array", "microphone array") }

// runPDM is run() on the Smart Clock with Alexa: the same loop on its PDM
// pair through the clock's webrtc chain (runLocal's "webrtc": apmd when it
// is installed, else the plain capture, pdmHelper), the source name "webrtc"
// in the status whatever voice.mic_source says, since there is no vendor
// service to want instead. Mute stops the capture; a failure is retried
// after a pause, apmd's without one (the plain capture at once).
func (ms *micSource) runPDM(ctx context.Context) { ms.runOwn(ctx, "webrtc", "microphones") }

// micRetry is how long runOwn waits after the capture failed, before it is
// started again; a variable for the tests.
var micRetry = 3 * time.Second

// runOwn is the loop of a board with no vendor service (the Echo Dots, the
// Smart Clock with Alexa): its own capture, runLocal's src, for as long as
// nothing mutes it, restarted after a failure with a pause (there is
// nothing to fall back to); a failure of apmd is not retried with apmd: the
// plain capture follows at once (apmdFailedNow). Muted, the capture does
// not run at all, as on the clock. what names the capture in the log.
func (ms *micSource) runOwn(ctx context.Context, src, what string) {
	log := ms.d.log
	if err := os.MkdirAll(ms.aecDir, 0o755); err != nil { // the echo canceller keeps what it learned there
		log.Warn("aec directory", "err", err)
	}
	for ctx.Err() == nil {
		if ms.d.isMuted() {
			ms.set(src, "", nil)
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
		if err := localRun(ms, sctx, src); err != nil && sctx.Err() == nil && !ms.d.isMuted() {
			if ms.apmdFailedNow(err) { // the capture as without apmd, at once
				cancel()
				continue
			}
			log.Error(what+" failed; retrying", "err", err)
			ms.set(src, err.Error(), nil)
			time.Sleep(micRetry)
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
// installed and has not failed, else the plain array as before apmd came
// (plainChain). The helper runs on every block (its noise suppression is
// wanted in a quiet room too).
func (ms *micSource) arrayHelper(l *localmic.Mic) {
	p := filepath.Join(ms.aecDir, "apmd")
	if _, err := os.Stat(p); err != nil || ms.apmdFailed {
		ms.plainChain(l, "microphone array without noise suppression: no apmd", p)
		return
	}
	l.Helper, l.Args, l.Always = p, arrayAPMArgs, true
	l.HelperGainDB = arrayAPMGainDB // AGC2 sets the output level: no post gain, no AGC of ours
	l.ErrLog = func(line string) { ms.d.log.Info("apmd", "msg", line) }
}

// pdmHelper sets up the Smart Clock with Alexa's chain, the clock's webrtc
// one (localMic): apmd when it is installed and has not failed, else the
// plain capture as the Dot's array runs without it (plainChain: +40 dB
// before 16 bits, then +12 dB and up to +12 dB more of our automatic gain),
// with no echo canceller nor noise suppression until the helper is there.
// The helper runs on every block, as on the clock.
func (ms *micSource) pdmHelper(l *localmic.Mic) {
	p := l.Helper
	if _, err := os.Stat(p); err != nil || ms.apmdFailed {
		ms.plainChain(l, "microphones without apmd: no echo canceller nor noise suppression, the plain capture", p)
		return
	}
}

// plainChain is the chain without apmd (not installed, or failed since:
// apmdFailedNow): no helper, +12 dB and up to +12 dB more of our automatic
// gain for distant speech. Said once, with what is lost (what) and the
// helper's path.
func (ms *micSource) plainChain(l *localmic.Mic, what, p string) {
	if !ms.apmdNoted {
		ms.d.log.Info(what, "path", p)
		ms.apmdNoted = true
	}
	l.Helper, l.Args, l.Always = "", nil, false
	l.PostGainDB, l.AGCMaxDB = 12, 12
}

// apmdFailedNow reports whether err is apmd's first failure on a board with
// no vendor service (it would not start or died): from now on the capture
// runs without it (arrayHelper, pdmHelper), logged here once with what
// goes on without it.
func (ms *micSource) apmdFailedNow(err error) bool {
	if ms.apmdFailed || !localmic.IsHelperError(err) {
		return false
	}
	without := "the microphone array goes on without noise suppression"
	if ms.d.board == board.Iris {
		without = "the microphones go on without their echo canceller and noise suppression"
	}
	ms.d.log.Warn("apmd failed: "+without+" until clockd restarts", "err", err)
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
		if ms.d.board == board.Iris {
			// The Smart Clock with Alexa: the same chain on its pair
			// (hw:0,1; hw:0,2 carries the speaker signal too, but 16 bits
			// wide, taken before our +40 dB: not used), without a vendor
			// capture to fall back to, so apmd may be missing (pdmHelper).
			// That the pair takes S32_LE at 16 kHz is the Essential's, the
			// same SoC and PDM block: not verified on this board; the
			// open's error says what was asked and what it offered.
			l.Device, l.HelperOptional = 1, true
			// Its speaker is louder at the microphones than the Essential's.
			// Ten minutes of recorded rock through apmd: 1 to 4 false stop
			// words per run as captured, none 12 dB lower, and a voice over
			// the music was heard as often (docs/notes.md, 2026-12-31).
			l.LoudCutDB = 12
			ms.pdmHelper(l)
		}
		// developer hook: extra apmd options (e.g. "--no-aec") from
		// <aec>/apmd.args, where apmd runs
		if l.Helper != "" {
			if b, err := os.ReadFile(filepath.Join(ms.aecDir, "apmd.args")); err == nil {
				l.Args = strings.Fields(string(b))
				ms.d.log.Info("apmd extra options", "args", l.Args)
			}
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
	if ms.vendorService() && vendorRunning() { // the Echo Dots and the Smart Clock with Alexa have none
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
