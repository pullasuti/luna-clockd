package main

import (
	"context"
	"strings"
	"sync"
	"time"

	"lenovo-satellite/internal/hw"
)

// The Echo Dot 2's buttons do what the clock's do: volume up and down, the
// action button (the clock's play button: a turn by hand, and held for
// 0.7 s it approves a waiting web login or the setup page) and the
// microphone mute. The keys are read from every input device that carries
// one of them (hw.KeyDevices) and onKey runs as on the clock with the codes
// translated. Two things are the Dot's own:
//
//   - The mute is a momentary button. The keypad driver cuts or releases the
//     microphone line itself and reports it in privacy_state (a cut about
//     300 ms after the press, a release at once; techo5 and EchoLocal's
//     privacy drivers), so a press only starts a look at that file until it
//     differs from what clockd believes, and the line is read once at start.
//     Nothing is ever written there (and power_button_state in that
//     directory is never opened: reading it reboots the Dot).
//   - A press of a key that is already down is dropped, and the release of
//     one that is not up: the volume-down button sits on two devices (mtk-kpd
//     and gpio-keys both declare 114), and gpio-keys autorepeats.
type dotKeys struct {
	d     *daemon
	onKey func(hw.KeyEvent) // the clock's handler (d.onKey), with the codes translated
	mu    sync.Mutex
	down  map[uint16]bool
}

// runDotButtons is runButtons on the Echo Dot 2.
func (d *daemon) runDotButtons(ctx context.Context) {
	log := d.log
	if cut, err := hw.PrivacyState(); err != nil {
		log.Warn("microphone cut: read", "err", err)
	} else {
		log.Info("microphone cut at start", "muted", cut)
		d.setMuted(cut)
	}
	for ctx.Err() == nil {
		devs, err := hw.KeyDevices(hw.DotKeys...)
		if err != nil || len(devs) == 0 {
			if ctx.Err() == nil {
				log.Warn("buttons: no input device with the Dot's keys", "err", err)
				time.Sleep(time.Second)
			}
			continue
		}
		names := make([]string, len(devs))
		for i, dev := range devs {
			names[i] = dev + " (" + hw.InputName(dev) + ")"
		}
		log.Info("buttons", "devices", strings.Join(names, ", "))
		k := &dotKeys{d: d, onKey: d.onKey, down: map[uint16]bool{}}
		rctx, cancel := context.WithCancel(ctx)
		var wg sync.WaitGroup
		for _, dev := range devs {
			wg.Add(1)
			go func() {
				defer wg.Done()
				if err := hw.ReadKeys(rctx, dev, k.event); err != nil && rctx.Err() == nil {
					log.Warn("keypad", "device", dev, "err", err)
					cancel() // a device went away: start over with what is there
				}
			}()
		}
		wg.Wait()
		cancel()
		if ctx.Err() == nil {
			time.Sleep(time.Second)
		}
	}
}

// event is one key event from any of the devices.
func (k *dotKeys) event(e hw.KeyEvent) {
	k.mu.Lock()
	down := k.down[e.Code]
	switch e.Value {
	case 1:
		if down {
			k.mu.Unlock()
			return
		}
		k.down[e.Code] = true
	case 0:
		if !down {
			k.mu.Unlock()
			return
		}
		delete(k.down, e.Code)
	case 2:
		if !down { // a repeat of a press that was dropped
			k.mu.Unlock()
			return
		}
	}
	k.mu.Unlock()

	switch e.Code {
	case hw.KeyDotMute:
		if e.Value == 1 {
			go k.d.followMute()
		}
		return
	case hw.KeyDotVolumeDown:
		e.Code = hw.KeyVolumeDown
	case hw.KeyDotVolumeUp:
		e.Code = hw.KeyVolumeUp
	case hw.KeyDotAction:
		e.Code = hw.KeyPlay
	default:
		return
	}
	k.onKey(e)
}

// muteFollow: how long a press is given for the hardware to follow, and how
// often the line is read meanwhile.
const (
	muteFollow = 1500 * time.Millisecond
	mutePoll   = 100 * time.Millisecond
)

// followMute reads the microphone cut until it differs from what clockd
// believes (the driver acts on the press by itself) or muteFollow is over.
func (d *daemon) followMute() {
	for end := time.Now().Add(muteFollow); time.Now().Before(end); time.Sleep(mutePoll) {
		cut, err := hw.PrivacyState()
		if err != nil {
			d.log.Warn("microphone cut: read", "err", err)
			return
		}
		d.mu.Lock()
		was := d.hwMuted
		d.mu.Unlock()
		if cut != was {
			d.setMuted(cut)
			return
		}
	}
	d.log.Debug("mute button: the microphone cut did not change")
}
