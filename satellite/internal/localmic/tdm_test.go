package localmic

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"slices"
	"strings"
	"testing"

	"github.com/yobert/alsa"

	"lenovo-satellite/internal/alsactl"
)

// put24in32 writes a 24-bit value left-aligned into an S32_LE sample; low
// is the low byte, which the decoder must ignore.
func put24in32(b []byte, v int32, low byte) {
	binary.LittleEndian.PutUint32(b, uint32(v)<<8|uint32(low))
}

func TestS24in32(t *testing.T) {
	for _, v := range []int32{0, 1, -1, 127, 128, -128, -129, 0x7fffff, -0x800000, 0x123456, -0x123456, 1 << 20} {
		for _, low := range []byte{0, 0xff} {
			b := make([]byte, 4)
			put24in32(b, v, low)
			if got := s24in32(b); got != v {
				t.Errorf("s24in32(%08x) = %d, want %d", uint32(v)<<8|uint32(low), got, v)
			}
		}
	}
}

// One frame: the four channels' 24-bit values averaged with the pre-gain
// (24 -> 16 bit), negative and full-scale values clipping at full scale, the
// low byte ignored; DC is removed over time.
func TestTDMFrame(t *testing.T) {
	const A = 1 << 20 // 24-bit: -18 dBFS
	k := tdmGain()
	frame := make([]byte, TDMFrameBytes)
	put := func(ch int, v int32) { put24in32(frame[ch*TDMSampleBytes:], v, 0) }

	// the same value on the four: the value, at the pre-gain
	for _, v := range []int32{0, 1, -1, A, -A, 0x123456, -0x123456, 1 << 22, -(1 << 22)} {
		for ch := range tdmChannel {
			put(ch, v)
		}
		var dc [tdmMics]dcBlocker
		want := clip16(float64(v) * k)
		if got := tdmFrame(frame, &dc, k); got != want {
			t.Errorf("four of %d: %d, want %d", v, got, want)
		}
	}
	// one microphone alone counts for a quarter; the average is of the four
	put(0, A)
	put(1, A)
	put(2, -A)
	put(3, 0)
	var dc [tdmMics]dcBlocker
	if want := clip16(float64(A) * k / tdmMics); tdmFrame(frame, &dc, k) != want {
		t.Errorf("A, A, -A, 0: %d, want %d", tdmFrame(frame, &dc, k), want)
	}
	// the low byte is not part of the sample (a fresh decoder: the
	// blocker's state from above would count)
	for ch := range tdmChannel {
		put24in32(frame[ch*TDMSampleBytes:], A, 0xff)
	}
	var dc2 [tdmMics]dcBlocker
	if got, want := tdmFrame(frame, &dc2, k), clip16(float64(A)*k); got != want {
		t.Errorf("with the low byte set: %d, want %d", got, want)
	}
	// full scale clips at 16-bit full scale, both ways
	for _, v := range []int32{0x7fffff, -0x800000} {
		for ch := range tdmChannel {
			put(ch, v)
		}
		want := int16(32767)
		if v < 0 {
			want = -32768
		}
		if got := tdmFrame(frame, &dc2, k); got != want {
			t.Errorf("full scale %d: %d, want %d", v, got, want)
		}
	}
	// a DC offset comes through at first and is gone in a tenth of a second
	const dcV = 1 << 16 // -42 dBFS of offset: a few hundred counts, as the codecs have
	for ch := range tdmChannel {
		put(ch, dcV)
	}
	var dcb [tdmMics]dcBlocker
	first := tdmFrame(frame, &dcb, k)
	if want := clip16(float64(dcV) * k); first != want || first < 100 {
		t.Fatalf("the first sample of an offset: %d, want %d", first, want)
	}
	var last int16
	for n := 1; n < Rate/10; n++ {
		last = tdmFrame(frame, &dcb, k)
	}
	if last < -1 || last > 1 {
		t.Errorf("the offset after a tenth of a second: %d, want ~0 (the first was %d)", last, first)
	}
	// the offset over a tone: the tone comes through as without it
	const tone = 1 << 18
	var plain, offset [tdmMics]dcBlocker
	var peakP, peakO float64
	for n := 0; n < 1600; n++ {
		v := int32(tone * math.Sin(2*math.Pi*1000*float64(n)/Rate))
		for ch := range tdmChannel {
			put(ch, v)
		}
		p := tdmFrame(frame, &plain, k)
		for ch := range tdmChannel {
			put(ch, v+dcV)
		}
		o := tdmFrame(frame, &offset, k)
		if n > 800 {
			peakP = max(peakP, math.Abs(float64(p)))
			peakO = max(peakO, math.Abs(float64(o)))
		}
	}
	if peakO < peakP*0.95 || peakO > peakP*1.05 {
		t.Errorf("a 1 kHz tone under an offset peaks at %.0f, want %.0f", peakO, peakP)
	}
}

