package output

import "github.com/yobert/alsa"

// The Smart Clock with Alexa's speaker: card 0's TDM-C (hw:0,0), to the
// amplifier, opened as the stock player opens it: S32_LE stereo at 48 kHz.
// Around that, the Essential's profile (luna): the same period (480 frames,
// 10 ms) and ring (eight periods, 80 ms), the same volume curve and the same
// encode, which are the Essential's functions themselves, not copies, so
// nothing about the stream differs between the two boards. The stock player
// took periods of 1024 frames in a 4096-frame ring (MMAP); the smaller
// period is the Essential's and not tried on this device yet: if it refuses
// it, the log says what was asked and what the device offers (openDevice).
//
// Nothing else of the Essential's is here: the card has no "Dummy Power"
// control, so the amplifier is never gated and amixer never runs (gate,
// setup); there is no route to put on before the open and no jack. The
// amplifier's enable pin is left as the system set it.
//
// An underrun ends the session and Run opens the device again, as on the
// Essential (keepOpen false): nothing measured says this device stays
// usable after an xrun the way the Echo Dots' do.
//
// The device is another program's until the stock player is stopped: that
// open fails with EBUSY, which Run answers with one line and a quiet wait
// (busyWait), not a line per attempt.
var iris = profile{
	name:   "hw:0,0",
	device: 0,
	format: alsa.S32_LE,
	sample: 4,
	period: period,
	buffer: bufferFrames,
	curve:  luna.curve,
	encode: luna.encode,
}
