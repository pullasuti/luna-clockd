package output

import (
	"context"
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"strings"
	"time"

	"github.com/yobert/alsa"

	"lenovo-satellite/internal/alsactl"
)

// The Echo Dot 2's speaker: card 0 device 23 (pcmC0D23p, a TLV320AIC3204
// behind MediaTek's DL1 playback ring). Nothing of the clock's device is the
// same:
//
//   - hw:0,23 is negotiated as S16_LE (the codec's own format; S32_LE is
//     accepted by the driver but nobody has heard it), 48 kHz, stereo.
//   - The ring takes at most four periods, and a 480-frame period caps the
//     buffer at 1920 frames (40 ms; a 3840-frame buffer is refused). So the
//     buffer only grows with the period: the mix runs in 2048-frame steps
//     over an 8192-frame ring (170 ms), twice the 1024 x 4 that underran
//     every 5-20 minutes.
//   - An xrun is recovered on the open PCM (keepOpen; pcm.go): closing and
//     reopening the device ran the mixer sequence again, amplifier off and
//     on, which is a loud double pop.
//   - Nothing opens the codec's DAPM routes without Android, so the mixer is
//     set here, in-process through the control ioctls (the Dot's image has no
//     amixer): the vendor HAL's sequence as EchoLocal recorded it.
//   - The amplifier stays on and is fed silence: it hisses when idle, but
//     switching it clicks (EchoMuse's finding, techo5's docs/hardware.md),
//     so there is no idle gating here.
//   - One speaker plays the right channel only ("Right Channel Only"), so
//     the stereo mix is averaged into both channels.
//   - The master volume follows the vendor's speaker curve: 31 steps of
//     attenuation in dB.
//   - The 3.5 mm jack (a line out to a dock or powered speaker) takes over
//     while something is plugged in (jackPath, polled): the amplifier off,
//     the vendor's headphone route (Audio_DacMux_Setting On sends the DAC
//     to the jack), the vendor's headphone curve, and stereo (headphones
//     play L and R), or the mono mix on both channels where the line out
//     is set to mono: a single-speaker dock takes the left only.
//     ChannelTest tells the two apart by ear. Pulled out, the speaker
//     route comes back.
//     Proven on Dot #2 (2026-12-08): with the amplifier off and the mux on
//     only the dock played; the amplifier alone gates the speaker.
//
// The mixer sequences and the volume curve are adapted from EchoLocal (MIT
// License, Copyright (c) 2026 Yuri Gelfand), internal/hardware/speaker/
// paths_dot.go and paths.go; they are the vendor HAL's values, read off the
// device. The codec's "biquad coefficients" (117 bytes: six flat biquads and
// the vendor's closing filter) are written with the amplifier off, as the
// vendor HAL's audio_device.xml and techo5's echod do on every start: the
// control reads back as zeros until something writes it (dotEQ).
const (
	dotDevice = 23
	dotPeriod = 2048
	dotBuffer = dotPeriod * 4

	// codecSettle: the vendor HAL lets the codec idle this long after a
	// route change before it enables the amplifier
	codecSettle = 1100 * time.Millisecond

	dotCard = 0
)

var biscuit = profile{
	name:     "hw:0,23",
	device:   dotDevice,
	format:   alsa.S16_LE,
	sample:   2,
	period:   dotPeriod,
	buffer:   dotBuffer,
	mono:     true,
	curve:    speakerGain,
	gate:     false,
	setup:    (*Output).dotPath,
	keepOpen: true,
	encode:   encodeMono16,
	jack: &jackRoute{
		curve: jackGain,
		// stereo, as the jack is wired (headphones play both sides); the
		// line out's Mono setting (SetJackMono) plays the speaker's mono
		// mix instead, for a single-speaker dock that takes the left
		// channel only (one tried on 2026-12-08 does)
		encode: encodeStereo16,
		watch:  (*Output).watchJack,
	},
}

// ctl is one mixer write: an item name (an enumerated control, or On/Off
// for a switch) or an integer.
type ctl struct {
	name  string
	item  string
	value int64
}

// ctlWriter is the part of *alsactl.Mixer the sequences need (a test records).
type ctlWriter interface {
	SetInt(name string, v int64) error
	SetEnum(name, item string) error
}

// apply writes a sequence in order; the first failure ends it.
func apply(w ctlWriter, seq []ctl) error {
	for _, c := range seq {
		var err error
		if c.item != "" {
			err = w.SetEnum(c.name, c.item)
		} else {
			err = w.SetInt(c.name, c.value)
		}
		if err != nil {
			return err
		}
	}
	return nil
}

