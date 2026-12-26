package localmic

import (
	"context"
	"fmt"
	"log/slog"
	"math"
	"os"
	"strconv"
	"strings"

	"github.com/yobert/alsa"

	"lenovo-satellite/internal/output"
)

// The Echo Dot 2's microphone array (Mic.Array): hw:0,24c (pcmC0D24c, four
// TLV320ADC3101s on MediaTek's capture ring) instead of the clock's PDM pair.
// Nothing of the clock's capture carries over:
//
//   - The device takes one configuration only: 16 kHz, 9 channels, S24_3LE
//     (three packed bytes a sample). Channels 0-5 are the ring microphones,
//     6 the centre one and 7/8 the playback loopback L/R: the digital stream
//     fed to the speaker, bit-exact, before the volume, in step with the
//     microphones (they lag it by a few dozen samples: the speaker).
//   - yobert/alsa cannot ask for S24_3LE: it is format 32 and the library's
//     mask helpers write the first 32 bits of the format mask only. So the
//     device is opened and everything but the format is negotiated; the
//     refine in Open() leaves the one format the device takes, and
//     BytesPerFrame (27) proves it afterwards.
//   - The first read must ask for the whole buffer (yalsa's start
//     threshold), or the stream never starts and fails with EIO after 10 s
//     on this kernel. Same as on the clock.
//   - The echo canceller is the two-input null with the loopback as its
//     second input (NullOn); after it apmd (the armv7 build) may run as the
//     helper, for noise suppression only (--no-aec; HelperGainDB sets its
//     input level), else no helper runs and blocks are plainHop. What the
//     null cancels is the average of the seven microphones, as techo5
//     measured (docs/microphones.md: one canceller on the average is as good
//     as seven, and the average beats the centre mic by 1-2.5 dB). Without
//     the null the plain average goes on.
//   - Per-mic calibration from /proc/idme/miccal.0-6 (idme), 16384 = 1.0.
//
// Channel map and the loopback's nature are techo5-dot's findings
// (docs/hardware.md, MIT) and EchoLocal's (internal/hardware/mic/array.go,
// MIT); the decoder is the obvious one.
const (
	dotDevice  = 24
	dotChannel = 9
	dotMics    = 7

	dotPeriod  = 320 // 20 ms, EchoLocal's
	dotPeriods = 8   // 160 ms of ring
	dotBuffer  = dotPeriod * dotPeriods

	// DotSampleBytes: S24_3LE, three bytes a sample; DotFrameBytes a frame.
	DotSampleBytes = 3
	DotFrameBytes  = dotChannel * DotSampleBytes

	// plainHop: blocks without a helper, the vendor capture's packet size.
	plainHop = 160

	// arrayPreGainDB lifts the microphones before they become 16 bit: the
	// room floor sits at -71..-74 dBFS in the top 16 bits (an LSB is -90
	// dBFS), so the truncation would be 20 dB under it; with +6 dB it is
	// 26 dB under. The loudest sound measured so far peaked at -30 dBFS.
	arrayPreGainDB = 6.0

	micCalDir  = "/proc/idme"
	micCalOne  = 16384 // the unit's midpoint: 16384 = 1.0 (Q14, unverified)
	micCalName = "miccal.%d"
)

// OpenArray opens the Echo Dot 2's capture device (Mic.Array): hw:0,24c as
// 9 channels S24_3LE at 16 kHz, period dotPeriod in a dotBuffer ring. The
// cards stay open for the device; alsa.CloseCards closes them.
func OpenArray() (*alsa.Device, []*alsa.Card, error) { return openArray(dotPeriod, dotBuffer) }

