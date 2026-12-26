package localmic

import (
	"context"
	"encoding/binary"
	"fmt"
	"log/slog"
	"math"

	"github.com/yobert/alsa"

	"lenovo-satellite/internal/alsactl"
	"lenovo-satellite/internal/output"
)

// The Echo Dot 3's microphones (Mic.TDM): four of them on two TI
// TLV320ADC3101s (ADC_A and ADC_B; the card lists ADC_C and ADC_D too,
// left alone), on TDM into the SoC's capture: hw:0,1 (TDM_Capture), 16 kHz,
// S32_LE, 4 channels, each sample the converter's 24 bits left-aligned in
// the 32 (the low byte is always 0). Which physical microphone each channel
// is is unknown, so the four are treated alike: averaged into the mono
// block, as the Dot 2's seven are (array.go), and from there the same
// chain (the helper, the gain, the wake word).
//
// Nothing here cancels echo: the playback reference is not in this stream.
// It is a second capture device (hw:0,7, DL1_AWB_Record) that is not
// clockd's yet, so the speaker mix is not hooked (no SetReference)
// and the null never runs; a helper that is set (apmd, --no-aec) runs for
// noise suppression only.
//
//   - Without the mixer writes (tdmRoute) the stream runs and every sample
//     is zero: the AIF's transmit side and the AFE's input are not pointed
//     at the microphones, and the converters are not where they need to be.
//     They are written before every open, each control the other way first
//     (arrayroute.go: the driver skips a write that changes nothing, and a
//     converter that went through a reset keeps its reset state).
//   - The first read asks for the whole buffer (yalsa's start threshold),
//     and an overrun is recovered on the open device (output.RecoverPCM),
//     as on the Dot 2's array. techo5's 30 ms rings overran at start and
//     after a reply, so the ring is 8 x 20 ms.
//   - /proc/idme/miccal.0-6 exist on the Dot 3 too. The first four are
//     read with ReadMicCal's rules and logged, not applied: the
//     channel-to-mic mapping is unknown, so which microphone a value
//     belongs to is not known either.
//
// The hardware facts are techo5's (echod internal/hardware/mic/
// device_donut.go and gain.go, MIT), read on the unit 2026-12-13; the code
// is clockd's own.
const (
	tdmDevice  = 1
	tdmChannel = 4
	tdmMics    = 4

	tdmPeriod  = 320 // 20 ms
	tdmPeriods = 8   // 160 ms of ring
	tdmBuffer  = tdmPeriod * tdmPeriods

	// TDMSampleBytes: S32_LE, four bytes a sample; TDMFrameBytes a frame.
	TDMSampleBytes = 4
	TDMFrameBytes  = tdmChannel * TDMSampleBytes

	// tdmPreGainDB lifts the microphones before they become 16 bit, as the
	// Dot 2's arrayPreGainDB does (the 24-bit truncation alone would be 20
	// dB under the room floor). A first guess, the Dot 2's, so the chain
	// after it (arrayHelper: +12 dB, or apmd with +12 dB into it) starts
	// where it is tuned for that board; the first run on the device tunes
	// it.
	tdmPreGainDB = 6.0
)

const (
	// tdmPGA is the converters' analog gain in half-dB steps (0..80): 40 =
	// +20 dB, the vendor's default. tdmDigital is the converters' digital
	// volume (0..104) and tdmFine the fine volume (0..4): the values
	// techo5's echod left on the unit's card (read 2026-12-13). A halo
	// base has no echod, so clockd writes them.
	tdmPGA     = 40
	tdmDigital = 88
	tdmFine    = 4
)

// tdmADCs are the two converters the four microphones arrive on.
var tdmADCs = []string{"A", "B"}

// tdmCtl is one control of the route: its name and the value it needs. An
// enumerated control's value is the item (its index); it is written by the
// item's name, the only way alsactl writes one.
type tdmCtl struct {
	name string
	v    int64
	enum bool
}

// tdmRoute is every control and the value it needs, in the order they are
// written: the AIF's transmit side from the analog microphones ("Analog
// MIC", item 0) and the AFE's input from the internal converters ("INT
// ADC", item 0); then each converter's two differential inputs connected
// (their input attenuation off, both channels unmuted); then each
// converter's gains.
func tdmRoute() []tdmCtl {
	out := []tdmCtl{
		{"AIF TX Mux", 0, true},
		{"AIN Mux", 0, true},
	}
	for _, a := range tdmADCs {
		out = append(out,
			tdmCtl{fmt.Sprintf("ADC_%s DIF1_L Input Gain", a), 0, false},
			tdmCtl{fmt.Sprintf("ADC_%s DIF1_R Input Gain", a), 0, false},
			tdmCtl{fmt.Sprintf("ADC_%[1]s Left Ip Select ADC_%[1]s DIF1_L switch", a), 1, false},
			tdmCtl{fmt.Sprintf("ADC_%[1]s Right Ip Select ADC_%[1]s DIF1_R switch", a), 1, false},
			tdmCtl{fmt.Sprintf("ADC_%s Left Mute", a), 0, false},
			tdmCtl{fmt.Sprintf("ADC_%s Right Mute", a), 0, false},
		)
	}
	for _, a := range tdmADCs {
		out = append(out,
			tdmCtl{fmt.Sprintf("ADC_%s MICPGA Volume Ctrl", a), tdmPGA, false},
			tdmCtl{fmt.Sprintf("ADC_%s Digital Volume Control", a), tdmDigital, false},
			tdmCtl{fmt.Sprintf("ADC_%s Left Fine Volume", a), tdmFine, false},
			tdmCtl{fmt.Sprintf("ADC_%s Right Fine Volume", a), tdmFine, false},
		)
	}
	return out
}