// tdmRec records the route's writes as "control=value" (an enumerated
// control's value: the item's name) and fails the controls in fail.
type tdmRec struct {
	writes []string
	fail   map[string]bool
}

func (r *tdmRec) SetInt(name string, v int64) error {
	r.writes = append(r.writes, fmt.Sprintf("%s=%d", name, v))
	if r.fail[name] {
		return errors.New("no such control")
	}
	return nil
}

func (r *tdmRec) Find(name string) (alsactl.Control, error) {
	if r.fail[name] {
		return alsactl.Control{}, errors.New("no such control")
	}
	items := map[string][]string{"AIF TX Mux": {"Analog MIC", "item 1"}, "AIN Mux": {"INT ADC", "item 1"}}
	return alsactl.Control{Type: alsactl.TypeEnumerated, Items: items[name]}, nil
}

func (r *tdmRec) SetEnum(name, item string) error {
	r.writes = append(r.writes, name+"="+item)
	if r.fail[name] {
		return errors.New("refused")
	}
	return nil
}

// tdmWrites is the route as it must be written, literally: every control
// the other way first, the AIF and the AFE, then the converters' inputs,
// then their gains.
func tdmWrites() []string {
	want := []string{"AIF TX Mux=item 1", "AIF TX Mux=Analog MIC", "AIN Mux=item 1", "AIN Mux=INT ADC"}
	for _, a := range []string{"A", "B"} {
		want = append(want,
			"ADC_"+a+" DIF1_L Input Gain=1", "ADC_"+a+" DIF1_L Input Gain=0",
			"ADC_"+a+" DIF1_R Input Gain=1", "ADC_"+a+" DIF1_R Input Gain=0",
			"ADC_"+a+" Left Ip Select ADC_"+a+" DIF1_L switch=0", "ADC_"+a+" Left Ip Select ADC_"+a+" DIF1_L switch=1",
			"ADC_"+a+" Right Ip Select ADC_"+a+" DIF1_R switch=0", "ADC_"+a+" Right Ip Select ADC_"+a+" DIF1_R switch=1",
			"ADC_"+a+" Left Mute=1", "ADC_"+a+" Left Mute=0",
			"ADC_"+a+" Right Mute=1", "ADC_"+a+" Right Mute=0",
		)
	}
	for _, a := range []string{"A", "B"} {
		want = append(want,
			"ADC_"+a+" MICPGA Volume Ctrl=39", "ADC_"+a+" MICPGA Volume Ctrl=40",
			"ADC_"+a+" Digital Volume Control=87", "ADC_"+a+" Digital Volume Control=88",
			"ADC_"+a+" Left Fine Volume=3", "ADC_"+a+" Left Fine Volume=4",
			"ADC_"+a+" Right Fine Volume=3", "ADC_"+a+" Right Fine Volume=4",
		)
	}
	return want
}

