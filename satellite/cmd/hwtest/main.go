// hwtest: minimal static ALSA probe for the Lenovo Smart Clock.
//
//	hwtest list
//	hwtest rec   <card> <dev> <channels> <rate> <seconds> <out.wav> [S16_LE|S32_LE]
//	hwtest tone  <card> <dev> <freq> <dBFS> <seconds>
//	hwtest probe <card> <dev> play|rec
//
// rec records S32_LE (as it always did) or S16_LE, with a WAV header to
// match, and prints each channel's level. probe asks the device for common
// rates, formats, channel counts, period and buffer sizes one at a time,
// each on a freshly opened device that is closed again without the stream
// ever being prepared or started, and prints which are accepted: what a
// board's hardware says to clockd's parameters, read off the clock rather
// than guessed.
package main

import (
	"encoding/binary"
	"fmt"
	"math"
	"os"
	"runtime"
	"strconv"
	"strings"

	"github.com/yobert/alsa"
)

func die(f string, a ...any) { fmt.Fprintf(os.Stderr, f+"\n", a); os.Exit(1) }

func atoi(s string) int {
	v, err := strconv.Atoi(s)
	if err != nil {
		die("bad number %q", s)
	}
	return v
}

func find(card, dev int, play bool) (*alsa.Device, []*alsa.Card) {
	cards, err := alsa.OpenCards()
	if err != nil {
		die("open cards: %v", err)
	}
	for _, c := range cards {
		if c.Number != card {
			continue
		}
		devs, err := c.Devices()
		if err != nil {
			die("devices: %v", err)
		}
		for _, d := range devs {
			if d.Type == alsa.PCM && d.Number == dev && d.Play == play && d.Record == !play {
				return d, cards
			}
		}
	}
	die("hw:%d,%d (play=%v) not found", card, dev, play)
	return nil, nil
}

func setup(d *alsa.Device, ch, rate int, fmts ...alsa.FormatType) alsa.FormatType {
	if err := d.Open(); err != nil {
		die("open %s: %v", d.Path, err)
	}
	if _, err := d.NegotiateChannels(ch); err != nil {
		die("channels: %v", err)
	}
	if _, err := d.NegotiateRate(rate); err != nil {
		die("rate: %v", err)
	}
	f, err := d.NegotiateFormat(fmts...)
	if err != nil {
		die("format: %v", err)
	}
	cands := []int{256, 512, 1024, 128, 2048}
	if e := os.Getenv("PERIOD"); e != "" {
		cands = []int{atoi(e)}
	}
	p, err := d.NegotiatePeriodSize(cands...)
	if err != nil {
		die("period: %v", err)
	}
	b, err := d.NegotiateBufferSize(p*4, p*8, p*2)
	if err != nil {
		die("buffer: %v", err)
	}
	if err := d.Prepare(); err != nil {
		die("prepare: %v", err)
	}
	// yobert/alsa sets start_threshold = buffer size; a capture read must
	// request >= that many frames or the stream never starts (EIO after timeout).
	periodFrames = b
	fmt.Printf("negotiated %s: ch=%d rate=%d fmt=%v period=%d buffer=%d\n", d.Path, ch, rate, f, p, b)
	return f
}

var periodFrames int

// sampleBytes is a format's bytes a sample; rec writes S16_LE and S32_LE.
func sampleBytes(f alsa.FormatType) int {
	switch f {
	case alsa.S16_LE:
		return 2
	case alsa.S32_LE:
		return 4
	}
	die("format %v: rec writes S16_LE or S32_LE", f)
	return 0
}

// recFormat is rec's format argument: S32_LE as it always recorded, or the
// name given.
func recFormat(args []string) alsa.FormatType {
	if len(args) == 0 {
		return alsa.S32_LE
	}
	switch strings.ToUpper(args[0]) {
	case "S16_LE":
		return alsa.S16_LE
	case "S32_LE":
		return alsa.S32_LE
	}
	die("format %q: S16_LE or S32_LE", args[0])
	return 0
}