// openArray is OpenArray with the ring's sizes (the on-card test probes them).
func openArray(period, buffer int) (*alsa.Device, []*alsa.Card, error) {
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
			if d.Number != dotDevice || !d.Record {
				continue
			}
			if err := d.Open(); err != nil {
				return fail(fmt.Errorf("open hw:0,%d: %w", dotDevice, err))
			}
			// No NegotiateFormat: S24_3LE (format 32) is outside what the
			// library's mask helpers can write; Open()'s refine left the
			// only format the device takes.
			steps := []func() error{
				func() error { _, err := d.NegotiateChannels(dotChannel); return err },
				func() error { _, err := d.NegotiateRate(Rate); return err },
				func() error { _, err := d.NegotiatePeriodSize(period); return err },
				func() error { _, err := d.NegotiateBufferSize(buffer); return err },
				d.Prepare,
			}
			for _, s := range steps {
				if err := s(); err != nil {
					d.Close()
					return fail(fmt.Errorf("hw:0,%d: %w", dotDevice, err))
				}
			}
			if got := d.BytesPerFrame(); got != DotFrameBytes {
				d.Close()
				return fail(fmt.Errorf("hw:0,%d: %d bytes a frame, want S24_3LE (%d)", dotDevice, got, DotFrameBytes))
			}
			return d, cards, nil
		}
	}
	return fail(fmt.Errorf("hw:0,%d capture not found", dotDevice))
}

// MicCal is the per-microphone calibration of one Echo Dot 2: a gain per
// mic (7); with the values seen (a 1.2 dB spread) the mix's level moves by
// a few tenths of a dB at most.
type MicCal [dotMics]float64

// ReadMicCal reads miccal.0-6 under dir (/proc/idme on the Dot, read-only;
// the tests use a temp directory). The unit is not known: the values sit
// around 16384 (Dot #1: 15421-17749, a 1.2 dB spread), so 16384 counts as
// 1.0; a file that is missing or no plausible gain (0, or beyond +-12 dB)
// leaves that microphone at 1.0 and is reported in the error.
func ReadMicCal(dir string) (MicCal, error) {
	var cal MicCal
	var firstErr error
	for i := range cal {
		cal[i] = 1
		b, err := os.ReadFile(fmt.Sprintf("%s/%s", dir, fmt.Sprintf(micCalName, i)))
		if err == nil {
			s, _, _ := strings.Cut(string(b), "\x00") // the file ends with a NUL
			s = strings.TrimSpace(s)
			v, perr := strconv.ParseFloat(s, 64)
			g := 0.0
			if perr == nil {
				g = v / micCalOne
			}
			switch {
			case g >= 0.25 && g <= 4: // +-12 dB: no capsule is that far off
				cal[i] = g
				continue
			case perr != nil:
				err = fmt.Errorf("%s: %q is no number", fmt.Sprintf(micCalName, i), s)
			default:
				err = fmt.Errorf("%s: %s is no gain (16384 = 1.0)", fmt.Sprintf(micCalName, i), s)
			}
		}
		if firstErr == nil {
			firstErr = fmt.Errorf("%s: %w", fmt.Sprintf(micCalName, i), err)
		}
	}
	return cal, firstErr
}

// String is the calibration as a log line: the gain per mic in dB.
func (c MicCal) String() string { return gainsDB(c[:]) }

// gainsDB is a per-mic gain as a log line, in dB (MicCal.String; the Dot 3's
// four, tdm.go).
func gainsDB(g []float64) string {
	var b strings.Builder
	for i, v := range g {
		if i > 0 {
			b.WriteByte(' ')
		}
		fmt.Fprintf(&b, "%+.1f", 20*math.Log10(v))
	}
	return b.String()
}

