package output

import (
	"encoding/binary"
	"errors"
	"log/slog"
	"math"
	"os"
	"strconv"
	"testing"
	"time"

	"github.com/yobert/alsa"

	"lenovo-satellite/internal/alsactl"
	"lenovo-satellite/internal/board"
)

// The Lenovo clock plays exactly as before the Echo Dot 2's profile existed:
// the same device, format, period, buffer, amp gating and volume curve, and
// byte for byte the same S32_LE stream (the conversion the playback loop
// used to do inline is repeated here as the reference).
func TestLunaUnchanged(t *testing.T) {
	p := profileFor(board.Luna)
	if p.name != "hw:0,2" || p.device != 2 || p.format != alsa.S32_LE || p.sample != 4 ||
		p.period != 480 || p.buffer != 3840 || p.mono || !p.gate || p.setup != nil || p.keepOpen || p.jack != nil {
		t.Fatalf("clock profile: %+v", p)
	}
	// no jack: the speaker's curve and encode whatever onJack says
	o := New(nil)
	o.onJack.Store(true)
	if o.curve()(0.5) != 0.25 || o.OnJack() != true {
		t.Errorf("the clock left its curve for a jack it does not have")
	}
	if p.latency() != 80*time.Millisecond {
		t.Errorf("latency %v", p.latency())
	}
	if New(nil).prof.name != "hw:0,2" || Latency() != 80*time.Millisecond {
		t.Errorf("this machine is not a Dot: New/Latency take the clock's profile")
	}
	for i := 0; i <= 10; i++ {
		v := float32(i) / 10
		if p.curve(v) != v*v {
			t.Errorf("curve(%v) = %v", v, p.curve(v))
		}
	}

	mix := make([]float32, period*Channels)
	for i := range mix {
		// every kind of sample: silence, below the 16-bit floor, mid, full, clipped
		switch i % 10 {
		case 0:
			mix[i] = 0
		case 1:
			mix[i] = 1e-6
		case 2:
			mix[i] = -1e-6
		case 3:
			mix[i] = 0.5
		case 4:
			mix[i] = -0.5
		case 5:
			mix[i] = 1.5
		case 6:
			mix[i] = -1.5
		case 7:
			mix[i] = 1
		case 8:
			mix[i] = -1
		default:
			mix[i] = float32(math.Sin(float64(i))) * 0.9
		}
	}
	ref := append([]float32(nil), mix...)
	out, lb := make([]byte, period*Channels*4), make([]byte, period*Channels*4)
	sound := p.encode(mix, out, lb)

	// the old loop
	rout, rlb := make([]byte, len(out)), make([]byte, len(lb))
	rsound := false
	for i, s := range ref {
		if s > 1 {
			s = 1
		} else if s < -1 {
			s = -1
		}
		if s > ampSilent || s < -ampSilent {
			rsound = true
		}
		ref[i] = s
		binary.LittleEndian.PutUint32(rout[i*4:], uint32(int32(float64(s)*2147483647)))
		binary.LittleEndian.PutUint32(rlb[i*4:], math.Float32bits(s))
	}
	if !sound || !rsound {
		t.Errorf("sound %v (reference %v)", sound, rsound)
	}
	if string(out) != string(rout) || string(lb) != string(rlb) {
		t.Errorf("the clock's stream changed")
	}
	for i := range ref {
		if mix[i] != ref[i] {
			t.Fatalf("mix[%d] = %v, reference %v", i, mix[i], ref[i])
		}
	}
	// a quiet period is not sound
	for i := range mix {
		mix[i] = 1e-6
	}
	if p.encode(mix, out, lb) {
		t.Errorf("below the floor counts as sound")
	}
}

// The Dot's device: what hw:0,23 accepted on Dot #1 (docs/halo-m3.md,
// docs/halo-xrun.md): S16_LE stereo, a ring of at most four periods, now
// 2048 x 4 (170 ms) with the xrun recovered on the open PCM.
func TestBiscuitProfile(t *testing.T) {
	p := profileFor(board.Biscuit)
	if p.name != "hw:0,23" || p.device != 23 || p.format != alsa.S16_LE || p.sample != 2 ||
		p.period != 2048 || p.buffer != 8192 || !p.mono || p.gate || p.setup == nil || !p.keepOpen {
		t.Fatalf("Dot profile: %+v", p)
	}
	if p.buffer != 4*p.period {
		t.Errorf("the ring takes four periods, not %d", p.buffer/p.period)
	}
	// 170 ms: twice the 1024 x 4 ring that underran (85 ms)
	if p.latency() != 8192*time.Second/48000 {
		t.Errorf("latency %v", p.latency())
	}
	// both boards: 48 kHz stereo, the buffers in whole periods, the sample
	// size matching the format
	for _, k := range []board.Kind{board.Luna, board.Biscuit} {
		q := profileFor(k)
		size := 0
		switch q.format {
		case alsa.S16_LE:
			size = 2
		case alsa.S32_LE:
			size = 4
		}
		if q.buffer%q.period != 0 || q.sample != size {
			t.Errorf("%v: buffer %d period %d sample %d format %v", k, q.buffer, q.period, q.sample, q.format)
		}
	}
	if profileFor(board.Kind(9)).name != "hw:0,2" {
		t.Errorf("an unknown board must play like the clock")
	}
}

