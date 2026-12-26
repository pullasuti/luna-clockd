package output

import (
	"context"
	"encoding/binary"
	"math"

	"github.com/yobert/alsa"

	"lenovo-satellite/internal/alsactl"
)

// The Echo Dot 3's speaker and jack: card 0's DL1_Playback (device 6), one
// front end that two routes take, each in its own format:
//
//   - Speaker (a TI TAS2770 amplifier on I2S): 96 kHz S16_LE, periods of
//     2048 frames, six in the ring (12288 frames, 128 ms, 48 KB). At 48 kHz
//     this amplifier turns voices into static, so it never runs there: the
//     mix stays at Rate like every board's and the speaker's encode
//     upsamples it 2x (up2). One speaker: the mix is averaged to mono, as
//     the Dot 2's.
//   - Jack (the SoC's own codec): 48 kHz S24_LE, 24 bits sign-extended in
//     32-bit little-endian containers, periods of 1024 frames, six in the
//     ring (6144 frames, 128 ms, 48 KB), stereo or the line out's Mono mix.
//
// Two things this card does that the code has to make impossible:
//
//   - A DL1 ring of 36 KB or less is placed in the audio block's SRAM, and
//     the kernel zeroing it at stream start panics the box (three times
//     upstream). Both rings here are 48 KB, and one that is not exactly the
//     size asked for, or 36 KB or less, is never committed: the negotiated
//     buffer is read back between the negotiation and Prepare, the call
//     that applies it (devFormat.checkRing).
//   - DL1 refuses to prepare with no back end routed ("no backend DAIs
//     enabled"), the jack's codec refuses a 96 kHz stream and the speaker
//     must never get a 48 kHz one. So every open writes its route first
//     (donutRoute), and a plug change closes the PCM before a write of the
//     other route, then opens it again in that route's format.
//
// No amplifier gate (the TAS2770 has none of its own; its digital volume
// carries the speaker's on and off), no filter chain, and the xruns are
// recovered on the open PCM as on the Dot 2 (keepOpen).
//
// The control names, values, their order and the volume curves are the
// facts of techo5's echod (MIT License, Copyright (c) 2026 TECHO5
// contributors; its text is in licenses/techo5-LICENSE.txt),
// internal/hardware/speaker/paths_donut.go, which credits echo-dot-assist
// (Gamer92000, MIT): Fire OS's mixer_paths, read off the
// unit. The code is clockd's own, written as dot.go's was from EchoLocal.

const (
	donutCard = 0

	// donutSRAM: a DL1 playback ring of this many bytes or less is put in
	// the audio block's SRAM, where the kernel's clearing of it at stream
	// start panics. The rings asked for here are 48 KB.
	donutSRAM = 36 * 1024

	// donutMix is the frames a mix step on both routes: six periods of it
	// at Rate fill 128 ms, the ring of either route.
	donutMix     = 1024
	donutPeriods = 6
)

var donut = profile{
	name:   "hw:0,6",
	device: 6,
	// the speaker's device format; the jack's is its own (jack.dev)
	rate:   2 * Rate,
	format: alsa.S16_LE,
	sample: 2,
	period: 2 * donutMix,
	buffer: donutPeriods * 2 * donutMix,
	ring:   donutSRAM,
	mix:    donutMix,
	mono:   true,
	curve:  donutSpeakerGain,
	gate:   false,
	// the route goes on before the open and says the format to open in
	routeFirst: (*Output).donutRoute,
	upsample:   true,
	keepOpen:   true,
	// encode: nil, the speaker encodes through the upsampler (Output.encode)
	encode: nil,
	jack: &jackRoute{
		dev: devFormat{
			rate:   Rate,
			format: alsa.S24_LE,
			sample: 4, // the 32-bit container
			period: donutMix,
			buffer: donutPeriods * donutMix,
			ring:   donutSRAM,
		},
		reopen: true,
		curve:  donutJackGain,
		encode: encodeStereo24,
		// the line out's Mono setting (SetJackMono), in the jack's format
		mono:  encodeMono24,
		watch: (*Output).watchDonutJack,
	},
}