// captureArray reads the nine channels: the seven microphones, DC-blocked
// and with their calibration, averaged into the mono block (left carries the
// same average for the null), and the loopback as the block's reference.
func (m *Mic) captureArray(ctx context.Context, dev *alsa.Device, blocks chan<- block, log *slog.Logger) error {
	// every read goes through output's transfer (the library's Read lets a
	// collection free its request under the blocking ioctl)
	pcm, err := output.PCMFile(dev)
	if err != nil {
		return fmt.Errorf("capture: %w", err)
	}
	// the first read asks for the whole buffer: the start threshold
	first := make([]byte, dotBuffer*DotFrameBytes)
	buf := make([]byte, dotPeriod*DotFrameBytes)
	var pend, pendL, pendR, pendRef []int16
	var dc [dotMics]dcBlocker
	cal, k := m.cal, arrayGain()
	b := first
	for ctx.Err() == nil {
		if err := output.ReadFrames(pcm, b, len(b)/DotFrameBytes, DotFrameBytes); err != nil {
			if ctx.Err() != nil {
				return fmt.Errorf("capture: %w", err)
			}
			// by the stream's state: an overrun is recovered on the open
			// PCM (the canceller and what follows keep their state), and the
			// prepared stream starts on a read of the whole buffer again; a
			// running stream was not overrun (the read was interrupted);
			// anything else ends here: captureLoop reopens the device
			state, availMax := output.PCMStatus(dev)
			switch state {
			case "XRUN", "SUSPENDED":
				n := m.xruns.Add(1)
				log.Info("microphone array: overrun, recovering on the open device", "xruns", n, "err", err, "state", state, "avail_max", availMax)
				if rerr := output.RecoverPCM(dev); rerr != nil {
					log.Warn("microphone array: prepare failed, reopening the device", "xruns", n, "err", rerr)
					return fmt.Errorf("capture: %w", err)
				}
				b = first
			case "PREPARED": // never started: the first read was interrupted
				b = first
			case "RUNNING":
				log.Debug("microphone array: a read was interrupted, not an overrun", "err", err)
			default:
				return fmt.Errorf("capture: %w", err)
			}
			continue
		}
		for i := 0; i+DotFrameBytes <= len(b); i += DotFrameBytes {
			mono, ref := arrayFrame(b[i:i+DotFrameBytes], &dc, cal, k)
			pend, pendL, pendR, pendRef = append(pend, mono), append(pendL, mono), append(pendR, ref), append(pendRef, ref)
		}
		for len(pend) >= m.hop {
			blk := block{
				mono: make([]int16, m.hop), left: make([]int16, m.hop),
				right: make([]int16, m.hop), ref: make([]int16, m.hop),
			}
			copy(blk.mono, pend)
			copy(blk.left, pendL)
			copy(blk.right, pendR)
			copy(blk.ref, pendRef)
			pend, pendL, pendR, pendRef = pend[m.hop:], pendL[m.hop:], pendR[m.hop:], pendRef[m.hop:]
			select {
			case blocks <- blk:
			default:
				log.Warn("local mic: canceller behind, dropping a block")
			}
		}
		b = buf
	}
	return nil
}

// arrayGain is the 24 -> 16 bit scale with the pre-gain.
func arrayGain() float64 { return math.Pow(10, arrayPreGainDB/20) / (1 << 8) }

// arrayFrame decodes one nine-channel frame: the seven microphones
// DC-blocked and with their calibration, averaged (left is the same for the
// null), and the loopback (channels 7/8) as the reference, both 16 bit.
func arrayFrame(b []byte, dc *[dotMics]dcBlocker, cal MicCal, k float64) (mono, ref int16) {
	var sum float64
	for mic := 0; mic < dotMics; mic++ {
		sum += dc[mic].step(float64(s24(b[mic*DotSampleBytes:])) * cal[mic])
	}
	return clip16(sum * k / dotMics), loopback(b[dotMics*DotSampleBytes:])
}

// s24 decodes one S24_3LE sample (three bytes, little-endian) to int32.
func s24(b []byte) int32 {
	return int32(b[0]) | int32(b[1])<<8 | int32(int8(b[2]))<<16
}

// loopback is the reference: channels 7 and 8 averaged, the top 16 bits
// (rounded; the stream is the PCM's, so it reaches full scale).
func loopback(b []byte) int16 {
	l, r := s24(b), s24(b[DotSampleBytes:])
	return clip16(float64((l + r + 256) >> 9))
}

// dcBlocker is a one-pole DC blocker (~20 Hz), one per microphone: the
// codec's mid-code offset is a few hundred of the 24-bit counts.
type dcBlocker struct{ x, y float64 }

func (d *dcBlocker) step(v float64) float64 {
	const a = 0.992
	y := v - d.x + a*d.y
	d.x, d.y = v, y
	return y
}