func main() {
	if len(os.Args) < 2 {
		die("usage: hwtest list | rec card dev ch rate sec out.wav [S16_LE|S32_LE] | tone card dev freq dBFS sec | probe card dev play|rec")
	}
	fmt.Printf("hwtest %s/%s\n", runtime.GOOS, runtime.GOARCH)
	switch os.Args[1] {
	case "list":
		cards, err := alsa.OpenCards()
		if err != nil {
			die("%v", err)
		}
		for _, c := range cards {
			devs, _ := c.Devices()
			for _, d := range devs {
				fmt.Printf("card %d dev %d play=%v rec=%v %s (%s)\n", c.Number, d.Number, d.Play, d.Record, d.Title, d.Path)
			}
		}
	case "rec":
		if len(os.Args) < 8 || len(os.Args) > 9 {
			die("usage: hwtest rec card dev ch rate sec out.wav [S16_LE|S32_LE]")
		}
		card, dev, ch, rate, sec := atoi(os.Args[2]), atoi(os.Args[3]), atoi(os.Args[4]), atoi(os.Args[5]), atoi(os.Args[6])
		format := recFormat(os.Args[8:])
		width := sampleBytes(format)
		d, cards := find(card, dev, false)
		defer alsa.CloseCards(cards)
		setup(d, ch, rate, format)
		if got := d.BytesPerFrame(); got != ch*width {
			die("%d bytes a frame, want %d (%d ch of %v)", got, ch*width, ch, format)
		}
		period := periodFrames
		buf := make([]byte, period*ch*width)
		var data []byte
		for got := 0; got < sec*rate; got += period {
			if err := d.Read(buf); err != nil {
				die("read: %v", err)
			}
			data = append(data, buf...)
		}
		d.Close()
		// per-channel RMS (skip first 0.5 s of filter settle)
		n := len(data) / width / ch
		sample := sampleReader(data, width)
		full := math.Pow(2, float64(8*width-1))
		for c := 0; c < ch; c++ {
			var sum, mean float64
			cnt := 0
			for i := rate / 2; i < n; i++ {
				mean += sample(i*ch + c)
				cnt++
			}
			mean /= float64(cnt)
			for i := rate / 2; i < n; i++ {
				v := sample(i*ch+c) - mean
				sum += v * v
			}
			rms := math.Sqrt(sum/float64(cnt)) / full
			fmt.Printf("ch%d rms %.1f dBFS\n", c, 20*math.Log10(rms+1e-12))
		}
		writeWav(os.Args[7], data, ch, rate, width)
		fmt.Printf("wrote %s (%d frames, %v)\n", os.Args[7], n, format)
	case "tone":
		card, dev, freq, db, sec := atoi(os.Args[2]), atoi(os.Args[3]), atoi(os.Args[4]), atoi(os.Args[5]), atoi(os.Args[6])
		if db > -6 {
			die("refusing amplitude above -6 dBFS")
		}
		d, cards := find(card, dev, true)
		defer alsa.CloseCards(cards)
		f := setup(d, 2, 48000, alsa.S32_LE, alsa.S16_LE)
		amp := math.Pow(10, float64(db)/20)
		period := periodFrames
		bpf := d.BytesPerFrame()
		buf := make([]byte, period*bpf)
		t := 0
		for t < sec*48000 {
			for j := 0; j < period; j++ {
				s := amp * math.Sin(2*math.Pi*float64(freq)*float64(t)/48000)
				t++
				for c := 0; c < 2; c++ {
					off := j*bpf + c*bpf/2
					if f == alsa.S32_LE {
						binary.LittleEndian.PutUint32(buf[off:], uint32(int32(s*2147483647)))
					} else {
						binary.LittleEndian.PutUint16(buf[off:], uint16(int16(s*32767)))
					}
				}
			}
			if err := d.Write(buf, period); err != nil {
				die("write: %v", err)
			}
		}
		d.Close()
		fmt.Printf("played %d Hz at %d dBFS for %d s (format %v)\n", freq, db, sec, f)
	case "probe":
		if len(os.Args) != 5 || (os.Args[4] != "play" && os.Args[4] != "rec") {
			die("usage: hwtest probe card dev play|rec")
		}
		probe(atoi(os.Args[2]), atoi(os.Args[3]), os.Args[4] == "play")
	default:
		die("unknown command")
	}
}

// sampleReader reads sample i of interleaved data of width bytes a sample,
// little-endian signed, as a float.
func sampleReader(data []byte, width int) func(i int) float64 {
	switch width {
	case 2:
		return func(i int) float64 { return float64(int16(binary.LittleEndian.Uint16(data[i*2:]))) }
	default:
		return func(i int) float64 { return float64(int32(binary.LittleEndian.Uint32(data[i*4:]))) }
	}
}

// writeWav writes data as a PCM WAV file: ch channels, rate, width bytes a
// sample, little-endian.
func writeWav(path string, data []byte, ch, rate, width int) {
	f, err := os.Create(path)
	if err != nil {
		die("%v", err)
	}
	defer f.Close()
	f.Write(wavHeader(len(data), ch, rate, width))
	f.Write(data)
}