// The card's mixer sequences (techo5 paths_donut.go), written with ctl and
// apply as the Dot 2's: a switch is a boolean control, written as 0 or 1;
// a mux an enumerated one, by its item.
var (
	// donutInit is written once a Run, before the first open: the external
	// amplifiers off, and the AFE's O03/O04 fed from DL1 (I05/I06), not DL2
	// (I07/I08). No back end in it: the jack's, written while a stream was
	// open at the speaker's 96 kHz, is what its codec refuses.
	donutInit = []ctl{
		{name: "LINEOUT Ext Amp Switch", value: 0},
		{name: "HP Ext Amp Switch", value: 0},
		{name: "O03 I05 Switch", value: 1},
		{name: "O04 I06 Switch", value: 1},
		{name: "O03 I07 Switch", value: 0},
		{name: "O04 I08 Switch", value: 0},
	}

	// donutSpeakerOpen is the speaker's back end: the amplifier's I2S
	// (O03_O04) alone, the codec's (INT ADDA) off.
	donutSpeakerOpen = []ctl{
		{name: "O03 I05 Switch", value: 1},
		{name: "O04 I06 Switch", value: 1},
		{name: "INT ADDA O03_O04 Switch", value: 0},
		{name: "I2S O03_O04 Switch", value: 1},
	}

	// donutJackOpen is the jack's back end: both connected, as the jack
	// needs. The amplifier's digital volume goes to zero first: the jack's
	// path, which keeps it at zero, is written after this, and until then
	// it would play the 48 kHz stream at full.
	donutJackOpen = []ctl{
		{name: "PCM Playback Volume", value: 0},
		{name: "O03 I05 Switch", value: 1},
		{name: "O04 I06 Switch", value: 1},
		{name: "INT ADDA O03_O04 Switch", value: 1},
		{name: "I2S O03_O04 Switch", value: 1},
	}

	// donutSpeakerPath is the speaker's path: the amplifier's digital
	// volume full, its own level at unity (donutAmpUnity; no Speaker gain
	// setting here), the line out fed from the amplifier stage and the
	// headphones' output open.
	donutSpeakerPath = []ctl{
		{name: "Audio Amp Playback Volume", value: 0},
		{name: "PCM Playback Volume", value: 255},
		{name: "DAC Playback Volume", value: donutAmpUnity},
		{name: "LINEOUT Mux", item: "VOICE_AMP"},
		{name: "HPOUT Mux", item: "OPEN"},
	}

	// donutJackPath is the jack's path: the amplifier silent, the codec's
	// output to the headphones. The codec's headphone amplifier at its
	// loudest step, 7 (higher is louder, tried by ear 0/3/5/7 on 2026-12-13;
	// techo5 has 3, far quieter than the speaker).
	donutJackPath = []ctl{
		{name: "Audio Amp Playback Volume", value: 7},
		{name: "PCM Playback Volume", value: 0},
		{name: "LINEOUT Mux", item: "OPEN"},
		{name: "HPOUT Mux", item: "AUDIO_AMP"},
	}

	// donutHeadphoneOff takes the jack's path down when it is left.
	donutHeadphoneOff = []ctl{{name: "HPOUT Mux", item: "OPEN"}}
)

// donutAmpUnity is the TAS2770's level, 0.5 dB a step, where the board boots
// it and Fire OS leaves it (16 of 0 to 20).
const donutAmpUnity = 16

// routeMixer is the card's mixer as donutRoute needs it: the sequences'
// writes, a few controls read back for the log, and its close.
type routeMixer interface {
	ctlWriter
	ctlReader
	Close() error
}

// openDonutMixer opens the Dot 3's mixer for a route step; a variable for
// the tests (no machine here has the card).
var openDonutMixer = func() (routeMixer, error) { return alsactl.Open(donutCard) }

// donutRoute is the Dot 3's route step, run before every open (profile.
// routeFirst): the route for the output the jack's switch picks is put on
// the card, and the device format to open in is handed back. In order:
// the init, once a Run; when the jack is left, its path off; the output's
// back ends; its path; then the caller opens the PCM.
//
// A back end that cannot be written ends the step with an error and nothing
// is opened: the card would get a stream with the wrong back end behind
// it. A path's write that fails is logged, not fatal: the stream is fed
// either way, as the Dot 2's does. Without the mixer there is no route, so
// nothing is opened either. Called with pathMu free; it holds it.
func (o *Output) donutRoute() (devFormat, error) {
	o.pathMu.Lock()
	defer o.pathMu.Unlock()

	jack := jackPlugged()
	m, err := openDonutMixer()
	if err != nil {
		o.Log.Warn("speaker mixer", "err", err)
		return devFormat{}, err
	}
	defer m.Close()

	if !o.routeUp {
		if err := apply(m, donutInit); err != nil {
			o.Log.Warn("speaker path: mixer write failed", "err", err)
		}
		o.routeUp = true
	}

	f := o.prof.devFormat()
	back, path := donutSpeakerOpen, donutSpeakerPath
	if jack {
		f, back, path = o.prof.jack.dev, donutJackOpen, donutJackPath
	} else if o.routed && o.onJack.Load() {
		// leaving the jack: its path comes down before anything of the
		// speaker's goes on
		if err := apply(m, donutHeadphoneOff); err != nil {
			o.Log.Warn("jack path: closing it failed", "err", err)
		}
	}
	if err := apply(m, back); err != nil {
		o.Log.Warn("speaker path: a back end's mixer write failed, not opening the device", "output", outputName(jack), "err", err)
		return devFormat{}, err
	}
	if err := apply(m, path); err != nil {
		o.Log.Warn("speaker path: mixer write failed", "output", outputName(jack), "err", err)
	}

	// the route is this one from now on: the jack's switch may ask for the other again
	changed := !o.routed || o.onJack.Load() != jack
	o.onJack.Store(jack)
	o.routed = true
	o.reroute.Store(false)
	if changed {
		o.Log.Info("speaker path up", "output", o.routeName(), "controls", readBack(m,
			"PCM Playback Volume", "DAC Playback Volume", "INT ADDA O03_O04 Switch", "I2S O03_O04 Switch",
			"LINEOUT Mux", "HPOUT Mux"))
	}
	return f, nil
}

