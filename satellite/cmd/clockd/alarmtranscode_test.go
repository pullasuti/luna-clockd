package main

import (
	"bytes"
	"encoding/binary"
	"errors"
	"io"
	"math"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/mewkiz/flac"

	"lenovo-satellite/internal/output"
)

// wavTone: secs of a hz tone, 16-bit stereo (the same in both channels) at
// rate, amplitude amp (0-1).
func wavTone(rate int, hz, secs, amp float64) []byte {
	frames := int(secs * float64(rate))
	b := make([]byte, 44+frames*4)
	copy(b, "RIFF")
	binary.LittleEndian.PutUint32(b[4:], uint32(36+frames*4))
	copy(b[8:], "WAVEfmt ")
	binary.LittleEndian.PutUint32(b[16:], 16)
	binary.LittleEndian.PutUint16(b[20:], 1)
	binary.LittleEndian.PutUint16(b[22:], 2)
	binary.LittleEndian.PutUint32(b[24:], uint32(rate))
	binary.LittleEndian.PutUint32(b[28:], uint32(rate*4))
	binary.LittleEndian.PutUint16(b[32:], 4)
	binary.LittleEndian.PutUint16(b[34:], 16)
	copy(b[36:], "data")
	binary.LittleEndian.PutUint32(b[40:], uint32(frames*4))
	for i := range frames {
		v := int16(amp * 32767 * math.Sin(2*math.Pi*hz*float64(i)/float64(rate)))
		binary.LittleEndian.PutUint16(b[44+4*i:], uint16(v))
		binary.LittleEndian.PutUint16(b[46+4*i:], uint16(v))
	}
	return b
}

// hbEdge is the half-band's start and end transient (its half length).
const hbEdge = 32

// transcode runs toFLAC24 over in and returns the FLAC file's bytes.
func transcode(t *testing.T, in []byte, limit time.Duration) (out []byte, cut bool, err error) {
	t.Helper()
	p := filepath.Join(t.TempDir(), "copy.flac")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	cut, err = toFLAC24(bytes.NewReader(in), f, limit)
	f.Close()
	if err != nil {
		return nil, cut, err
	}
	out, err = os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return out, cut, nil
}

// flacMono decodes a mono FLAC file (through the reference decoder, CRCs
// checked) and reports its STREAMINFO.
func flacMono(t *testing.T, b []byte) (*flac.Stream, []int32) {
	t.Helper()
	st, err := flac.New(bytes.NewReader(b))
	if err != nil {
		t.Fatal(err)
	}
	var x []int32
	for {
		fr, err := st.ParseNext()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("frame after %d samples: %v", len(x), err)
		}
		if fr.Channels.Count() != 1 {
			t.Fatalf("%d channels in a frame", fr.Channels.Count())
		}
		x = append(x, fr.Subframes[0].Samples...)
	}
	return st, x
}

// toneShare is the fraction of the power of x (at rate) that sits at hz.
func toneShare(x []int32, hz float64, rate int) float64 {
	var s1, s2, total float64
	k := 2 * math.Cos(2*math.Pi*hz/float64(rate))
	for _, v := range x {
		xv := float64(v)
		total += xv * xv
		s0 := xv + k*s1 - s2
		s2, s1 = s1, s0
	}
	p := s1*s1 + s2*s2 - k*s1*s2
	return p / (total * float64(len(x)) / 2)
}

func peak(x []int32) float64 {
	var p float64
	for _, v := range x {
		p = math.Max(p, math.Abs(float64(v)))
	}
	return p / 32768
}

