package main

import (
	"context"
	"time"

	"lenovo-satellite/internal/hw"
)

// The Smart Clock with Alexa's buttons and mute switch (hw.IrisKeys): GPIOs
// the stock kernel exports, polled every irisPollEvery from one goroutine.
// The events carry the clock's own key codes, so onKey runs as on the
// Essential with nothing translated. The mute is a level, not a key: the
// level at start, then every change, sets the hardware mute as the
// Essential's slide switch does (setMuted). Which level means "muted" is
// not verified on a device yet (hw.IrisMutedLevel), so the raw level is
// logged at start and on every change.
//
// While the GPIOs cannot be read (not exported, a file gone) the reader says
// so once per failure and tries again every irisRetryEvery: no log spam, and
// lines the kernel exports late are picked up.
//
// What the buttons do is onKey's, as on the Essential, with one difference:
// alarm and volume down held together is never a hold there (stockCombo),
// since that is the Essential's way back to its own stock software, which
// this clock does not have; the two buttons act on their own. Both volume
// buttons held for 5 s ask for the setup hotspot as everywhere, whose script
// is not installed on this clock: the request fails cleanly (setup.Toggle),
// as on any clock without the script.

// The Smart Clock with Alexa's GPIOs: where the kernel exports them, how
// often they are read, and how long to wait when they cannot be. Variables
// for the tests.
var (
	irisGPIORoot   = "/sys/class/gpio"
	irisPollEvery  = 20 * time.Millisecond
	irisRetryEvery = 5 * time.Second
)

// runIrisButtons is runButtons on the Smart Clock with Alexa.
func (d *daemon) runIrisButtons(ctx context.Context) {
	lastErr := ""
	for ctx.Err() == nil {
		k, err := hw.OpenIrisKeys(irisGPIORoot)
		if err == nil {
			lastErr = ""
			err = d.followIrisKeys(ctx, k)
		}
		if ctx.Err() != nil {
			return
		}
		if msg := err.Error(); msg != lastErr { // one line per failure, not one per try
			d.log.Warn("buttons: the GPIOs cannot be read, trying again", "every", irisRetryEvery, "err", err)
			lastErr = msg
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(irisRetryEvery):
		}
	}
}

// followIrisKeys follows the opened lines until ctx ends or a read fails:
// the mute at start, then the buttons and every change of the mute.
func (d *daemon) followIrisKeys(ctx context.Context, k *hw.IrisKeys) error {
	defer k.Close()
	level, muted := k.Mute()
	d.log.Info("buttons", "gpios", k.Describe(), "every", irisPollEvery)
	d.log.Info("mute switch at start", "gpio", hw.IrisGPIOMute, "level", level, "muted", muted, "direction_before", k.MuteDirection())
	d.setMuted(muted)
	return k.Run(ctx, irisPollEvery, d.onKey, d.irisMute)
}

// irisMute is the mute switch's level as the reader reports each change:
// the hardware mute follows it, as the Essential's follows its slide switch.
func (d *daemon) irisMute(level string, muted bool) {
	d.log.Info("mute switch", "gpio", hw.IrisGPIOMute, "level", level, "muted", muted)
	d.setMuted(muted)
}