// The vendor HAL's sequences (EchoLocal paths_dot.go): with the amplifier
// off, the DAC routes, then the speaker route; the codec settles; the
// amplifier comes on; then the stream is fed.
var (
	dotInit = []ctl{
		{name: "HPL Output Mixer L_DAC Switch", item: "On"},
		{name: "HPR Output Mixer R_DAC Switch", item: "On"},
		{name: "Ext_Speaker_Amp_Switch", item: "Off"},
		{name: "Audio_DacMux_Setting", item: "On"},
		{name: "Ignore Ramp Up", item: "Off"},
		{name: "HP Driver Gain Volume", value: 0},
	}
	dotSpeaker = []ctl{
		{name: "Audio_DacMux_Setting", item: "Off"},
		{name: "Right Channel Only", item: "On"},
		{name: "HP Driver Gain Volume", value: 6}, // 0 dB for the speaker (the jack takes 11)
	}
	dotAmpOn  = []ctl{{name: "Ext_Speaker_Amp_Switch", item: "On"}}
	dotAmpOff = []ctl{{name: "Ext_Speaker_Amp_Switch", item: "Off"}}

	// the vendor's ext_headphone_output turnon and turnoff (the unit's
	// /store/techo5/audio_device.xml; EchoLocal paths_dot.go): the jack's
	// driver gain is 11 (+5 dB), both channels, the DAC muxed to the jack
	dotJack = []ctl{
		{name: "Ignore Ramp Up", item: "On"},
		{name: "HP Driver Gain Volume", value: 11},
		{name: "Audio_DacMux_Setting", item: "On"},
		{name: "Right Channel Only", item: "Off"},
	}
	dotJackOff = []ctl{
		{name: "Audio_DacMux_Setting", item: "Off"},
		{name: "Right Channel Only", item: "On"},
		{name: "Ignore Ramp Up", item: "Off"},
	}
)

// The headphone jack's switch: "1" while something is plugged in (ACCDET).
var jackPath = "/sys/class/switch/h2w/state"

// jackPoll is how often the switch is read (a variable: a test polls fast).
var jackPoll = 500 * time.Millisecond

// jackHold: polls a new state must last before the route follows it (a plug
// going in can bounce).
const jackHold = 2

// jackPlugged reads the jack's switch; a unit without one has no jack.
func jackPlugged() bool {
	b, err := os.ReadFile(jackPath)
	return err == nil && strings.TrimSpace(string(b)) == "1"
}

// sleep is time.Sleep (a test waits for nothing).
var sleep = time.Sleep

// dotEQControl is the codec's filter chain.
const dotEQControl = "biquad coefficients"

// dotEQ is the chain the vendor writes at start (the unit's own
// /store/techo5/audio_device.xml, the same in techo5's echod paths_dot.go,
// MIT): six flat biquads and one closing filter, the only part that is not
// flat (a low cut ahead of the speaker).
var dotEQ = []byte{
	128, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
	128, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
	128, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
	128, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
	128, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
	128, 0, 1, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0, 0,
	127, 247, 0, 0, 128, 9, 0, 0, 127, 239, 0, 0, 0, 17, 0, 0,
	0, 17, 0, 0, 127, 222, 0, 0, 15, 0, 0,
}

// eqMixer is the part of *alsactl.Mixer writeDotEQ needs (a test records).
type eqMixer interface {
	Find(name string) (alsactl.Control, error)
	SetBytes(name string, data []byte) error
	GetBytes(c alsactl.Control) ([]byte, error)
}

// writeDotEQ writes dotEQ where the codec has the control (a kernel without
// it applies its own) and reads it back; it says what it found.
func writeDotEQ(m eqMixer) (string, error) {
	c, err := m.Find(dotEQControl)
	if err != nil {
		return "no such control", nil
	}
	if err := m.SetBytes(dotEQControl, dotEQ); err != nil {
		return "", err
	}
	b, err := m.GetBytes(c)
	if err != nil {
		return "", err
	}
	if string(b) != string(dotEQ) {
		return "", fmt.Errorf("read back %d bytes that differ", len(b))
	}
	return "written", nil
}

// dotPath opens the path through the card's mixer: the speaker's, or the
// jack's while something is plugged in. A write that fails is logged, not
// fatal: the stream is fed either way, as EchoLocal does.
func (o *Output) dotPath() error {
	o.pathMu.Lock()
	defer o.pathMu.Unlock()
	m, err := alsactl.Open(dotCard)
	if err != nil {
		o.Log.Warn("speaker mixer", "err", err)
		return nil
	}
	defer m.Close()
	if ma, mi, p, err := m.Version(); err == nil {
		o.Log.Info("speaker mixer", "card", dotCard, "protocol", fmt.Sprintf("%d.%d.%d", ma, mi, p))
	}
	if err := apply(m, dotInit); err != nil {
		o.Log.Warn("speaker path: mixer write failed", "err", err)
	}
	// the filter chain with the amplifier off (dotInit), before the route
	if how, err := writeDotEQ(m); err != nil {
		o.Log.Warn("speaker filter chain: not written", "err", err)
	} else {
		o.Log.Info("speaker filter chain", "state", how)
	}
	o.dotRoute(m, jackPlugged())
	o.routed = true
	o.Log.Info("speaker path up", "output", o.routeName(), "controls", readBack(m,
		"Ext_Speaker_Amp_Switch", "Right Channel Only", "Audio_DacMux_Setting", "Ignore Ramp Up",
		"HP Driver Gain Volume", "HPL Output Mixer L_DAC Switch", "HPR Output Mixer R_DAC Switch"))
	return nil
}