// The route is written in order, each control the other way first (the
// enumerated ones at item 1, the switches in their other state, the levels
// one step down); a missing control is reported once and the rest are still
// written.
func TestRouteTDM(t *testing.T) {
	var warned []string
	warn := func(name string, err error) {
		if err == nil {
			t.Errorf("%s: reported without an error", name)
		}
		warned = append(warned, name)
	}
	r := &tdmRec{}
	routeTDM(r, warn)
	if want := tdmWrites(); !slices.Equal(r.writes, want) {
		t.Fatalf("writes:\n%s\nwant:\n%s", strings.Join(r.writes, "\n"), strings.Join(want, "\n"))
	}
	if len(warned) != 0 {
		t.Errorf("reported %v", warned)
	}
	if n := len(tdmRoute()); n != 22 {
		t.Errorf("%d controls, want 22", n)
	}

	// an integer control missing: the two writes, one report, the rest as before
	r = &tdmRec{fail: map[string]bool{"ADC_B Left Mute": true}}
	warned = nil
	routeTDM(r, warn)
	if !slices.Equal(r.writes, tdmWrites()) {
		t.Errorf("a missing control changed the writes:\n%s", strings.Join(r.writes, "\n"))
	}
	if !slices.Equal(warned, []string{"ADC_B Left Mute"}) {
		t.Errorf("reported %v, want ADC_B Left Mute once", warned)
	}
	// an enumerated one missing: nothing written to it, one report
	r = &tdmRec{fail: map[string]bool{"AIN Mux": true}}
	warned = nil
	routeTDM(r, warn)
	want := tdmWrites()
	if !slices.Equal(r.writes, append(want[:2], want[4:]...)) {
		t.Errorf("writes with AIN Mux missing:\n%s", strings.Join(r.writes, "\n"))
	}
	if !slices.Equal(warned, []string{"AIN Mux"}) {
		t.Errorf("reported %v, want AIN Mux once", warned)
	}
	// refusing the wanted value only: reported once, both writes made
	r = &tdmRec{fail: map[string]bool{"ADC_A MICPGA Volume Ctrl": true}}
	warned = nil
	routeTDM(r, warn)
	if len(r.writes) != len(tdmWrites()) || !slices.Equal(warned, []string{"ADC_A MICPGA Volume Ctrl"}) {
		t.Errorf("%d writes, reported %v", len(r.writes), warned)
	}
}

// Frames in, hop blocks out, in order: mono, left and right the same
// samples and a reference of zeros (a slice: the chain does not ask the
// speaker queue); what is not a whole block waits for the next read; a
// chain that is behind loses a block, logged.
func TestTDMBlocks(t *testing.T) {
	var buf bytes.Buffer
	log := slog.New(slog.NewTextHandler(&buf, nil))
	hop := plainHop
	blocks := make(chan block, 64)
	// one period of frames: a tone on the four channels (one of them with an
	// offset, so the channels are not all the same)
	frames := make([]byte, TDMFrameBytes*tdmPeriod)
	for n := range tdmPeriod {
		for ch := range tdmChannel {
			v := int32(1 << 18 * math.Sin(2*math.Pi*440*float64(n)/Rate))
			if ch == 3 {
				v += 1 << 14
			}
			put24in32(frames[n*TDMFrameBytes+ch*TDMSampleBytes:], v, 0)
		}
	}
	var p tdmPending
	p.send(frames[:TDMFrameBytes*100], hop, blocks, log)
	if len(blocks) != 0 {
		t.Fatalf("%d blocks from 100 frames, want none", len(blocks))
	}
	p.send(frames[TDMFrameBytes*100:], hop, blocks, log)
	if len(blocks) != 2 {
		t.Fatalf("%d blocks from 320 frames of hop %d, want 2", len(blocks), hop)
	}
	// what each frame decodes to, one by one
	var q tdmPending
	var want []int16
	for i := range len(frames) / TDMFrameBytes {
		want = append(want, tdmFrame(frames[i*TDMFrameBytes:], &q.dc, tdmGain()))
	}
	for i := range 2 {
		blk := <-blocks
		if len(blk.mono) != hop || len(blk.left) != hop || len(blk.right) != hop || len(blk.ref) != hop {
			t.Fatalf("block %d: %d %d %d %d samples, want %d", i, len(blk.mono), len(blk.left), len(blk.right), len(blk.ref), hop)
		}
		if !slices.Equal(blk.mono, blk.left) || !slices.Equal(blk.mono, blk.right) {
			t.Errorf("block %d: left or right is not the mono", i)
		}
		if !slices.Equal(blk.mono, want[i*hop:(i+1)*hop]) {
			t.Errorf("block %d: not these frames in order (first %d, want %d)", i, blk.mono[0], want[i*hop])
		}
		if slices.ContainsFunc(blk.ref, func(v int16) bool { return v != 0 }) {
			t.Errorf("block %d: the reference is not zeros", i)
		}
	}
	// a chain that is behind: one block queued, the next dropped, logged
	blocks = make(chan block, 1)
	p = tdmPending{}
	p.send(frames[:TDMFrameBytes*2*hop], hop, blocks, log)
	if len(blocks) != 1 || strings.Count(buf.String(), "dropping a block") != 1 {
		t.Errorf("%d queued, %d drops logged, want 1 and 1:\n%s", len(blocks), strings.Count(buf.String(), "dropping a block"), buf.String())
	}
}