// requestRoute is what the jack's switch asks for: the other output. The
// session that runs ends with errReroute, so its PCM is closed before a
// write of the other route, and the next session writes that route and
// opens the device in its format. True: nothing more to ask (the followJack
// contract; before the first route the session reads the switch itself).
func (o *Output) requestRoute(jack bool) bool {
	o.pathMu.Lock()
	defer o.pathMu.Unlock()
	if !o.routed || o.onJack.Load() == jack {
		return true
	}
	if jack {
		o.Log.Info("jack: plugged in, the device opens again for it (the speaker off)")
	} else {
		o.Log.Info("jack: unplugged, the device opens again for the speaker")
	}
	o.reroute.Store(true)
	return true
}

// watchDonutJack follows the jack's switch while the playback runs, with the
// Dot 2's watch's debounce.
func (o *Output) watchDonutJack(ctx context.Context) { o.followJack(ctx, o.requestRoute) }

// outputName is an output's name for the log.
func outputName(jack bool) string {
	if jack {
		return "jack"
	}
	return "speaker"
}

// donutSpeakerCurve is the Dot 3's speaker curve (techo5 paths_donut.go,
// dotCurves): the attenuation in dB at the 31 steps. Its low end is the
// board's own: the Dot 2's first step, -33 dB, was still far from quiet
// through the TAS2770, so the first step is -55 dB and the low steps come
// up 3 to 4 dB at a time to the Dot 2's curve at step 12.
var donutSpeakerCurve = [31]float64{
	-90, -55, -51, -47, -43, -39, -35, -31, -27, -23,
	-20, -17, -14, -12, -10, -9, -8, -7, -6, -5,
	-4.5, -4, -3.5, -3, -2.5, -2, -1.5, -1, -0.5, -0.25, 0,
}

// donutJackCurve is the Dot 3's headphone curve: the speaker's. techo5's
// (the Dot 2's line-out curve, -19 dB at half) with the codec's amplifier
// at 3 was far quieter than the speaker at the same volume: headphones
// needed 100 % and the speaker then blasted at the unplug (heard on
// a unit, 2026-12-13). With the amplifier at 7 (donutJackPath) and this curve, half
// volume on headphones came close to the speaker's half by ear.
var donutJackCurve = donutSpeakerCurve

// donutSpeakerGain maps the master volume (0-1) onto the speaker's curve;
// donutJackGain onto the jack's.
func donutSpeakerGain(v float32) float32 { return curveGain(&donutSpeakerCurve, v) }
func donutJackGain(v float32) float32    { return curveGain(&donutJackCurve, v) }

// s24 is a sample as the jack takes it: S24_LE, 24 bits in the low three
// bytes of a 32-bit little-endian container and the fourth the sign (techo5
// widenS16). Full scale stays symmetric, as the Dot 2's S16: +1 is
// 0x007FFFFF, -1 is 0xFF800001.
func s24(s float32) uint32 { return uint32(int32(float64(s) * 8388607)) }

// encodeStereo24 clips the stereo mix and writes it as S24_LE as it is: the
// jack carries both channels.
func encodeStereo24(mix []float32, out, lb []byte) bool {
	sound := false
	for i, s := range mix {
		s = clip(s)
		if s > ampSilent || s < -ampSilent {
			sound = true
		}
		mix[i] = s
		binary.LittleEndian.PutUint32(out[i*4:], s24(s))
		binary.LittleEndian.PutUint32(lb[i*4:], math.Float32bits(s))
	}
	return sound
}

// encodeMono24 is encodeMono16 in the jack's format: the stereo mix
// averaged into both channels (the line out's Mono setting), S24_LE.
func encodeMono24(mix []float32, out, lb []byte) bool {
	sound := false
	for i := 0; i+1 < len(mix); i += 2 {
		l, r := clip(mix[i]), clip(mix[i+1])
		if l > ampSilent || l < -ampSilent || r > ampSilent || r < -ampSilent {
			sound = true
		}
		m := (l + r) / 2
		mix[i], mix[i+1] = m, m
		u := s24(m)
		binary.LittleEndian.PutUint32(out[i*4:], u)
		binary.LittleEndian.PutUint32(out[i*4+4:], u)
		f := math.Float32bits(m)
		binary.LittleEndian.PutUint32(lb[i*4:], f)
		binary.LittleEndian.PutUint32(lb[i*4+4:], f)
	}
	return sound
}