// routeName is the route in use, for the log and the status.
func (o *Output) routeName() string {
	if o.onJack.Load() {
		return "jack"
	}
	return "speaker"
}

// dotRoute writes the jack's route or the speaker's after dotInit (the
// amplifier off, nothing playing yet): the speaker's settles before its
// amplifier comes on; the jack's needs no amplifier.
func (o *Output) dotRoute(w ctlWriter, jack bool) {
	o.onJack.Store(jack)
	if jack {
		if err := apply(w, dotJack); err != nil {
			o.Log.Warn("jack path: mixer write failed", "err", err)
		}
		return
	}
	if err := apply(w, dotSpeaker); err != nil {
		o.Log.Warn("speaker path: mixer write failed", "err", err)
	}
	sleep(codecSettle)
	if err := apply(w, dotAmpOn); err != nil {
		o.Log.Warn("speaker path: amplifier on failed", "err", err)
	}
}

// dotSwitch moves a running stream between the speaker and the jack, the
// way the vendor HAL does (EchoLocal speaker.go setOutput): the old route
// is silenced first, then the volume curve changes, then the new route
// opens once the samples already in the ring (mixed for the old route's
// curve: the speaker's is up to 12 dB louder) have played into the closed
// one. Called with pathMu held.
func (o *Output) dotSwitch(w ctlWriter, jack bool) {
	if jack {
		if err := apply(w, dotAmpOff); err != nil {
			o.Log.Warn("jack path: amplifier off failed", "err", err)
		}
		o.onJack.Store(true)
		sleep(o.prof.latency() + time.Duration(o.prof.period)*time.Second/Rate)
		if err := apply(w, dotJack); err != nil {
			o.Log.Warn("jack path: mixer write failed", "err", err)
		}
		return
	}
	if err := apply(w, dotJackOff); err != nil {
		o.Log.Warn("jack path: closing it failed", "err", err)
	}
	// the speaker's settle (1.1 s) outlasts the ring
	o.dotRoute(w, false)
}

// watchJack follows the jack's switch while the playback runs: a state that
// holds for jackHold polls moves the route (once the setup wrote one; until
// then dotPath reads the switch itself).
func (o *Output) watchJack(ctx context.Context) { o.followJack(ctx, o.switchRoute) }

// followJack is the watch itself: a state that differs from the route for
// jackHold polls (a plug going in can bounce) goes to switchTo, which says
// whether it was done; false is tried again jackRetry polls later.
func (o *Output) followJack(ctx context.Context, switchTo func(jack bool) bool) {
	t := time.NewTicker(jackPoll)
	defer t.Stop()
	held := 0
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
		plugged := jackPlugged()
		if plugged == o.onJack.Load() {
			held = 0
			continue
		}
		if held++; held < jackHold {
			continue
		}
		held = 0
		if !switchTo(plugged) {
			held = -jackRetry // the mixer would not open: try again later
		}
	}
}

// jackRetry: polls to wait after a switch whose mixer would not open (~10 s)
const jackRetry = 20

// switchRoute moves the route to the jack or back to the speaker; false
// when the mixer would not open.
func (o *Output) switchRoute(jack bool) bool {
	o.pathMu.Lock()
	defer o.pathMu.Unlock()
	if !o.routed || o.onJack.Load() == jack {
		return true
	}
	m, err := alsactl.Open(dotCard)
	if err != nil {
		o.Log.Warn("jack: speaker mixer", "err", err)
		return false
	}
	defer m.Close()
	if jack {
		o.Log.Info("jack: plugged in, playing through it (the speaker off)")
	} else {
		o.Log.Info("jack: unplugged, back to the speaker")
	}
	o.dotSwitch(m, jack)
	o.Log.Info("speaker path up", "output", o.routeName(), "controls", readBack(m,
		"Ext_Speaker_Amp_Switch", "Right Channel Only", "Audio_DacMux_Setting", "Ignore Ramp Up",
		"HP Driver Gain Volume"))
	return true
}

