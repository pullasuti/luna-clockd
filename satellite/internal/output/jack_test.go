package output

import (
	"encoding/binary"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// dotOutput is an Output on the Dot's profile that logs to the test.
func dotOutput(t *testing.T) *Output {
	o := New(slog.New(slog.NewTextHandler(testWriter{t}, nil)))
	o.prof = biscuit
	return o
}

type testWriter struct{ t *testing.T }

func (w testWriter) Write(b []byte) (int, error) { w.t.Log(string(b)); return len(b), nil }

// noSleep replaces sleep for a test and records what was asked.
func noSleep(t *testing.T, at func(time.Duration)) {
	old := sleep
	sleep = at
	t.Cleanup(func() { sleep = old })
}

// The jack plays stereo by default; Mono (SetJackMono) plays the speaker's
// mono mix there; the speaker stays mono.
func TestJackChannels(t *testing.T) {
	o := dotOutput(t)
	enc := func() (int16, int16) {
		out, lb := make([]byte, 4), make([]byte, 8)
		o.encoder()([]float32{0.5, -0.25}, out, lb)
		return int16(binary.LittleEndian.Uint16(out)), int16(binary.LittleEndian.Uint16(out[2:]))
	}
	stereo := func(l, r int16) bool { return l == 16383 && r == -8191 }
	mono := func(l, r int16) bool { return l == 4095 && r == 4095 }
	if l, r := enc(); !mono(l, r) {
		t.Errorf("speaker: %d %d", l, r)
	}
	o.onJack.Store(true)
	if l, r := enc(); !stereo(l, r) {
		t.Errorf("jack, default: %d %d", l, r)
	}
	o.SetJackMono(true)
	if l, r := enc(); !mono(l, r) {
		t.Errorf("jack, mono: %d %d", l, r)
	}
	o.onJack.Store(false)
	o.SetJackMono(false)
	if l, r := enc(); !mono(l, r) {
		t.Errorf("speaker again: %d %d", l, r)
	}
	var nilOut *Output
	nilOut.SetJackMono(true) // no output: nothing to set, no panic
}

// beepRuns counts the runs of sound on one channel of s, at a 10 ms
// resolution.
func beepRuns(s []float32, ch int) (n int) {
	on := false
	for f := 0; f < len(s)/2; f += Rate / 100 {
		loud := false
		for i := f; i < min(f+Rate/100, len(s)/2); i++ {
			if v := s[2*i+ch]; v > 0.01 || v < -0.01 {
				loud = true
			}
		}
		if loud && !on {
			n++
		}
		on = loud
	}
	return n
}

// The channel test: one beep on the left only, a second of silence, two beeps
// on the right only.
func TestChannelTest(t *testing.T) {
	s := ChannelTest()
	if len(s)%2 != 0 {
		t.Fatal("not whole frames")
	}
	runs := func(ch int) int { return beepRuns(s, ch) }
	if l, r := runs(0), runs(1); l != 1 || r != 2 {
		t.Errorf("beeps: left %d right %d, want 1 and 2", l, r)
	}
	for i := 0; i < len(s); i += 2 {
		if s[i] != 0 && s[i+1] != 0 {
			t.Fatalf("frame %d sounds on both sides", i/2)
		}
	}
	if d := time.Duration(len(s)/2) * time.Second / Rate; d < 2*time.Second || d > 3*time.Second {
		t.Errorf("lasts %v", d)
	}
}

// The channel test plays through the Channels setting: in Stereo a left-only
// dock hears the one beep; in Mono all three beeps are on both sides, so the
// same dock proves the setting by ear.
func TestChannelTestThroughSetting(t *testing.T) {
	o := dotOutput(t)
	o.onJack.Store(true)
	played := func() []float32 {
		s := ChannelTest()
		out, lb := make([]byte, len(s)*2), make([]byte, len(s)*4)
		o.encoder()(s, out, lb)
		got := make([]float32, len(s))
		for i := range got {
			got[i] = float32(int16(binary.LittleEndian.Uint16(out[i*2:]))) / 32767
		}
		return got
	}
	if s := played(); beepRuns(s, 0) != 1 || beepRuns(s, 1) != 2 {
		t.Errorf("stereo: left %d right %d, want 1 and 2", beepRuns(s, 0), beepRuns(s, 1))
	}
	o.SetJackMono(true)
	if s := played(); beepRuns(s, 0) != 3 || beepRuns(s, 1) != 3 {
		t.Errorf("mono: left %d right %d, want 3 and 3", beepRuns(s, 0), beepRuns(s, 1))
	}
}

// The Dot has a jack: its own curve and stereo take over while the route is
// the jack.
func TestDotJackProfile(t *testing.T) {
	j := biscuit.jack
	if j == nil || j.curve == nil || j.encode == nil || j.watch == nil {
		t.Fatalf("the Dot's jack: %+v", j)
	}
	o := dotOutput(t)
	if o.OnJack() || o.curve()(0.5) != speakerGain(0.5) {
		t.Errorf("a new Output plays through the speaker")
	}
	o.onJack.Store(true)
	if !o.OnJack() || o.curve()(0.5) != jackGain(0.5) {
		t.Errorf("on the jack the jack's curve")
	}
	mix := []float32{0.5, -0.25}
	out, lb := make([]byte, 4), make([]byte, 8)
	o.encoder()(mix, out, lb)
	l, r := int16(binary.LittleEndian.Uint16(out)), int16(binary.LittleEndian.Uint16(out[2:]))
	if l != 16383 || r != -8191 {
		t.Errorf("on the jack the channels stay apart: %d %d", l, r)
	}
	var nilOut *Output
	if nilOut.OnJack() {
		t.Errorf("no output, no jack")
	}
}

// The vendor's headphone curve: step k at volume k/30, mute at 0, unity at
// the top, -19 dB at half (step 15), never falling.
func TestJackGain(t *testing.T) {
	if jackGain(0) != 0 || jackGain(-1) != 0 {
		t.Errorf("0 is mute")
	}
	if g := jackGain(1); math.Abs(float64(g)-1) > 1e-6 {
		t.Errorf("1 -> %v", g)
	}
	for k := 1; k < 30; k++ {
		want := math.Pow(10, jackCurve[k]/20)
		if got := jackGain(float32(k) / 30); math.Abs(float64(got)-want) > 2e-6*want {
			t.Errorf("step %d: %v, want %v", k, got, want)
		}
	}
	if db := 20 * math.Log10(float64(jackGain(0.5))); math.Abs(db+19) > 1e-4 {
		t.Errorf("half: %v dB", db)
	}
	prev := float32(0)
	for i := 0; i <= 100; i++ {
		g := jackGain(float32(i) / 100)
		if g < prev {
			t.Errorf("falls at %d", i)
		}
		prev = g
	}
}

func TestEncodeStereo16(t *testing.T) {
	mix := []float32{0.5, -0.5, 2, -2, 1e-6, 1e-6, 0.25, 0.75}
	out, lb := make([]byte, len(mix)*2), make([]byte, len(mix)*4)
	if !encodeStereo16(mix, out, lb) {
		t.Errorf("sound not seen")
	}
	want := []int16{16383, -16383, 32767, -32767, 0, 0, 8191, 24575}
	for i, w := range want {
		if got := int16(binary.LittleEndian.Uint16(out[i*2:])); got != w {
			t.Errorf("sample %d: %d, want %d", i, got, w)
		}
		if binary.LittleEndian.Uint32(lb[i*4:]) != math.Float32bits(mix[i]) {
			t.Errorf("loopback %d differs from the (clipped) mix", i)
		}
	}
	if encodeStereo16([]float32{1e-6, -1e-6}, make([]byte, 4), make([]byte, 8)) {
		t.Errorf("below the floor counts as sound")
	}
}

func TestJackPlugged(t *testing.T) {
	old := jackPath
	t.Cleanup(func() { jackPath = old })
	dir := t.TempDir()
	jackPath = filepath.Join(dir, "state")
	if jackPlugged() {
		t.Errorf("no switch: no jack")
	}
	for s, want := range map[string]bool{"1\n": true, "1": true, "0\n": false, "2\n": false, "": false} {
		if err := os.WriteFile(jackPath, []byte(s), 0o600); err != nil {
			t.Fatal(err)
		}
		if got := jackPlugged(); got != want {
			t.Errorf("%q: %v", s, got)
		}
	}
}

// At the start (after dotInit, amplifier off): the jack's route with the
// amplifier left off, or the speaker's with it on last, after the settle.
func TestDotRoute(t *testing.T) {
	noSleep(t, func(time.Duration) {})
	o, r := dotOutput(t), &recorder{}
	o.dotRoute(r, true)
	want := []string{"Ignore Ramp Up=On", "HP Driver Gain Volume=11", "Audio_DacMux_Setting=On", "Right Channel Only=Off"}
	if !same(r.writes, want) || !o.OnJack() {
		t.Errorf("jack: %v (on jack %v)", r.writes, o.OnJack())
	}
	if index(r.writes, "Ext_Speaker_Amp_Switch=On") >= 0 {
		t.Errorf("the amplifier came on for the jack")
	}

	var settled []time.Duration
	noSleep(t, func(d time.Duration) { settled = append(settled, d) })
	r = &recorder{}
	o.dotRoute(r, false)
	want = []string{"Audio_DacMux_Setting=Off", "Right Channel Only=On", "HP Driver Gain Volume=6", "Ext_Speaker_Amp_Switch=On"}
	if !same(r.writes, want) || o.OnJack() || len(settled) != 1 || settled[0] != codecSettle {
		t.Errorf("speaker: %v (on jack %v, settles %v)", r.writes, o.OnJack(), settled)
	}
}

// A switch while the stream runs: the old route is silenced before the
// curve changes, and the new route opens only after the ring (mixed for the
// old curve) has drained; the amplifier is never on while the mux sends the
// DAC to the jack.
func TestDotSwitch(t *testing.T) {
	o, r := dotOutput(t), &recorder{}
	var at []string // the writes done when each sleep began, and onJack then
	noSleep(t, func(d time.Duration) {
		at = append(at, strconvBool(o.OnJack()))
		if d < o.prof.latency() {
			t.Errorf("slept %v, shorter than the ring (%v)", d, o.prof.latency())
		}
	})
	o.dotSwitch(r, true)
	want := []string{"Ext_Speaker_Amp_Switch=Off",
		"Ignore Ramp Up=On", "HP Driver Gain Volume=11", "Audio_DacMux_Setting=On", "Right Channel Only=Off"}
	if !same(r.writes, want) || !o.OnJack() || len(at) != 1 || at[0] != "true" {
		t.Errorf("to the jack: %v, sleeps with onJack %v", r.writes, at)
	}

	r, at = &recorder{}, nil
	o.dotSwitch(r, false)
	want = []string{"Audio_DacMux_Setting=Off", "Right Channel Only=On", "Ignore Ramp Up=Off",
		"Audio_DacMux_Setting=Off", "Right Channel Only=On", "HP Driver Gain Volume=6",
		"Ext_Speaker_Amp_Switch=On"}
	if !same(r.writes, want) || o.OnJack() || len(at) != 1 || at[0] != "false" {
		t.Errorf("to the speaker: %v, sleeps with onJack %v", r.writes, at)
	}
}

// Before the setup wrote a route, a switch does nothing (dotPath reads the
// jack itself); one to the route already in use neither.
func TestSwitchRouteBeforeSetup(t *testing.T) {
	o := dotOutput(t)
	if !o.switchRoute(true) || o.OnJack() {
		t.Errorf("switched before the setup")
	}
	o.routed = true
	if !o.switchRoute(false) {
		t.Errorf("the speaker again is nothing to do")
	}
}

func same(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

func strconvBool(b bool) string {
	if b {
		return "true"
	}
	return "false"
}