// a 44.1 kHz stereo WAV becomes a mono 24 kHz FLAC: the tone survives at its
// level, the length is exact up to the limit, and the rest of the file is cut
func TestToFLAC24WAV(t *testing.T) {
	const amp = 0.5
	for _, rate := range []int{44100, 48000, 32000, 96000} {
		in := wavTone(rate, 440, 3, amp)
		out, cut, err := transcode(t, in, 5*time.Minute)
		if err != nil || cut {
			t.Fatalf("%d Hz: cut=%v err=%v", rate, cut, err)
		}
		st, x := flacMono(t, out)
		if st.Info.SampleRate != 24000 || st.Info.NChannels != 1 || st.Info.BitsPerSample != 16 {
			t.Errorf("%d Hz: STREAMINFO %+v", rate, st.Info)
		}
		if n := len(x); n < 72000-1 || n > 72000+1 || st.Info.NSamples != uint64(n) {
			t.Errorf("%d Hz: %d samples (%v), want 72000 within one; STREAMINFO says %d", rate, n, time.Duration(n)*time.Second/24000, st.Info.NSamples)
		}
		mid := x[24000:48000]
		if s := toneShare(mid, 440, 24000); s < 0.99 {
			t.Errorf("%d Hz: 440 Hz holds %.3f of the power", rate, s)
		}
		if p := peak(mid); math.Abs(p-amp) > 0.01 {
			t.Errorf("%d Hz: peak %.3f, want %.2f", rate, p, amp)
		}
		t.Logf("%d Hz: %d bytes for 3 s", rate, len(out))
	}
	// the limit: exactly 2 s of a 3 s file, and the cut is reported
	out, cut, err := transcode(t, wavTone(44100, 440, 3, amp), 2*time.Second)
	if err != nil || !cut {
		t.Fatalf("limit: cut=%v err=%v", cut, err)
	}
	st, x := flacMono(t, out)
	if len(x) != 48000 || st.Info.NSamples != 48000 {
		t.Errorf("limit: %d samples (STREAMINFO %d), want 48000", len(x), st.Info.NSamples)
	}
	if s := toneShare(x[24000:48000], 440, 24000); s < 0.99 {
		t.Errorf("limit: 440 Hz holds %.3f of the power", s)
	}
	// what sits above 12 kHz is gone: a 20 kHz tone leaves nothing where it
	// would fold (4 kHz). (At 44.1 kHz in, the player's own decoder images
	// some of it to 16 kHz first: inside the half-band's transition band, and
	// what the speaker plays today.)
	out, _, err = transcode(t, wavTone(48000, 20000, 1, amp), 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	_, x = flacMono(t, out)
	mid := x[2400 : len(x)-hbEdge] // past the filter's start and end transients
	if s := toneShare(mid, 4000, 24000); s > 0.001 {
		t.Errorf("a 20 kHz tone folded back: %.4f of the power at 4 kHz", s)
	}
	if p := peak(mid); p > 0.002 {
		t.Errorf("a 20 kHz tone leaves a peak of %.4f, want < 0.002 (-48 dB)", p)
	}
}

// FLAC in, FLAC out: the player's own decoder reads the file (any rate and
// depth it plays), the tone keeps its pitch, and a copy goes through again
// unchanged in pitch and level.
func TestToFLAC24FLAC(t *testing.T) {
	for _, name := range []string{"tone44s2.flac", "tone48m1.flac", "tone48s2_24.flac"} {
		in, err := os.ReadFile(filepath.Join("..", "..", "internal", "output", "testdata", name))
		if err != nil {
			t.Fatal(err)
		}
		out, cut, err := transcode(t, in, 5*time.Minute)
		if err != nil || cut {
			t.Fatalf("%s: cut=%v err=%v", name, cut, err)
		}
		st, x := flacMono(t, out)
		if st.Info.SampleRate != 24000 || st.Info.NChannels != 1 {
			t.Errorf("%s: STREAMINFO %+v", name, st.Info)
		}
		// the pitch: the original's strongest frequency (after the player's
		// decoder) and the copy's agree
		orig := decodeMono(t, in)
		if n := len(x); n < len(orig)/2-1 || n > len(orig)/2+1 {
			t.Errorf("%s: %d samples, want %d within one", name, n, len(orig)/2)
		}
		fo, fc := strongest(orig, 48000), strongest(x, 24000)
		if fo == 0 || math.Abs(fo-fc) > 20 {
			t.Errorf("%s: the tone moved from %.0f Hz to %.0f Hz", name, fo, fc)
		}
		// the level within 1 dB
		po, pc := peak(orig), peak(x)
		if math.Abs(20*math.Log10(pc/po)) > 1 {
			t.Errorf("%s: level %.3f -> %.3f", name, po, pc)
		}
		// again: the copy as a source
		again, cut, err := transcode(t, out, 5*time.Minute)
		if err != nil || cut {
			t.Fatalf("%s again: cut=%v err=%v", name, cut, err)
		}
		_, y := flacMono(t, again)
		if fa := strongest(y, 24000); math.Abs(fa-fc) > 20 {
			t.Errorf("%s: the copy's copy moved from %.0f Hz to %.0f Hz", name, fc, fa)
		}
		if pa := peak(y); math.Abs(20*math.Log10(pa/pc)) > 1 {
			t.Errorf("%s: the copy's copy has level %.3f, the copy %.3f", name, pa, pc)
		}
		t.Logf("%s: %d -> %d bytes", name, len(in), len(out))
	}
}

// decodeMono: a file through the player's decoder, mixed to mono.
func decodeMono(t *testing.T, in []byte) []int32 {
	t.Helper()
	b := output.NewBuffer(30)
	if err := output.Decode(bytes.NewReader(in), b); err != nil {
		t.Fatal(err)
	}
	var x []int32
	tmp := make([]float32, 9600)
	for {
		n, ok := b.Read(tmp)
		for i := 0; i+1 < n; i += 2 {
			x = append(x, int32((tmp[i]+tmp[i+1])/2*32768))
		}
		if !ok {
			break
		}
		if n == 0 {
			time.Sleep(time.Millisecond)
		}
	}
	return x
}

// strongest is the frequency (10 Hz steps, 100 Hz-10 kHz) holding most of x's power.
func strongest(x []int32, rate int) float64 {
	best, bw := 0.0, 0.0
	for f := 100.0; f <= 10000; f += 10 {
		w := toneShare(x, f, rate)
		if w > bw {
			best, bw = f, w
		}
	}
	return best
}

// no audio, a failing reader, a failing writer
func TestToFLAC24Errors(t *testing.T) {
	f, _ := os.Create(filepath.Join(t.TempDir(), "a.flac"))
	defer f.Close()
	for _, in := range [][]byte{{}, []byte("not audio at all, really not"), testWAV(0.01)[:30]} {
		f.Seek(0, io.SeekStart)
		if _, err := toFLAC24(bytes.NewReader(in), f, time.Minute); !errors.Is(err, errBadAudio) {
			t.Errorf("%q: err=%v, want errBadAudio", in, err)
		}
	}
	// a read error mid-file (the drive went): not the file's fault
	in := wavTone(44100, 440, 3, 0.5)
	r := &failingReader{r: bytes.NewReader(in), failAt: 200_000}
	f.Seek(0, io.SeekStart)
	_, err := toFLAC24(r, f, time.Minute)
	var perr *os.PathError
	if err == nil || errors.Is(err, errBadAudio) || !errors.As(err, &perr) {
		t.Errorf("a read error gave %v, want the PathError itself", err)
	}
	// the writer's ceiling comes through (errTooBig) and the file is not completed
	in = wavTone(44100, 440, 3, 0.5)
	f.Seek(0, io.SeekStart)
	_, err = toFLAC24(bytes.NewReader(in), &budgetWriter{w: f, max: 10_000}, time.Minute)
	if !errors.Is(err, errTooBig) {
		t.Errorf("a ceiling gave %v, want errTooBig", err)
	}
}

// failingReader fails (like a file on a drive that was pulled) after failAt bytes.
type failingReader struct {
	r      *bytes.Reader
	failAt int64
}

func (r *failingReader) Read(p []byte) (int, error) {
	if r.r.Len() <= int(r.failAt) {
		return 0, &os.PathError{Op: "read", Path: "/data/usb/a.wav", Err: syscall.EIO}
	}
	return r.r.Read(p)
}

// Timing of five-minute tracks through the copier on this PC (optional: a
// directory with five.flac, five.mp3 and five.wav from
//
//	ffmpeg -f lavfi -i "sine=frequency=440:sample_rate=44100:duration=300" -f lavfi -i "anoisesrc=color=pink:sample_rate=44100:duration=300" -filter_complex "[0]volume=0.2[a];[1]volume=0.05[b];[a][b]amix=inputs=2,pan=stereo|c0=c0|c1=c0" five.flac (and .wav, .mp3 with -b:a 320k)
//
// set ALARM_MUSIC_5MIN to it; otherwise skipped).
func TestToFLAC24Timing(t *testing.T) {
	dir := os.Getenv("ALARM_MUSIC_5MIN")
	if dir == "" {
		t.Skip("ALARM_MUSIC_5MIN not set")
	}
	p := filepath.Join(t.TempDir(), "copy.flac")
	for _, name := range []string{"five.flac", "five.wav"} {
		in, err := os.Open(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		for i := range 2 {
			f, _ := os.Create(p)
			start := time.Now()
			cut, err := toFLAC24(in, f, alarmCopyLen)
			f.Close()
			took := time.Since(start)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			st, _ := flacMono(t, mustRead(p))
			if i == 1 {
				t.Logf("%s -> mono 24 kHz FLAC: %v for 5 min of audio (%.1fx real time), %d bytes, cut=%v, %d samples", name, took, 300/took.Seconds(), len(mustRead(p)), cut, st.Info.NSamples)
			}
			in.Seek(0, io.SeekStart)
		}
		in.Close()
	}
	in, err := os.Open(filepath.Join(dir, "five.mp3"))
	if err == nil {
		defer in.Close()
		out := filepath.Join(t.TempDir(), "copy.mp3")
		f, _ := os.Create(out)
		start := time.Now()
		n, cut, err := output.CutMP3(f, in, alarmCopyLen)
		f.Close()
		if err != nil {
			t.Fatal(err)
		}
		t.Logf("five.mp3 -> cut copy: %v, %d bytes, cut=%v", time.Since(start), n, cut)
	}
}