func TestEncodeMono16(t *testing.T) {
	mix := []float32{
		0.5, -0.5, // cancels
		1, 1, // full
		2, 2, // clipped to full
		-1, -1, // full negative
		0.25, 0.75,
		-0.25, -0.75,
		1e-6, -1e-6,
		1e-6, 1e-3, // audible on the right only: the average is 16
		0.99999994, 1.0000001, // the float32 neighbours of 1
	}
	out, lb := make([]byte, len(mix)*2), make([]byte, len(mix)*4)
	sound := encodeMono16(mix, out, lb)
	want := []int16{0, 0, 32767, 32767, 32767, 32767, -32767, -32767, 16383, 16383, -16383, -16383, 0, 0, 16, 16, 32767, 32767}
	for i, w := range want {
		if got := int16(binary.LittleEndian.Uint16(out[i*2:])); got != w {
			t.Errorf("sample %d: %d, want %d", i, got, w)
		}
	}
	if !sound {
		t.Errorf("the right channel's 1e-3 is sound")
	}
	for i := 0; i < len(mix); i += 2 {
		if mix[i] != mix[i+1] {
			t.Errorf("frame %d not mono: %v %v", i/2, mix[i], mix[i+1])
		}
		if binary.LittleEndian.Uint32(lb[i*4:]) != math.Float32bits(mix[i]) || binary.LittleEndian.Uint32(lb[i*4+4:]) != math.Float32bits(mix[i]) {
			t.Errorf("loopback frame %d differs from the mix", i/2)
		}
	}
	quiet := []float32{1e-6, -1e-6, 2e-6, 1e-6}
	if encodeMono16(quiet, make([]byte, 8), make([]byte, 16)) {
		t.Errorf("below the floor counts as sound")
	}
	if got := int16(binary.LittleEndian.Uint16(out)); got != 0 {
		t.Errorf("left over from a clipped sample: %d", got)
	}
}

// The vendor's speaker curve (EchoLocal paths.go): step k is at volume k/30,
// and the ends are mute (-90 dB) and unity.
func TestSpeakerGain(t *testing.T) {
	const steps = 30
	if got := speakerGain(0); got != 0 {
		t.Errorf("0 -> %v", got)
	}
	if got := speakerGain(-0.5); got != 0 {
		t.Errorf("negative -> %v", got)
	}
	if got := speakerGain(1); math.Abs(float64(got)-1) > 1e-6 {
		t.Errorf("1 -> %v (0 dB)", got)
	}
	if got := speakerGain(1.7); math.Abs(float64(got)-1) > 1e-6 {
		t.Errorf("above 1 -> %v", got)
	}
	for k := 1; k < steps; k++ {
		want := math.Pow(10, speakerCurve[k]/20)
		if got := speakerGain(float32(k) / steps); math.Abs(float64(got)-want) > 2e-6*want {
			t.Errorf("step %d: %v, want %v (%v dB)", k, got, want, speakerCurve[k])
		}
	}
	prev := float32(0)
	for i := 0; i <= 100; i++ {
		g := speakerGain(float32(i) / 100)
		if g < prev {
			t.Errorf("not monotonic at %d: %v after %v", i, g, prev)
		}
		prev = g
	}
	// the clock's default volume, half: -8 dB
	if math.Abs(20*math.Log10(float64(speakerGain(0.5)))-(-8)) > 1e-4 {
		t.Errorf("half volume: %v dB", 20*math.Log10(float64(speakerGain(0.5))))
	}
}

type recorder struct {
	writes []string
	fail   string // the control whose write fails
}

func (r *recorder) SetInt(name string, v int64) error {
	if name == r.fail {
		return errors.New("refused")
	}
	r.writes = append(r.writes, name+"="+strconv.FormatInt(v, 10))
	return nil
}

func (r *recorder) SetEnum(name, item string) error {
	if name == r.fail {
		return errors.New("refused")
	}
	r.writes = append(r.writes, name+"="+item)
	return nil
}