// Run with TDM is the Dot 3's: the capture up to the device (the routing
// before it finds none of the Dot 3's controls here and says so to the
// discarded log), the speaker mix never hooked (no reference yet) and the
// null never wanted, whatever NullOn says; without a helper the chain
// passes the block on as it came.
func TestTDMHasNoNullNorReference(t *testing.T) {
	old := openTDM
	openTDM = func() (*alsa.Device, []*alsa.Card, error) { return nil, nil, errors.New("no Dot 3 here") }
	t.Cleanup(func() { openTDM = old })

	var hooked bool
	m := &Mic{TDM: true, NullOn: func() bool { return true },
		SetReference: func(func([]float32)) { hooked = true },
		Log:          slog.New(slog.NewTextHandler(io.Discard, nil))}
	if m.NullWanted() {
		t.Error("the null is wanted on the Dot 3")
	}
	if err := m.Run(t.Context(), func([]int16) {}); err == nil || err.Error() != "no Dot 3 here" {
		t.Errorf("Run: %v, want the device's error", err)
	}
	if hooked {
		t.Error("Run hooked the speaker mix on the Dot 3")
	}
	if m.hop != plainHop {
		t.Errorf("hop %d without a helper, want %d", m.hop, plainHop)
	}

	// the chain: NullOn says yes, the block still goes through untouched
	c := m.newChain(nil, slog.Default())
	voice := make([]int16, m.hop)
	for i := range voice {
		voice[i] = int16(i * 37)
	}
	blk := block{mono: voice, left: voice, right: voice, ref: make([]int16, m.hop)}
	copy(c.ref, blk.ref)
	filtering, err := c.step(blk)
	if err != nil {
		t.Fatal(err)
	}
	if filtering {
		t.Error("filtering without a reference")
	}
	if !slices.Equal(c.clean, voice) || !slices.Equal(c.raw, voice) {
		t.Error("the null touched the block")
	}
	if st := c.null.Stats(); st.Active || st.Learned != 0 {
		t.Errorf("the null ran: %+v", st)
	}
	// runBlock takes the block's reference and does not ask the queue
	m.mu.Lock()
	m.ref = []int16{7, 7, 7}
	m.mu.Unlock()
	if err := m.runBlock(c, blk, 0, func(out []int16) {
		if !slices.Equal(out, voice) {
			t.Error("the output is not the block")
		}
	}); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c.ref, blk.ref) {
		t.Error("the reference is not the block's zeros")
	}
	m.mu.Lock()
	queued := len(m.ref)
	m.mu.Unlock()
	if queued != 3 {
		t.Errorf("the speaker queue was asked (%d left, want 3)", queued)
	}
}