// up2 is the Dot 3's speaker encode: the mix clipped and averaged to mono
// in place (one speaker; what follows the speaker, the loopback and the
// tap, gets that mono mix at Rate, as on the Dot 2), then upsampled 2x for
// the 96 kHz device and written as S16_LE, the same sample in both
// channels. Of each pair of output samples the first is the input sample
// itself and the second the half-band's, from the inputs around it.
//
// The filter is the alarm copies' (web.HalfBand24, the copy engine's
// resampler) run the other way: a Kaiser-windowed-sinc half-band, 65 taps
// (beta 7.86), every other tap zero, so a computed sample costs 16
// multiplies. At 96 kHz it is flat to 20 kHz, -6 dB at 24 kHz, 60 dB down
// from 27.7 kHz and 74 dB at 28 kHz; the image of a 1 kHz tone at 47 kHz
// is 90 dB down. Unity gain at DC (the taps are the decimator's doubled:
// the zero-stuffed signal carries half the amplitude).
//
// The inputs the outputs still wait for are kept from one period to the
// next (x), so nothing clicks at a period boundary: the stream out is
// continuous, 16 frames (a third of a millisecond) behind the mix.
type up2 struct {
	x []float32 // upHist inputs from the period before, then this period's mono frames
}

const (
	// upM is half the filter's length (2*upM+1 taps).
	upM = 32
	// upHalf is the pairs a side of the midpoint between two inputs.
	upHalf = upM / 2
	// upHist is the inputs kept from the period before: what the first
	// outputs of a period still need.
	upHist = upM - 1
)

// upCentre is the tap at the centre, upOdd the taps at the odd offsets
// 1, 3, ..., from it (each for its symmetric pair): web.HalfBand24's taps
// doubled. Regenerated by the test from the same design.
const upCentre float32 = 1.00002

var upOdd = [upHalf]float32{
	0.634354, -0.20546012, 0.116352476, -0.076145,
	0.052619044, -0.03703871, 0.026056483, -0.018094815,
	0.012285082, -0.008081472, 0.0051009287, -0.0030517783,
	0.0017009492, -0.0008588599, 0.00037229926, -0.000120510245,
}

// newUp2 is an upsampler for periods of frames mono frames, its history
// silence.
func newUp2(frames int) *up2 {
	return &up2{x: make([]float32, upHist+frames)}
}

// encode is the profile's encode (profile.encode) for the speaker's route.
func (u *up2) encode(mix []float32, out, lb []byte) bool {
	n := len(mix) / Channels
	if upHist+n > len(u.x) {
		u.x = make([]float32, upHist+n) // a longer period than before: from silence
	}
	x := u.x

	sound := false
	for i := 0; i < n; i++ {
		l, r := clip(mix[2*i]), clip(mix[2*i+1])
		if l > ampSilent || l < -ampSilent || r > ampSilent || r < -ampSilent {
			sound = true
		}
		m := (l + r) / 2
		mix[2*i], mix[2*i+1] = m, m
		x[upHist+i] = m
		f := math.Float32bits(m)
		binary.LittleEndian.PutUint32(lb[8*i:], f)
		binary.LittleEndian.PutUint32(lb[8*i+4:], f)
	}

	// n input frames make 2n output frames. Pair j (frames 2j and 2j+1) is
	// input j-upHalf's own sample and the half-band's between it and the
	// next: the first upHalf pairs finish the period before, whose inputs
	// are kept in x, so every period writes n pairs and the stream out never
	// breaks. Each frame carries its sample on both channels.
	for j := 0; j < n; j++ {
		// the 2*upHalf inputs from x[i-upHalf+1] to x[i+upHalf], around
		// the midpoint between x[i] and x[i+1]
		w := x[j : j+2*upHalf]
		y := float32(0)
		for k, t := range upOdd {
			y += t * (w[upHalf-1-k] + w[upHalf+k])
		}
		sample, between := uint16(s16(w[upHalf-1]*upCentre)), uint16(s16(y))
		binary.LittleEndian.PutUint16(out[8*j:], sample)
		binary.LittleEndian.PutUint16(out[8*j+2:], sample)
		binary.LittleEndian.PutUint16(out[8*j+4:], between)
		binary.LittleEndian.PutUint16(out[8*j+6:], between)
	}
	copy(x[:upHist], x[n:n+upHist])
	return sound
}

// s16 is a sample for the S16_LE device, full scale kept (the filter can
// step past it a little).
func s16(v float32) int16 {
	return int16(max(-32768, min(32767, float64(v)*32767)))
}