// The Dot's mixer sequence is the vendor HAL's (EchoLocal paths_dot.go):
// routes with the amplifier off, the speaker route, then the amplifier on.
func TestDotSequences(t *testing.T) {
	r := &recorder{}
	for _, s := range [][]ctl{dotInit, dotSpeaker, dotAmpOn} {
		if err := apply(r, s); err != nil {
			t.Fatal(err)
		}
	}
	want := []string{
		"HPL Output Mixer L_DAC Switch=On", "HPR Output Mixer R_DAC Switch=On",
		"Ext_Speaker_Amp_Switch=Off", "Audio_DacMux_Setting=On", "Ignore Ramp Up=Off", "HP Driver Gain Volume=0",
		"Audio_DacMux_Setting=Off", "Right Channel Only=On", "HP Driver Gain Volume=6",
		"Ext_Speaker_Amp_Switch=On",
	}
	if len(r.writes) != len(want) {
		t.Fatalf("%d writes: %v", len(r.writes), r.writes)
	}
	for i := range want {
		if r.writes[i] != want[i] {
			t.Errorf("write %d: %s, want %s", i, r.writes[i], want[i])
		}
	}
	// the amplifier is off for the route changes and on before the stream
	off, on := -1, -1
	for i, w := range r.writes {
		if w == "Ext_Speaker_Amp_Switch=Off" {
			off = i
		}
		if w == "Ext_Speaker_Amp_Switch=On" {
			on = i
		}
	}
	if off < 0 || on != len(r.writes)-1 || off > index(r.writes, "Right Channel Only=On") {
		t.Errorf("amplifier off at %d, on at %d", off, on)
	}

	// a refused write ends the sequence there
	r = &recorder{fail: "Audio_DacMux_Setting"}
	if err := apply(r, dotSpeaker); err == nil || err.Error() != "refused" || len(r.writes) != 0 {
		t.Errorf("first write refused: %v %v", err, r.writes)
	}
	r = &recorder{fail: "HP Driver Gain Volume"}
	if err := apply(r, dotSpeaker); err == nil || len(r.writes) != 2 {
		t.Errorf("last write refused: %v %v", err, r.writes)
	}
}

// eqRec is a mixer with (or without) the filter chain control.
type eqRec struct {
	has     bool
	stored  []byte
	corrupt bool
}

func (e *eqRec) Find(name string) (alsactl.Control, error) {
	if !e.has || name != dotEQControl {
		return alsactl.Control{}, errors.New("no such control")
	}
	return alsactl.Control{Name: name}, nil
}

func (e *eqRec) SetBytes(name string, data []byte) error {
	e.stored = append([]byte(nil), data...)
	if e.corrupt {
		e.stored[0] = 0
	}
	return nil
}

func (e *eqRec) GetBytes(alsactl.Control) ([]byte, error) { return e.stored, nil }

// The filter chain is written where the codec has it, checked by reading it
// back, and skipped where it has not; dotEQ is the vendor's 117 bytes, six
// flat biquads and the closing filter.
func TestDotEQ(t *testing.T) {
	if len(dotEQ) != 117 {
		t.Fatalf("dotEQ is %d bytes", len(dotEQ))
	}
	for i := 0; i < 6; i++ {
		if b := dotEQ[i*15 : i*15+3]; b[0] != 128 || b[1] != 0 || b[2] != 1 {
			t.Errorf("biquad %d is not flat: %v", i, b)
		}
	}
	e := &eqRec{has: true}
	if how, err := writeDotEQ(e); err != nil || how != "written" || string(e.stored) != string(dotEQ) {
		t.Errorf("with the control: %q %v", how, err)
	}
	if how, err := writeDotEQ(&eqRec{}); err != nil || how != "no such control" {
		t.Errorf("without it: %q %v", how, err)
	}
	if _, err := writeDotEQ(&eqRec{has: true, corrupt: true}); err == nil {
		t.Error("a chain that reads back different is not reported")
	}
}

func index(s []string, w string) int {
	for i, x := range s {
		if x == w {
			return i
		}
	}
	return -1
}

// dotPath without a mixer (no card here) is logged, not fatal: the stream is
// fed either way. Never run where a card exists: it writes the Dot's route.
func TestDotPathWithoutMixer(t *testing.T) {
	if _, err := os.Stat("/dev/snd/control0"); err == nil {
		t.Skip("a sound card exists here")
	}
	o := New(slog.New(slog.NewTextHandler(os.Stderr, nil)))
	o.prof = biscuit
	if err := o.dotPath(); err != nil {
		t.Errorf("no mixer: %v", err)
	}
}

// readBack names the controls it could read and skips the rest.
func TestReadBack(t *testing.T) {
	m := &fakeReader{enums: map[string]string{"Ext_Speaker_Amp_Switch": "On"},
		ints:  map[string]int64{"HP Driver Gain Volume": 6},
		types: map[string]uint32{"Ext_Speaker_Amp_Switch": 3, "HP Driver Gain Volume": 2}}
	if s := readBack(m, "Ext_Speaker_Amp_Switch", "nope", "HP Driver Gain Volume"); s != "Ext_Speaker_Amp_Switch=On HP Driver Gain Volume=6" {
		t.Errorf("%q", s)
	}
}

type fakeReader struct {
	enums map[string]string
	ints  map[string]int64
	types map[string]uint32
}

func (f *fakeReader) Find(name string) (alsactl.Control, error) {
	t, ok := f.types[name]
	if !ok {
		return alsactl.Control{}, errors.New("no such control")
	}
	return alsactl.Control{Name: name, Type: t}, nil
}

func (f *fakeReader) GetEnum(name string) (string, error) {
	e, ok := f.enums[name]
	if !ok {
		return "", errors.New("not an enum")
	}
	return e, nil
}

func (f *fakeReader) GetInt(name string) (int64, error) {
	v, ok := f.ints[name]
	if !ok {
		return 0, errors.New("not an int")
	}
	return v, nil
}