// wavHeader is the 44-byte header of a PCM WAV file: ch channels, rate,
// width bytes a sample, little-endian.
func wavHeader(n int, ch, rate, width int) []byte {
	h := make([]byte, 44)
	copy(h[0:], "RIFF")
	binary.LittleEndian.PutUint32(h[4:], uint32(36+n))
	copy(h[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(h[16:], 16)
	binary.LittleEndian.PutUint16(h[20:], 1) // PCM
	binary.LittleEndian.PutUint16(h[22:], uint16(ch))
	binary.LittleEndian.PutUint32(h[24:], uint32(rate))
	binary.LittleEndian.PutUint32(h[28:], uint32(rate*ch*width))
	binary.LittleEndian.PutUint16(h[32:], uint16(ch*width))
	binary.LittleEndian.PutUint16(h[34:], uint16(8*width))
	copy(h[36:], "data")
	binary.LittleEndian.PutUint32(h[40:], uint32(n))
	return h
}

// The candidates probe asks the device for, one at a time: the common rates
// (clockd's first), the formats the library can name, the channel counts of
// a clock or a Dot.
var (
	probeRates    = []int{48000, 16000, 44100, 8000, 11025, 22050, 24000, 32000, 88200, 96000, 176400, 192000}
	probeFormats  = []alsa.FormatType{alsa.S32_LE, alsa.S16_LE, alsa.S24_LE, alsa.U16_LE, alsa.S8, alsa.U8, alsa.FLOAT_LE, alsa.S16_BE, alsa.S24_BE, alsa.S32_BE}
	probeChannels = []int{1, 2, 3, 4, 5, 6, 7, 8}
	probePeriods  = []int{64, 128, 160, 256, 320, 480, 512, 1024, 2048, 4096}
)

// probe asks the device for each candidate on a freshly opened device,
// closes it, and prints what was accepted. The stream is never prepared or
// started: nothing is played or recorded, and the device is as it was.
// Periods and buffers are asked with the first accepted channels, rate and
// format fixed, as clockd opens a device; the buffers as multiples of the
// first accepted period.
func probe(card, dev int, play bool) {
	d, cards := find(card, dev, play)
	defer alsa.CloseCards(cards)
	kind := "capture"
	if play {
		kind = "playback"
	}
	fmt.Printf("probe %s (%s): each on a fresh open, the stream never started\n", d.Path, kind)
	try := func(what string, ask func() error) bool {
		if err := d.Open(); err != nil {
			die("open %s: %v (another program may hold it)", d.Path, err)
		}
		err := ask()
		d.Close()
		if err != nil {
			fmt.Printf("%-16s refused: %v\n", what, err)
			return false
		}
		fmt.Printf("%-16s ok\n", what)
		return true
	}
	var ch, rate int
	var format alsa.FormatType
	for _, c := range probeChannels {
		if ok := try(fmt.Sprintf("channels %d", c), func() error { _, err := d.NegotiateChannels(c); return err }); ok && ch == 0 {
			ch = c
		}
	}
	for _, r := range probeRates {
		if ok := try(fmt.Sprintf("rate %d", r), func() error { _, err := d.NegotiateRate(r); return err }); ok && rate == 0 {
			rate = r
		}
	}
	for _, f := range probeFormats {
		if ok := try("format "+f.String(), func() error { _, err := d.NegotiateFormat(f); return err }); ok && format == 0 {
			format = f
		}
	}
	if ch == 0 || rate == 0 || format == 0 {
		die("no channels, rate or format accepted: nothing to ask a period or a buffer size with")
	}
	base := func() error {
		if _, err := d.NegotiateChannels(ch); err != nil {
			return err
		}
		if _, err := d.NegotiateRate(rate); err != nil {
			return err
		}
		_, err := d.NegotiateFormat(format)
		return err
	}
	fmt.Printf("periods and buffers with %d ch, %d Hz, %v\n", ch, rate, format)
	period := 0
	for _, p := range probePeriods {
		if ok := try(fmt.Sprintf("period %d", p), func() error {
			if err := base(); err != nil {
				return err
			}
			_, err := d.NegotiatePeriodSize(p)
			return err
		}); ok && period == 0 {
			period = p
		}
	}
	if period == 0 {
		fmt.Println("no period size accepted: no buffer size asked")
		return
	}
	for _, mult := range []int{2, 4, 8, 16, 32} {
		b := period * mult
		try(fmt.Sprintf("buffer %d", b), func() error {
			if err := base(); err != nil {
				return err
			}
			if _, err := d.NegotiatePeriodSize(period); err != nil {
				return err
			}
			_, err := d.NegotiateBufferSize(b)
			return err
		})
	}
}