// tdmSetter is the part of *alsactl.Mixer routeTDM needs (a test records):
// the integers and switches through SetInt, the two enumerated controls
// through their item's name (SetEnum), looked up with Find.
type tdmSetter interface {
	intSetter
	Find(name string) (alsactl.Control, error)
	SetEnum(name, item string) error
}

// routeTDM writes tdmRoute in order, each control the other way first: the
// driver keeps what it last wrote and skips a write that changes nothing, so
// a converter that went through a reset would otherwise stay where the reset
// left it (techo5 saw that on a unit). An integer is written one step away
// first, a switch in its other state, an enumerated control at item 1. A
// control that is missing or refuses goes to warn, once, and the rest are
// still written.
func routeTDM(m tdmSetter, warn func(name string, err error)) {
	for _, c := range tdmRoute() {
		if c.enum {
			ctl, err := m.Find(c.name)
			if err != nil {
				warn(c.name, err)
				continue
			}
			if c.v >= int64(len(ctl.Items)) {
				warn(c.name, fmt.Errorf("item %d, it has %d", c.v, len(ctl.Items)))
				continue
			}
			if other := 1 - c.v; other >= 0 && other < int64(len(ctl.Items)) {
				_ = m.SetEnum(c.name, ctl.Items[other])
			}
			if err := m.SetEnum(c.name, ctl.Items[c.v]); err != nil {
				warn(c.name, err)
			}
			continue
		}
		other := 1 - c.v
		if c.v > 1 {
			other = c.v - 1
		}
		_ = m.SetInt(c.name, other)
		if err := m.SetInt(c.name, c.v); err != nil {
			warn(c.name, err)
		}
	}
}

// RouteTDM connects the Echo Dot 3's microphones to its capture (card 0's
// mixer), before every open of the device: without it the stream runs and
// every sample is zero. A control that is missing or refuses is logged and
// the rest are written; the stream then runs, maybe deaf, and the log says
// why.
func RouteTDM(log *slog.Logger) {
	m, err := alsactl.Open(arrayCard)
	if err != nil {
		log.Warn("microphone routing: the mixer", "err", err)
		return
	}
	defer m.Close()
	failed := 0
	routeTDM(m, func(name string, err error) {
		failed++
		log.Warn("microphone routing", "control", name, "err", err)
	})
	log.Info("microphones routed", "adcs", len(tdmADCs), "pga_db", tdmPGA/2, "failed", failed)
}

// OpenTDM opens the Echo Dot 3's capture device (Mic.TDM): hw:0,1 as 4
// channels S32_LE at 16 kHz, period tdmPeriod in a tdmBuffer ring, and
// nothing else. The cards stay open for the device; alsa.CloseCards closes
// them.
func OpenTDM() (*alsa.Device, []*alsa.Card, error) {
	cards, err := alsa.OpenCards()
	if err != nil {
		return nil, nil, err
	}
	fail := func(err error) (*alsa.Device, []*alsa.Card, error) {
		alsa.CloseCards(cards)
		return nil, nil, err
	}
	for _, c := range cards {
		if c.Number != 0 {
			continue
		}
		ds, _ := c.Devices()
		for _, d := range ds {
			if d.Number != tdmDevice || !d.Record {
				continue
			}
			if err := d.Open(); err != nil {
				return fail(fmt.Errorf("open hw:0,%d: %w", tdmDevice, err))
			}
			steps := []func() error{
				func() error { _, err := d.NegotiateChannels(tdmChannel); return err },
				func() error { _, err := d.NegotiateRate(Rate); return err },
				func() error { _, err := d.NegotiateFormat(alsa.S32_LE); return err },
				func() error { _, err := d.NegotiatePeriodSize(tdmPeriod); return err },
				func() error { _, err := d.NegotiateBufferSize(tdmBuffer); return err },
				d.Prepare,
			}
			for _, s := range steps {
				if err := s(); err != nil {
					d.Close()
					return fail(fmt.Errorf("hw:0,%d: %w", tdmDevice, err))
				}
			}
			// 16 bytes a frame proves 4 channels of 4 bytes, and nothing else
			if got := d.BytesPerFrame(); got != TDMFrameBytes {
				d.Close()
				return fail(fmt.Errorf("hw:0,%d: %d bytes a frame, want S32_LE x %d (%d)", tdmDevice, got, tdmChannel, TDMFrameBytes))
			}
			return d, cards, nil
		}
	}
	return fail(fmt.Errorf("hw:0,%d capture not found", tdmDevice))
}

