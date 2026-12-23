package main

import (
	"errors"
	"os"
	"path/filepath"
	"time"

	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/hw"
	"lenovo-satellite/internal/output"
)

// Factory reset without a display (the Echo Dot 2; the clock has its
// back-to-stock hold, stockreset.go): hold the action button and volume down
// together for resetHoldSteps seconds. The ring shows the hold as the clock's
// face does the pips: warm amber, one arc more every 3 s (the ring's ledStock
// shape, ring.go); the last five seconds are the radio time signal, then the
// long pip. Letting go of either button cancels. The same reset is a button
// on the System page (POST /api/reset), behind the web login.
//
// What it clears is "settings only", the safer default (docs/halo-m7a.md has
// the choice): every setting, the alarms, the Home Assistant token, the web
// logins and the password. Kept: the program, the wake word models, the
// microphone's files, the SSH keys and switch, the device's name, and the
// Home Assistant key (api.key), so Home Assistant needs no re-adding. The
// Wi-Fi is techo5's and untouched. clockd restarts into the defaults.
//
// In rescue mode the hold works too (the buttons and the web UI are what
// rescue mode keeps), which is the way out of a unit whose settings crash it.

const resetHoldSteps = 10 // seconds

// resetPip: the step plays a short pip (the last five seconds; the earlier
// ones are silent, so a short hold stays quiet).
func resetPip(s int) bool { return s >= resetHoldSteps-5 }

// resetFiles go in a settings reset; resetDirs too (relative to the state
// directory). Everything else stays.
var (
	resetFiles = []string{"config.json", "alarms.json", "sessions.json", "password.json",
		"ha_token", "time.stamp", "library.json", "update/upload.tar.gz", "update/notes.json"}
	resetDirs = []string{"alarm-music"}
)

// resetSettings is the settings reset on disk: resetFiles and resetDirs go,
// and state.json keeps only the device's two names.
func resetSettings(dir string) error {
	var errs []error
	for _, f := range resetFiles {
		if err := os.Remove(filepath.Join(dir, f)); err != nil && !errors.Is(err, os.ErrNotExist) {
			errs = append(errs, err)
		}
	}
	for _, d := range resetDirs {
		if err := os.RemoveAll(filepath.Join(dir, d)); err != nil {
			errs = append(errs, err)
		}
	}
	if err := config.UpdateState(filepath.Join(dir, "state.json"), func(s *config.State) {
		name, friendly := s.DeviceName, s.FriendlyName
		*s = config.State{DeviceName: name, FriendlyName: friendly}
	}); err != nil {
		errs = append(errs, err)
	}
	return errors.Join(errs...)
}

// resetCombo follows the action button and volume down, as the clock's
// stockCombo follows alarm and volume down. It reports whether it used the
// event (the two buttons do nothing else while the hold runs). The hold's
// start is d.stockAt, so the ring's own stock-hold shape draws it.
func (d *daemon) resetCombo(e hw.KeyEvent) bool {
	if e.Value == 2 { // autorepeat: only swallowed while the hold runs
		d.mu.Lock()
		on := !d.stockAt.IsZero()
		d.mu.Unlock()
		return on
	}
	down := e.Value == 1
	d.mu.Lock()
	if e.Code == hw.KeyPlay {
		d.resetAction = down
	} else {
		d.resetVolDn = down
	}
	on := !d.stockAt.IsZero()
	switch {
	case !on && d.resetAction && d.resetVolDn && !d.volUpDown:
		at := time.Now()
		d.stockAt = at
		d.mu.Unlock()
		d.stopVolumeRepeat()
		if e.Code == hw.KeyPlay { // volume down came first and stepped the volume
			d.changeVolume(+0.05)
		}
		d.log.Info("factory reset hold started (action + volume down)")
		go d.resetHold(at)
		return true
	case on:
		if !down {
			d.stockAt = time.Time{}
			if e.Code == hw.KeyVolumeDown {
				d.volDnDown = false // its press may have gone to volCombo
			}
			d.mu.Unlock()
			d.updateLEDs()
			d.log.Info("factory reset hold let go: nothing changed")
			return true
		}
		d.mu.Unlock()
		return true
	}
	d.mu.Unlock()
	return false
}

// resetHold runs the hold: a pip in each of the last five seconds and the
// long one, then the reset and a restart. Letting go (stockAt cleared) ends
// it at any step.
func (d *daemon) resetHold(at time.Time) {
	still := func() bool {
		d.mu.Lock()
		defer d.mu.Unlock()
		return d.stockAt.Equal(at)
	}
	for s := 0; s < resetHoldSteps; s++ {
		if !still() {
			return
		}
		d.updateLEDs() // the ring's next arc (the loop only moves on a wake)
		if resetPip(s) {
			d.out.Play(output.NewSamples(output.Tone(stockPipFull, [2]float64{1000, 100}), 0), 1, "alert")
		}
		time.Sleep(time.Until(at.Add(time.Duration(s+1) * time.Second)))
	}
	if !still() {
		return
	}
	d.out.Play(output.NewSamples(output.Tone(stockPipFull, [2]float64{1000, 500}), 0), 1, "alert")
	err := d.resetNow()
	time.Sleep(time.Until(at.Add((resetHoldSteps + 1) * time.Second))) // the long pip rings out first
	if err != nil {
		d.mu.Lock()
		d.stockAt = time.Time{}
		d.mu.Unlock()
		d.log.Error("factory reset failed: settings kept", "err", err)
		d.out.Play(output.NewSamples(d.chimeError, 0), 1, "alert")
		d.flashError()
		return
	}
	d.out.Play(output.NewSamples(output.Melody(-12, output.Bell, seq("C5", 160, "E5", 160, "G5", 160, "C6", 1200)...), 0), 1, "alert")
	time.Sleep(2500 * time.Millisecond)
	d.restartClockd()
}

// resetNow is the reset itself: the files, the web logins, and no setting
// of this run written back on the way out.
func (d *daemon) resetNow() error {
	err := resetSettings(d.stateDir)
	d.mu.Lock()
	d.settingsReset = true // flushSavers must not write the old settings back
	d.mu.Unlock()
	// a change still in its debounce would be written after the reset
	d.volSaver.Drop()
	d.ledSaver.Drop()
	d.nlSaver.Drop()
	d.nlSchedSaver.Drop()
	d.sw.drop()
	if d.auth != nil {
		d.auth.Reset()
	}
	if err == nil {
		d.log.Warn("factory reset: settings cleared; clockd restarts")
	}
	return err
}

// restartClockd asks for the restart (the supervisor starts clockd again)
// and logs when nothing would answer it (a daemon run by hand without the
// web UI).
func (d *daemon) restartClockd() {
	if d.restart == nil {
		d.log.Warn("restart asked, but this clockd has no restart hook: stop it by hand")
		return
	}
	go func() { time.Sleep(300 * time.Millisecond); d.restart() }()
}