// readBack is a few controls' current values, for the log.
func readBack(m ctlReader, names ...string) string {
	s := ""
	for _, n := range names {
		c, err := m.Find(n)
		if err != nil {
			continue
		}
		var v string
		switch c.Type {
		case alsactl.TypeEnumerated, alsactl.TypeBoolean:
			if e, err := m.GetEnum(n); err == nil {
				v = e
			}
		default:
			if x, err := m.GetInt(n); err == nil {
				v = fmt.Sprint(x)
			}
		}
		if v != "" {
			if s != "" {
				s += " "
			}
			s += fmt.Sprintf("%s=%s", n, v)
		}
	}
	return s
}

type ctlReader interface {
	Find(name string) (alsactl.Control, error)
	GetEnum(name string) (string, error)
	GetInt(name string) (int64, error)
}

// speakerCurve is the vendor's speaker volume curve, direct from the device
// (EchoLocal paths.go): the attenuation in dB at each of the 31 steps of
// Android's STREAM_MUSIC volume.
var speakerCurve = [31]float64{
	-90, -33, -30, -26, -25, -23, -21, -19, -17, -16,
	-14, -13, -12, -10, -9, -8, -7, -5, -5, -4,
	-4, -4, -4, -3, -3, -3, -3, -3, -2, -1, 0,
}

// jackCurve is the vendor's headphone curve, the jack's (EchoLocal
// paths_dot.go): lower than the speaker's through the middle (-19 dB at
// half against -8), since the jack's driver gain is 5 dB higher and what
// listens is a dock or headphones.
var jackCurve = [31]float64{
	-100, -39, -38, -36, -34, -33, -31, -29, -27, -26,
	-25, -24, -23, -21, -20, -19, -18, -17, -15, -14,
	-13, -12, -11, -9, -8, -7, -6, -4, -3, -2, 0,
}

// speakerGain maps the master volume (0-1) onto the vendor's speaker curve:
// the volume is a position between two steps, the gain their interpolated dB.
func speakerGain(v float32) float32 { return curveGain(&speakerCurve, v) }

// jackGain is speakerGain on the jack's curve.
func jackGain(v float32) float32 { return curveGain(&jackCurve, v) }

func curveGain(c *[31]float64, v float32) float32 {
	if v <= 0 {
		return 0
	}
	at := math.Min(float64(v), 1) * float64(len(c)-1)
	lo := min(int(at), len(c)-2)
	db := c[lo] + (c[lo+1]-c[lo])*(at-float64(lo))
	if db <= c[0] {
		return 0
	}
	return float32(math.Pow(10, db/20))
}

// encodeMono16 clips the stereo mix, averages it to mono (one speaker, the
// right channel), and writes it as S16_LE stereo; what follows the speaker
// (tap, echo reference, loopback) gets the same mono frame.
func encodeMono16(mix []float32, out, lb []byte) bool {
	sound := false
	for i := 0; i+1 < len(mix); i += 2 {
		l, r := clip(mix[i]), clip(mix[i+1])
		if l > ampSilent || l < -ampSilent || r > ampSilent || r < -ampSilent {
			sound = true
		}
		m := (l + r) / 2
		mix[i], mix[i+1] = m, m
		u := uint16(int16(float64(m) * 32767))
		binary.LittleEndian.PutUint16(out[i*2:], u)
		binary.LittleEndian.PutUint16(out[i*2+2:], u)
		f := math.Float32bits(m)
		binary.LittleEndian.PutUint32(lb[i*4:], f)
		binary.LittleEndian.PutUint32(lb[i*4+4:], f)
	}
	return sound
}

// ChannelTest is the line out's left/right test: one beep on the left only,
// a pause, then two beeps on the right only. Hearing one beep in Stereo means
// the speaker on the jack takes the left channel alone; in Mono (both sides
// mixed into each) the same speaker plays all three.
func ChannelTest() []float32 {
	const db = -12
	beep := [2]float64{880, 300}
	gap := [2]float64{0, 200}
	left := Tone(db, beep)
	pause := make([]float32, Rate*Channels) // 1 s
	right := Tone(db, beep, gap, beep)
	for i := 0; i+1 < len(left); i += 2 {
		left[i+1] = 0
	}
	for i := 0; i+1 < len(right); i += 2 {
		right[i] = 0
	}
	out := append(left, pause...)
	return append(out, right...)
}

// encodeStereo16 clips the stereo mix and writes it as S16_LE as it is: the
// jack carries both channels.
func encodeStereo16(mix []float32, out, lb []byte) bool {
	sound := false
	for i, s := range mix {
		s = clip(s)
		if s > ampSilent || s < -ampSilent {
			sound = true
		}
		mix[i] = s
		binary.LittleEndian.PutUint16(out[i*2:], uint16(int16(float64(s)*32767)))
		binary.LittleEndian.PutUint32(lb[i*4:], math.Float32bits(s))
	}
	return sound
}

func clip(s float32) float32 {
	if s > 1 {
		return 1
	}
	if s < -1 {
		return -1
	}
	return s
}