// openTDM is OpenTDM as Run and captureLoop call it; a variable for the
// tests (no machine here has the Dot 3's card).
var openTDM = OpenTDM

// captureTDM reads the four channels and queues hop blocks (tdmPending): as
// captureArray, with the stream's start threshold on the first read and the
// overrun recovered on the open device.
func (m *Mic) captureTDM(ctx context.Context, dev *alsa.Device, blocks chan<- block, log *slog.Logger) error {
	// every read goes through output's transfer (the library's Read lets a
	// collection free its request under the blocking ioctl)
	pcm, err := output.PCMFile(dev)
	if err != nil {
		return fmt.Errorf("capture: %w", err)
	}
	// the first read asks for the whole buffer: the start threshold
	first := make([]byte, tdmBuffer*TDMFrameBytes)
	buf := make([]byte, tdmPeriod*TDMFrameBytes)
	var p tdmPending
	b := first
	for ctx.Err() == nil {
		if err := output.ReadFrames(pcm, b, len(b)/TDMFrameBytes, TDMFrameBytes); err != nil {
			if ctx.Err() != nil {
				return fmt.Errorf("capture: %w", err)
			}
			// by the stream's state: an overrun is recovered on the open
			// PCM (what follows keeps its state), and the prepared stream
			// starts on a read of the whole buffer again; a running stream
			// was not overrun (the read was interrupted); anything else ends
			// here: captureLoop reopens the device
			state, availMax := output.PCMStatus(dev)
			switch state {
			case "XRUN", "SUSPENDED":
				n := m.xruns.Add(1)
				log.Info("microphones: overrun, recovering on the open device", "xruns", n, "err", err, "state", state, "avail_max", availMax)
				if rerr := output.RecoverPCM(dev); rerr != nil {
					log.Warn("microphones: prepare failed, reopening the device", "xruns", n, "err", rerr)
					return fmt.Errorf("capture: %w", err)
				}
				b = first
			case "PREPARED": // never started: the first read was interrupted
				b = first
			case "RUNNING":
				log.Debug("microphones: a read was interrupted, not an overrun", "err", err)
			default:
				return fmt.Errorf("capture: %w", err)
			}
			continue
		}
		p.send(b, m.hop, blocks, log)
		b = buf
	}
	return nil
}

// tdmPending is the TDM capture's state between reads: a DC blocker per
// microphone and the samples that are not a whole block yet.
type tdmPending struct {
	dc   [tdmMics]dcBlocker
	pend []int16
}

// send decodes the frames in b and queues every whole hop block: mono, left
// and right the same average, ref zeros (a slice, not nil: the chain takes
// the block's reference and does not ask the speaker queue). A chain that is
// behind loses a block, logged.
func (p *tdmPending) send(b []byte, hop int, blocks chan<- block, log *slog.Logger) {
	k := tdmGain()
	for i := 0; i+TDMFrameBytes <= len(b); i += TDMFrameBytes {
		p.pend = append(p.pend, tdmFrame(b[i:i+TDMFrameBytes], &p.dc, k))
	}
	for len(p.pend) >= hop {
		blk := block{
			mono: make([]int16, hop), left: make([]int16, hop),
			right: make([]int16, hop), ref: make([]int16, hop),
		}
		copy(blk.mono, p.pend)
		copy(blk.left, p.pend)
		copy(blk.right, p.pend)
		p.pend = p.pend[hop:]
		select {
		case blocks <- blk:
		default:
			log.Warn("local mic: the chain behind, dropping a block")
		}
	}
}

// tdmGain is the 24 -> 16 bit scale with the pre-gain.
func tdmGain() float64 { return math.Pow(10, tdmPreGainDB/20) / (1 << 8) }

// tdmFrame decodes one four-channel frame: each channel's 24-bit sample
// (the top of the 32) DC-blocked per microphone, averaged, 16 bit.
func tdmFrame(b []byte, dc *[tdmMics]dcBlocker, k float64) int16 {
	var sum float64
	for mic := 0; mic < tdmMics; mic++ {
		sum += dc[mic].step(float64(s24in32(b[mic*TDMSampleBytes:])))
	}
	return clip16(sum * k / tdmMics)
}

// s24in32 decodes one S32_LE sample that holds a 24-bit value left-aligned
// (the low byte is always 0): the top 24 bits, signed.
func s24in32(b []byte) int32 { return int32(binary.LittleEndian.Uint32(b)) >> 8 }
