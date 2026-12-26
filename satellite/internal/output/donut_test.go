package output

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
	"unsafe"

	"github.com/yobert/alsa"

	"lenovo-satellite/internal/alsactl"
	"lenovo-satellite/internal/board"
)

// donutOutput is an Output on the Dot 3's profile.
func donutOutput() *Output {
	o := New(slog.New(slog.NewTextHandler(io.Discard, nil)))
	o.prof = donut
	return o
}

// The Echo Dot 3's device: card 0's DL1_Playback (device 6), in two formats.
// The speaker's is 96 kHz S16_LE, periods of 2048 frames, six in the ring;
// the jack's 48 kHz S24_LE, periods of 1024, six in the ring. Both rings are
// 48 KB (over the 36 KB that lands in SRAM) and 128 ms, and a mix step is
// the same time on either. The clock's and the Dot 2's profiles have none
// of this: one format at Rate, no ring floor, no route before the open.
func TestDonutProfile(t *testing.T) {
	p := profileFor(board.Donut)
	if p.none() || p.name != "hw:0,6" || p.device != 6 {
		t.Fatalf("the Dot 3's profile: %+v", p)
	}
	if p.rate != 2*Rate || p.format != alsa.S16_LE || p.sample != 2 || p.period != 2048 || p.buffer != 12288 ||
		p.mix != 1024 || p.ring != donutSRAM {
		t.Errorf("the speaker's device format: rate %d format %v sample %d period %d buffer %d mix %d ring %d",
			p.rate, p.format, p.sample, p.period, p.buffer, p.mix, p.ring)
	}
	if !p.mono || p.curve == nil || p.gate || p.setup != nil || p.routeFirst == nil || !p.upsample || !p.keepOpen || p.encode != nil {
		t.Errorf("the speaker's route: mono %v curve %v gate %v setup %v routeFirst %v upsample %v keepOpen %v encode %v",
			p.mono, p.curve != nil, p.gate, p.setup != nil, p.routeFirst != nil, p.upsample, p.keepOpen, p.encode != nil)
	}
	j := p.jack
	if j == nil || j.curve == nil || j.encode == nil || j.mono == nil || j.watch == nil || !j.reopen {
		t.Fatalf("the Dot 3's jack: %+v", j)
	}
	if d := j.dev; d.rate != Rate || d.format != alsa.S24_LE || d.sample != 4 || d.period != 1024 || d.buffer != 6144 || d.ring != donutSRAM {
		t.Errorf("the jack's device format: %+v", d)
	}
	for _, f := range []devFormat{p.devFormat(), j.dev} {
		if f.buffer != donutPeriods*f.period {
			t.Errorf("%v at %d Hz: %d frames in %d-frame periods is not %d periods", f.format, f.rate, f.buffer, f.period, donutPeriods)
		}
		if b := f.buffer * f.sample * Channels; b != 49152 || b <= donutSRAM {
			t.Errorf("%v at %d Hz: the ring is %d bytes, want 48 KB and over %d", f.format, f.rate, b, donutSRAM)
		}
		if l := f.latency(); l != 128*time.Millisecond {
			t.Errorf("%v at %d Hz: latency %v, want 128 ms", f.format, f.rate, l)
		}
		if time.Duration(f.period)*time.Second/time.Duration(f.rate) != time.Duration(p.mixPeriod())*time.Second/Rate {
			t.Errorf("%v at %d Hz: a period is not a mix step's time", f.format, f.rate)
		}
	}
	if p.latency() != 128*time.Millisecond {
		t.Errorf("the Dot 3's latency is %v (Sendspin schedules by it), want 128 ms", p.latency())
	}

	for _, k := range []board.Kind{board.Luna, board.Biscuit} {
		q := profileFor(k)
		if q.none() || q.rate != 0 || q.ring != 0 || q.mix != 0 || q.routeFirst != nil || q.upsample || q.encode == nil {
			t.Errorf("%v: a Dot 3 field is set: rate %d ring %d mix %d routeFirst %v upsample %v encode %v",
				k, q.rate, q.ring, q.mix, q.routeFirst != nil, q.upsample, q.encode != nil)
		}
		if q.jack != nil && (q.jack.reopen || q.jack.mono != nil || q.jack.dev != (devFormat{})) {
			t.Errorf("%v: its jack reopens or has a format of its own", k)
		}
	}
	if profileFor(board.Biscuit).name != "hw:0,23" || profileFor(board.Luna).name != "hw:0,2" || profileFor(board.Kind(9)).name != "hw:0,2" {
		t.Error("the Dot 2's or the clock's profile changed, or an unknown board no longer plays like the clock")
	}
	if !(profile{}).none() || (profile{name: "hw:0,2"}).none() {
		t.Error("none is a profile without a device")
	}
}

// A profile without a playback device (no board clockd knows has one now;
// the zero profile is what a new board gets until its hardware is written):
// nothing a session could open or watch, Run opens nothing and says so once,
// and Play hands back a voice that has already ended. The boards with a
// device keep theirs: their sessions go to the ALSA cards.
func TestNoneProfile(t *testing.T) {
	opens := 0
	oldCards := openCards
	openCards = func() ([]*alsa.Card, error) { opens++; return nil, errors.New("no cards on this machine") }
	t.Cleanup(func() { openCards = oldCards })

	// the boards with a device go to the cards; the Dot 3's session stops
	// before them, at its mixer (no card here: no route, no open)
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	for _, k := range []board.Kind{board.Luna, board.Biscuit} {
		o := New(quiet)
		o.prof = profileFor(k)
		if err := o.session(context.Background(), func(time.Time, []byte) {}); err == nil {
			t.Fatalf("%v: a session without any card", k)
		}
	}
	d := New(quiet)
	d.prof = donut
	if err := d.session(context.Background(), func(time.Time, []byte) {}); err == nil {
		t.Fatal("the Dot 3: a session without a mixer or a card")
	}
	if opens != 2 {
		t.Fatalf("the clock and the Dot 2 opened the cards %d times, want 2 (the Dot 3 must not reach them without its route)", opens)
	}

	var buf bytes.Buffer
	o := New(slog.New(slog.NewTextHandler(&buf, nil)))
	o.prof = profile{}
	if o.prof.routeFirst != nil || o.prof.latency() != 0 {
		t.Errorf("the zero profile: routeFirst %v, latency %v", o.prof.routeFirst != nil, o.prof.latency())
	}
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	if err := o.Run(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run without a device: %v, want ctx's error", err)
	}
	if opens != 2 {
		t.Fatalf("a Run without a device went to the ALSA open path %d time(s)", opens-2)
	}
	if o.Open() || o.Xruns() != 0 {
		t.Error("a stream that was never opened shows as open or xrunned")
	}
	lines := strings.Split(strings.TrimSpace(buf.String()), "\n")
	if len(lines) != 1 || !strings.Contains(lines[0], "speaker: this board has no playback device") {
		t.Errorf("Run without a device logged %q, want one line saying so", lines)
	}

	pcm := make([]float32, 480)
	v := o.Play(NewSamples(pcm, 0), 1, "alert")
	select {
	case <-v.Done():
	default:
		t.Fatal("a voice is playing on a board that cannot play")
	}
	if !v.stopped || o.Busy("alert") || o.Voices("alert") != 0 || len(o.voices) != 0 {
		t.Errorf("the dropped voice is kept: stopped %v, busy %v, %d voices", v.stopped, o.Busy("alert"), len(o.voices))
	}
	o.Stop(v) // not a second close of done
	o.StopGroup("alert")
	select {
	case <-v.Done():
	default:
		t.Fatal("Stop reopened the ended voice")
	}

	// a stream (TTS, an announcement): its writer is let go at once, not
	// left blocking on a full buffer that nothing reads
	b := NewBuffer(1)
	o.Play(b, 1, "voice")
	wrote := make(chan bool, 1)
	go func() { wrote <- b.Write(make([]float32, 4*Rate)) }() // more than the buffer holds
	select {
	case ok := <-wrote:
		if ok {
			t.Error("a write into the dropped stream succeeded")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the stream's writer blocks on a board that cannot play")
	}

	dn := New(nil)
	dn.prof = donut
	dv := dn.Play(NewSamples(pcm, 0), 1, "alert")
	select {
	case <-dv.Done():
		t.Error("the Dot 3's voice ended without the playback loop")
	default:
	}
	if !dn.Busy("alert") || dn.Voices("alert") != 1 {
		t.Error("the Dot 3's voice is not kept for the loop")
	}
}

// ---- the open: what is asked of the device, and the ring guard ----

// fakeDev is an open PCM as commit sees it: the calls on it in order, the
// ring it says the negotiation ended on, and how often it was closed.
type fakeDev struct {
	calls            []string
	lo, hi           int
	ringErr          error
	frame            int    // bytes a frame
	refuse           string // the negotiation that fails ("rate", "buffer"...)
	prepared, closed int
}

func (d *fakeDev) step(name string, v any) error {
	d.calls = append(d.calls, fmt.Sprintf("%s %v", name, v))
	if name == d.refuse {
		return errors.New("refused: " + name)
	}
	return nil
}

func (d *fakeDev) NegotiateChannels(c ...int) (int, error) {
	return 0, d.step("channels", c)
}

func (d *fakeDev) NegotiateRate(r ...int) (int, error) {
	return 0, d.step("rate", r)
}

func (d *fakeDev) NegotiateFormat(f ...alsa.FormatType) (alsa.FormatType, error) {
	return 0, d.step("format", f)
}

func (d *fakeDev) NegotiatePeriodSize(p ...int) (int, error) {
	return 0, d.step("period", p)
}

func (d *fakeDev) NegotiateBufferSize(b ...int) (int, error) {
	return 0, d.step("buffer", b)
}

func (d *fakeDev) Prepare() error {
	d.calls = append(d.calls, "prepare")
	d.prepared++
	return nil
}

func (d *fakeDev) Close()             { d.closed++ }
func (d *fakeDev) BytesPerFrame() int { return d.frame }

func (d *fakeDev) ring() (int, int, error) {
	d.calls = append(d.calls, "ring")
	return d.lo, d.hi, d.ringErr
}

// What is asked of the device, in order, as it always was for the clock and
// the Dot 2: channels, rate, format, period, buffer, each exactly one value,
// then Prepare. No ring is read from them: they have no floor. The Dot 3's
// routes are asked the same way in their own formats, and its ring is read
// back between the buffer and Prepare. A negotiation the device refuses ends
// there: the device is closed and Prepare is never reached.
func TestCommitCalls(t *testing.T) {
	for _, c := range []struct {
		name string
		f    devFormat
		want []string
	}{
		{"the clock", luna.devFormat(), []string{"channels [2]", "rate [48000]", "format [S32_LE]", "period [480]", "buffer [3840]", "prepare"}},
		{"the Dot 2", biscuit.devFormat(), []string{"channels [2]", "rate [48000]", "format [S16_LE]", "period [2048]", "buffer [8192]", "prepare"}},
		{"the Dot 3's speaker", donut.devFormat(), []string{"channels [2]", "rate [96000]", "format [S16_LE]", "period [2048]", "buffer [12288]", "ring", "prepare"}},
		{"the Dot 3's jack", donut.jack.dev, []string{"channels [2]", "rate [48000]", "format [S24_LE]", "period [1024]", "buffer [6144]", "ring", "prepare"}},
	} {
		d := &fakeDev{lo: c.f.buffer, hi: c.f.buffer, frame: c.f.sample * Channels}
		if err := commit(d, c.f); err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if !same(d.calls, c.want) {
			t.Errorf("%s: %v, want %v", c.name, d.calls, c.want)
		}
		if d.prepared != 1 || d.closed != 0 {
			t.Errorf("%s: prepared %d times, closed %d times", c.name, d.prepared, d.closed)
		}

		// refused at each step: the calls end there, the device is closed
		for _, refuse := range []string{"channels", "rate", "format", "period", "buffer"} {
			d := &fakeDev{lo: c.f.buffer, hi: c.f.buffer, frame: c.f.sample * Channels, refuse: refuse}
			if err := commit(d, c.f); err == nil {
				t.Fatalf("%s: %s refused and committed anyway", c.name, refuse)
			}
			at := 1 + indexPrefix(c.want, refuse+" ")
			if !same(d.calls, c.want[:at]) {
				t.Errorf("%s: %s refused, calls %v, want %v", c.name, refuse, d.calls, c.want[:at])
			}
			if d.prepared != 0 || d.closed != 1 {
				t.Errorf("%s: %s refused: prepared %d times, closed %d times", c.name, refuse, d.prepared, d.closed)
			}
		}
	}
}

// indexPrefix is where in s the entry that starts with p is, -1 without one.
func indexPrefix(s []string, p string) int {
	for i, x := range s {
		if strings.HasPrefix(x, p) {
			return i
		}
	}
	return -1
}

// The crash guard. A DL1 ring of 36 KB or less is SRAM the kernel panics
// clearing, so on the Dot 3 the buffer the negotiation ended on is proved
// before Prepare, the call that applies it: it must be the frames asked for,
// exactly, and over 36 KB at the device's frame size. A device that ends on
// anything else is refused: Prepare is never called, the device is closed.
func TestRingGuard(t *testing.T) {
	spk, jk := donut.devFormat(), donut.jack.dev
	for _, c := range []struct {
		name       string
		f          devFormat
		lo, hi     int
		frame      int
		ringErr    error
		wantCommit bool
		mentions   string
	}{
		{"the speaker's ring, as asked", spk, 12288, 12288, 4, nil, true, ""},
		{"the jack's ring, as asked", jk, 6144, 6144, 8, nil, true, ""},
		{"a smaller ring", spk, 4096, 4096, 4, nil, false, "4096-4096 frames, not 12288"},
		{"a larger ring", spk, 16384, 16384, 4, nil, false, "16384-16384 frames, not 12288"},
		{"the asked size inside a range", spk, 2048, 12288, 4, nil, false, "2048-12288 frames"},
		{"the jack's frames at the speaker's size", jk, 12288, 12288, 8, nil, false, "12288-12288 frames, not 6144"},
		{"the frames asked, narrower samples", spk, 12288, 12288, 2, nil, false, "24576 bytes"},
		{"the jack's frames asked, 16-bit frames", jk, 6144, 6144, 4, nil, false, "24576 bytes"},
		{"no frame size at all", spk, 12288, 12288, 0, nil, false, "0 bytes"},
		{"the ring cannot be read back", spk, 12288, 12288, 4, errors.New("moved"), false, "cannot be read back"},
		// the line itself, on a ring that would be asked for at that size:
		// 9216 frames of 4 bytes are exactly 36 KB, one frame more is over
		{"the 36 KB ring itself", devFormat{rate: 2 * Rate, format: alsa.S16_LE, sample: 2, period: 2048, buffer: 9216, ring: donutSRAM}, 9216, 9216, 4, nil, false, "36864 bytes"},
		{"one frame over 36 KB", devFormat{rate: 2 * Rate, format: alsa.S16_LE, sample: 2, period: 2048, buffer: 9217, ring: donutSRAM}, 9217, 9217, 4, nil, true, ""},
	} {
		d := &fakeDev{lo: c.lo, hi: c.hi, frame: c.frame, ringErr: c.ringErr}
		err := commit(d, c.f)
		if c.wantCommit {
			if err != nil || d.prepared != 1 || d.closed != 0 {
				t.Errorf("%s: %v, prepared %d times, closed %d times (want committed)", c.name, err, d.prepared, d.closed)
			}
			continue
		}
		if err == nil {
			t.Errorf("%s: committed", c.name)
		} else if !strings.Contains(err.Error(), c.mentions) {
			t.Errorf("%s: %q does not say %q", c.name, err, c.mentions)
		}
		if d.prepared != 0 || d.closed != 1 {
			t.Errorf("%s: Prepare %d times, closed %d times (want never, once)", c.name, d.prepared, d.closed)
		}
		if last := d.calls[len(d.calls)-1]; c.ringErr == nil && last != "ring" {
			t.Errorf("%s: the calls went past the guard: %v", c.name, d.calls)
		}
	}
	// a board without a floor is not asked for its ring at all
	d := &fakeDev{ringErr: errors.New("must not be called")}
	if err := commit(d, luna.devFormat()); err != nil || slices.Contains(d.calls, "ring") {
		t.Errorf("the clock: %v, calls %v", err, d.calls)
	}
}

// negotiatedRing reads the buffer size's interval out of the hw params
// yobert/alsa keeps, where Prepare takes them from: by name, so a library
// that moves it fails here instead of handing back a number that is not
// the ring.
func TestNegotiatedRing(t *testing.T) {
	if _, _, err := negotiatedRing(nil); !errors.Is(err, errNotOpen) {
		t.Errorf("no device: %v, want %v", err, errNotOpen)
	}
	d := &alsa.Device{}
	if lo, hi, err := negotiatedRing(d); err != nil || lo != 0 || hi != 0 {
		t.Errorf("a device before Open: %d-%d %v, want zeros", lo, hi, err)
	}
	// the places are the library's: Intervals[param - paramFirstInterval]
	poke(d, paramRate-paramFirstInterval, 48000, 96000)
	poke(d, paramPeriodSize-paramFirstInterval, 1024, 2048)
	if lo, hi, err := negotiatedRing(d); err != nil || lo != 0 || hi != 0 {
		t.Errorf("only the neighbours set: %d-%d %v, want the buffer's zeros", lo, hi, err)
	}
	poke(d, hwParamBufferSize, 12288, 12288)
	if lo, hi, err := negotiatedRing(d); err != nil || lo != 12288 || hi != 12288 {
		t.Errorf("the buffer size's interval: %d-%d %v, want 12288-12288", lo, hi, err)
	}
	poke(d, hwParamBufferSize, 4096, 16384)
	if lo, hi, err := negotiatedRing(d); err != nil || lo != 4096 || hi != 16384 {
		t.Errorf("a range: %d-%d %v, want 4096-16384", lo, hi, err)
	}
}

// The library's parameter numbers (its param.go): only to place the pokes.
const (
	paramFirstInterval = 8
	paramRate          = 11
	paramPeriodSize    = 13
)

// poke sets one interval of the device's hw params as the kernel's refine
// would write it back.
func poke(d *alsa.Device, i int, min, max uint32) {
	e := reflect.ValueOf(d).Elem().FieldByName("hwparams").FieldByName("Intervals").Index(i)
	w := reflect.NewAt(e.Type(), unsafe.Pointer(e.UnsafeAddr())).Elem()
	w.FieldByName("Min").SetUint(uint64(min))
	w.FieldByName("Max").SetUint(uint64(max))
}

// The hw_params line of the log takes its values whatever the file's layout.
func TestHwParamsText(t *testing.T) {
	for text, want := range map[string]string{
		"closed\n": "",
		"format: S16_LE\nrate: 96000\nchannels: 2\nperiod_size: 2048\nperiods: 6\nbuffer_size: 12288\nmsbits: 16\n": "format=S16_LE rate=96000 channels=2 period_size=2048 periods=6 buffer_size=12288",
		"format: S24_LE rate: 48000 (48000/1) channels: 2 buffer_size: 6144, period_size: 1024\nrate_num: 48000\n":  "format=S24_LE rate=48000 channels=2 buffer_size=6144 period_size=1024",
	} {
		if got := hwParamsText([]byte(text)); got != want {
			t.Errorf("%q: %q, want %q", text, got, want)
		}
	}
	if s := pcmHwParams(&alsa.Device{Path: "/dev/snd/pcmC0D6p"}); s != "" {
		t.Errorf("a hw_params without the card: %q", s)
	}
}

// ---- the route before the open, and the reopen on a plug change ----

// rig is an Output on the Dot 3's profile with fakes for what it touches,
// the card's mixer and the PCM. Both record into one list, in the order
// things happen: a control written, the PCM opened (in its format), the PCM
// closed.
type rig struct {
	o       *Output
	mu      sync.Mutex
	ev      []string
	at      []time.Time // each session's start (a mixer opened)
	fail    string      // the control whose write fails
	noMixer bool
	dev     *fakeDev // set: the open commits the parameters to it, as the real one does
	pcms    []*fakeStream
	// what the PCM answers the queue with (setQueue): frames, or an error
	queue    int
	queueErr error
}

func newRig(t *testing.T) *rig {
	t.Helper()
	r := &rig{}
	r.o = New(slog.New(slog.NewTextHandler(io.Discard, nil)))
	p := donut
	jack := *donut.jack // this rig's own: run wraps its watch to wait for it
	p.jack = &jack
	r.o.prof = p

	oldMixer, oldStream, oldPoll, oldPath := openDonutMixer, openStream, jackPoll, jackPath
	jackPath = filepath.Join(t.TempDir(), "state")
	t.Cleanup(func() { openDonutMixer, openStream, jackPoll, jackPath = oldMixer, oldStream, oldPoll, oldPath })
	openDonutMixer, openStream = r.mixer, r.open
	jackPoll = 20 * time.Millisecond
	r.plug(false)
	return r
}

func (r *rig) log(s string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ev = append(r.ev, s)
}

func (r *rig) events() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]string(nil), r.ev...)
}

func (r *rig) clears() {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.ev = nil
}

func (r *rig) setFail(name string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.fail = name
}

func (r *rig) setDev(d *fakeDev) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.dev = d
}

func (r *rig) streams() []*fakeStream {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]*fakeStream(nil), r.pcms...)
}

func (r *rig) attempts() []time.Time {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]time.Time(nil), r.at...)
}

// plug writes the jack's switch: something plugged in, or not.
func (r *rig) plug(on bool) {
	s := "0\n"
	if on {
		s = "1\n"
	}
	if err := os.WriteFile(jackPath, []byte(s), 0o600); err != nil {
		panic(err)
	}
}

func (r *rig) mixer() (routeMixer, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.at = append(r.at, time.Now())
	if r.noMixer {
		return nil, errors.New("no mixer on this machine")
	}
	return &rigMixer{r: r, fail: r.fail}, nil
}

func (r *rig) open(_ *Output, _ profile, f devFormat) (playback, error) {
	r.mu.Lock()
	dev := r.dev
	r.mu.Unlock()
	if dev != nil {
		if err := commit(dev, f); err != nil {
			return nil, err
		}
	}
	r.log("open " + f.format.String() + " " + strconv.Itoa(f.rate))
	s := &fakeStream{r: r, f: f}
	r.mu.Lock()
	r.pcms = append(r.pcms, s)
	r.mu.Unlock()
	return s, nil
}

// run runs Run until stop returns, and has waited by then for everything
// Run started (the jack's watch can outlive Run by a poll: nothing of this
// Output's is left to touch the seams the next rig sets).
func (r *rig) run() (stop func()) {
	watched := make(chan struct{})
	j := *r.o.prof.jack
	j.watch = func(o *Output, ctx context.Context) {
		defer close(watched)
		o.watchDonutJack(ctx)
	}
	r.o.prof.jack = &j
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_ = r.o.Run(ctx)
	}()
	return func() {
		cancel()
		<-done
		<-watched
	}
}

// waitUntil polls the events until yes says so.
func (r *rig) waitUntil(t *testing.T, yes func() bool) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if yes() {
			return
		}
		time.Sleep(2 * time.Millisecond)
	}
	t.Fatalf("timed out; the events so far:\n%s", strings.Join(r.events(), "\n"))
}

// rigMixer is the card's mixer: every write is recorded, a control's read
// back finds nothing.
type rigMixer struct {
	r    *rig
	fail string
}

func (m *rigMixer) SetInt(name string, v int64) error { return m.write(name, strconv.FormatInt(v, 10)) }
func (m *rigMixer) SetEnum(name, item string) error   { return m.write(name, item) }

func (m *rigMixer) write(name, v string) error {
	if name == m.fail {
		return errors.New("refused: " + name)
	}
	m.r.log(name + "=" + v)
	return nil
}

func (m *rigMixer) Find(string) (alsactl.Control, error) {
	return alsactl.Control{}, errors.New("no such control")
}

func (m *rigMixer) GetEnum(string) (string, error) { return "", errors.New("not an enum") }
func (m *rigMixer) GetInt(string) (int64, error)   { return 0, errors.New("not an int") }
func (m *rigMixer) Close() error                   { return nil }

// fakeStream is the session's PCM: it checks each write against the format
// it was opened in and counts them.
type fakeStream struct {
	r      *rig
	f      devFormat
	writes atomic.Int32
}

func (s *fakeStream) write(out []byte, frames int) error {
	if want := s.f.period; frames != want || len(out) != want*Channels*s.f.sample {
		s.r.log(fmt.Sprintf("bad write: %d frames in %d bytes, want %d in %d", frames, len(out), want, want*Channels*s.f.sample))
	}
	s.writes.Add(1)
	time.Sleep(200 * time.Microsecond) // the real write blocks for a period
	return nil
}

func (s *fakeStream) xrun(err error) error { return err }
func (s *fakeStream) close()               { s.r.log("close") }

// delay is the rig's scripted answer (setQueue): the device's queue.
func (s *fakeStream) delay() (int, error) {
	s.r.mu.Lock()
	d, err := s.r.queue, s.r.queueErr
	s.r.mu.Unlock()
	return d, err
}

// setQueue scripts what the PCM says when asked for its queue: frames
// ahead of the next write, or the error.
func (r *rig) setQueue(frames int, err error) {
	r.mu.Lock()
	r.queue, r.queueErr = frames, err
	r.mu.Unlock()
}

// The Dot 3's route step, before every open (techo5 paths_donut.go's
// sequences, in its order). First the init, once a Run; on the speaker its
// back end (the amplifier's I2S alone) and its path; on the jack the
// amplifier's digital volume to zero before anything else, then both back
// ends and the jack's path; leaving the jack, its path comes down first.
func TestDonutRoute(t *testing.T) {
	r := newRig(t)
	o := r.o
	init := []string{"LINEOUT Ext Amp Switch=0", "HP Ext Amp Switch=0", "O03 I05 Switch=1", "O04 I06 Switch=1", "O03 I07 Switch=0", "O04 I08 Switch=0"}
	speaker := []string{
		"O03 I05 Switch=1", "O04 I06 Switch=1", "INT ADDA O03_O04 Switch=0", "I2S O03_O04 Switch=1",
		"Audio Amp Playback Volume=0", "PCM Playback Volume=255", "DAC Playback Volume=16", "LINEOUT Mux=VOICE_AMP", "HPOUT Mux=OPEN",
	}
	jack := []string{
		"PCM Playback Volume=0", "O03 I05 Switch=1", "O04 I06 Switch=1", "INT ADDA O03_O04 Switch=1", "I2S O03_O04 Switch=1",
		"Audio Amp Playback Volume=7", "PCM Playback Volume=0", "LINEOUT Mux=OPEN", "HPOUT Mux=AUDIO_AMP",
	}

	f, err := o.donutRoute()
	if err != nil || f != donut.devFormat() || o.OnJack() || !o.routed || !o.routeUp {
		t.Fatalf("the first route: %v (format %+v, on jack %v, routed %v, routeUp %v)", err, f, o.OnJack(), o.routed, o.routeUp)
	}
	if ev := r.events(); !same(ev, slices.Concat(init, speaker)) {
		t.Fatalf("the first route wrote %v", ev)
	}

	r.plug(true)
	r.clears()
	if f, err = o.donutRoute(); err != nil || f != donut.jack.dev || !o.OnJack() {
		t.Fatalf("plugged: %v (format %+v, on jack %v)", err, f, o.OnJack())
	}
	if ev := r.events(); !same(ev, jack) {
		t.Errorf("the jack's route wrote %v", ev)
	}

	r.plug(false)
	r.clears()
	if f, err = o.donutRoute(); err != nil || f != donut.devFormat() || o.OnJack() {
		t.Fatalf("unplugged: %v (format %+v, on jack %v)", err, f, o.OnJack())
	}
	if ev := r.events(); ev[0] != "HPOUT Mux=OPEN" || !same(ev[1:], speaker) {
		t.Errorf("leaving the jack wrote %v, want the jack's path off first, then the speaker's", ev)
	}

	// a back end that cannot be written: nothing to open, the route as it was
	r.plug(true)
	r.clears()
	r.setFail("INT ADDA O03_O04 Switch")
	if f, err := o.donutRoute(); err == nil || f != (devFormat{}) || o.OnJack() {
		t.Errorf("a back end refused: %v, format %+v, on jack %v", err, f, o.OnJack())
	}
	if ev := r.events(); !same(ev, jack[:3]) {
		t.Errorf("a back end refused, the writes went on: %v", ev)
	}

	// a path's write that fails is not fatal: the device opens, fed either way
	r.clears()
	r.setFail("HPOUT Mux")
	if f, err := o.donutRoute(); err != nil || f != donut.jack.dev || !o.OnJack() {
		t.Errorf("a path write refused: %v, format %+v, on jack %v", err, f, o.OnJack())
	}
	if ev := r.events(); !same(ev, jack[:len(jack)-1]) {
		t.Errorf("a path write refused, the writes: %v", ev)
	}

	// without the mixer there is no route, so nothing to open
	r.clears()
	r.mu.Lock()
	r.noMixer = true
	r.mu.Unlock()
	if f, err := o.donutRoute(); err == nil || f != (devFormat{}) || len(r.events()) != 0 {
		t.Errorf("no mixer: %v, format %+v, events %v", err, f, r.events())
	}
}

// The session opens the PCM only after the route is on, in the route's
// format, and every write is a device period in it.
func TestDonutOpenOrder(t *testing.T) {
	r := newRig(t)
	o := r.o
	init := []string{"LINEOUT Ext Amp Switch=0", "HP Ext Amp Switch=0", "O03 I05 Switch=1", "O04 I06 Switch=1", "O03 I07 Switch=0", "O04 I08 Switch=0"}
	speaker := []string{
		"O03 I05 Switch=1", "O04 I06 Switch=1", "INT ADDA O03_O04 Switch=0", "I2S O03_O04 Switch=1",
		"Audio Amp Playback Volume=0", "PCM Playback Volume=255", "DAC Playback Volume=16", "LINEOUT Mux=VOICE_AMP", "HPOUT Mux=OPEN",
	}
	jack := []string{
		"PCM Playback Volume=0", "O03 I05 Switch=1", "O04 I06 Switch=1", "INT ADDA O03_O04 Switch=1", "I2S O03_O04 Switch=1",
		"Audio Amp Playback Volume=7", "PCM Playback Volume=0", "LINEOUT Mux=OPEN", "HPOUT Mux=AUDIO_AMP",
	}
	session := func() {
		ctx, cancel := context.WithCancel(context.Background())
		done := make(chan error, 1)
		go func() { done <- o.session(ctx, func(time.Time, []byte) {}) }()
		n := len(r.streams())
		r.waitUntil(t, func() bool {
			s := r.streams()
			return len(s) == n+1 && s[n].writes.Load() >= 3
		})
		if !o.Open() {
			t.Error("the stream is not open while the session runs")
		}
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Fatalf("the session ended with %v, want ctx's error", err)
		}
		if o.Open() {
			t.Error("the stream is open after the session ended")
		}
	}

	session()
	ev := r.events()
	i := index(ev, "open S16_LE 96000")
	if i < 0 || !same(ev[:i], slices.Concat(init, speaker)) {
		t.Fatalf("the speaker's session: %v", ev)
	}
	if ev[i+1] != "close" || len(ev) != i+2 {
		t.Errorf("after the open came %v, want the close", ev[i+1:])
	}
	if s := r.streams()[0]; s.f != donut.devFormat() || o.up == nil || o.OnJack() {
		t.Errorf("opened in %+v (upsampler %v, on jack %v)", s.f, o.up != nil, o.OnJack())
	}

	r.plug(true)
	r.clears()
	session()
	ev = r.events()
	i = index(ev, "open S24_LE 48000")
	if i < 0 || !same(ev[:i], jack) || ev[0] != "PCM Playback Volume=0" {
		t.Fatalf("the jack's session: %v", ev)
	}
	if ev[i+1] != "close" || len(ev) != i+2 {
		t.Errorf("after the open came %v, want the close", ev[i+1:])
	}
	if s := r.streams()[1]; s.f != donut.jack.dev || !o.OnJack() {
		t.Errorf("opened in %+v (on jack %v)", s.f, o.OnJack())
	}
}

// A plug change while the speaker plays: the PCM is closed before a write of
// the jack's route, and the device opens again in the jack's format (48 kHz
// S24_LE); unplugged, the same back (96 kHz S16_LE), the jack's path taken
// down first. The jack's back end is never written while a stream is open,
// so it never joins one at 96 kHz, and the speaker never gets a 48 kHz one.
// A bounce (one poll plugged) is not a plug.
func TestDonutPlugChange(t *testing.T) {
	r := newRig(t)
	stop := r.run()
	defer stop()
	o := r.o
	playing := func(n int) bool {
		s := r.streams()
		return len(s) == n && s[n-1].writes.Load() >= 3
	}
	r.waitUntil(t, func() bool { return playing(1) })

	// a bounce is not a plug: the switch must hold for jackHold polls
	r.plug(true)
	time.Sleep(10 * time.Millisecond)
	r.plug(false)
	time.Sleep(150 * time.Millisecond)
	if n := len(r.streams()); n != 1 {
		t.Fatalf("a bounce reopened the PCM %d times", n-1)
	}

	r.plug(true)
	r.waitUntil(t, func() bool { return playing(2) })
	if !o.OnJack() {
		t.Error("playing through the jack, OnJack says no")
	}
	r.plug(false)
	r.waitUntil(t, func() bool { return playing(3) })
	if o.OnJack() {
		t.Error("back on the speaker, OnJack still says the jack")
	}
	stop()
	ev := r.events()
	init := []string{"LINEOUT Ext Amp Switch=0", "HP Ext Amp Switch=0", "O03 I05 Switch=1", "O04 I06 Switch=1", "O03 I07 Switch=0", "O04 I08 Switch=0"}
	speaker := []string{
		"O03 I05 Switch=1", "O04 I06 Switch=1", "INT ADDA O03_O04 Switch=0", "I2S O03_O04 Switch=1",
		"Audio Amp Playback Volume=0", "PCM Playback Volume=255", "DAC Playback Volume=16", "LINEOUT Mux=VOICE_AMP", "HPOUT Mux=OPEN",
	}
	jack := []string{
		"PCM Playback Volume=0", "O03 I05 Switch=1", "O04 I06 Switch=1", "INT ADDA O03_O04 Switch=1", "I2S O03_O04 Switch=1",
		"Audio Amp Playback Volume=7", "PCM Playback Volume=0", "LINEOUT Mux=OPEN", "HPOUT Mux=AUDIO_AMP",
	}
	var opens []int
	for i, e := range ev {
		if strings.HasPrefix(e, "open ") {
			opens = append(opens, i)
		}
	}
	if len(opens) != 3 {
		t.Fatalf("%d opens in %v", len(opens), ev)
	}
	if want := []string{"open S16_LE 96000", "open S24_LE 48000", "open S16_LE 96000"}; !same(pick(ev, opens), want) {
		t.Errorf("opened in %v, want %v", pick(ev, opens), want)
	}
	// each PCM is closed before anything of the next route is written
	for _, i := range opens {
		if ev[i+1] != "close" {
			t.Errorf("after %q comes %q: the PCM must be closed first", ev[i], ev[i+1])
		}
	}
	if !same(ev[:opens[0]], slices.Concat(init, speaker)) {
		t.Errorf("before the first open: %v", ev[:opens[0]])
	}
	if !same(ev[opens[0]+2:opens[1]], jack) {
		t.Errorf("to the jack: %v", ev[opens[0]+2:opens[1]])
	}
	if !same(ev[opens[1]+2:opens[2]], append([]string{"HPOUT Mux=OPEN"}, speaker...)) {
		t.Errorf("back to the speaker: %v", ev[opens[1]+2:opens[2]])
	}
	if len(ev) != opens[2]+2 || ev[opens[2]+1] != "close" {
		t.Errorf("after the last open: %v", ev[opens[2]:])
	}
	for i, want := range []devFormat{donut.devFormat(), donut.jack.dev, donut.devFormat()} {
		if got := r.streams()[i].f; got != want {
			t.Errorf("session %d opened in %+v, want %+v", i, got, want)
		}
	}
}

func pick(s []string, at []int) []string {
	var out []string
	for _, i := range at {
		out = append(out, s[i])
	}
	return out
}

// When the open cannot have its route, or its ring is refused, nothing is
// opened, and Run tries again no sooner than reopenWait: never a tight loop.
func TestDonutOpenRefusedPace(t *testing.T) {
	for _, c := range []struct {
		name string
		set  func(r *rig)
	}{
		{"no mixer", func(r *rig) {
			r.mu.Lock()
			r.noMixer = true
			r.mu.Unlock()
		}},
		{"a back end's write refused", func(r *rig) { r.setFail("I2S O03_O04 Switch") }},
		{"the ring refused", func(r *rig) { r.setDev(&fakeDev{lo: 4096, hi: 4096, frame: 4}) }},
	} {
		var buf bytes.Buffer
		r := newRig(t)
		r.o.Log = slog.New(slog.NewTextHandler(&buf, nil))
		c.set(r)
		stop := r.run()
		time.Sleep(5*reopenWait + 60*time.Millisecond)
		stop()

		if n := len(r.streams()); n != 0 {
			t.Errorf("%s: a PCM was opened %d time(s)", c.name, n)
		}
		at := r.attempts()
		if len(at) < 4 || len(at) > 7 {
			t.Errorf("%s: %d attempts in %v", c.name, len(at), 5*reopenWait+60*time.Millisecond)
		}
		for i := 1; i < len(at); i++ {
			if d := at[i].Sub(at[i-1]); d < reopenWait-40*time.Millisecond {
				t.Errorf("%s: attempts %v apart, sooner than %v", c.name, d, reopenWait)
			}
		}
		// one line per attempt, saying why
		if n := strings.Count(buf.String(), "playback session ended, reopening"); n != len(at) {
			t.Errorf("%s: %d attempts, %d log lines:\n%s", c.name, len(at), n, buf.String())
		}
		switch c.name {
		case "no mixer":
			if !strings.Contains(buf.String(), "speaker mixer") {
				t.Errorf("%s: the mixer's failure is not logged", c.name)
			}
		case "the ring refused":
			dev := r.dev
			if dev.prepared != 0 || dev.closed != len(at) {
				t.Errorf("%s: Prepare %d times, closed %d times for %d attempts", c.name, dev.prepared, dev.closed, len(at))
			}
			if !strings.Contains(buf.String(), "4096-4096 frames, not 12288") {
				t.Errorf("%s: the refusal is not in the log:\n%s", c.name, buf.String())
			}
		}
	}
}

// ---- the encodes ----

// The speaker: 1024 mixed frames become 2048 device frames, mono (left and
// right averaged) in S16. The samples at the even places are the mix's own,
// as the Dot 2's encode would write them; those between are the filter's,
// where a sine is between its neighbours. The loopback gets the mono mix at
// Rate, as before the upsampling.
func TestDonutEncodeSpeaker(t *testing.T) {
	o := donutOutput()
	n := donut.mixPeriod()
	if n != 1024 {
		t.Fatalf("a mix step is %d frames, want 1024", n)
	}
	if o.encode(make([]float32, n*Channels), make([]byte, 2*n*Channels*2), make([]byte, n*Channels*4)) {
		t.Fatal("silence is sound")
	}
	mix := make([]float32, n*Channels)
	for i := 0; i < n; i++ {
		mix[2*i] = float32(math.Sin(2*math.Pi*1000*float64(i)/Rate)) * 0.8
		mix[2*i+1] = 0.1
	}
	ref := append([]float32(nil), mix...)
	dot2 := make([]byte, n*Channels*2) // the Dot 2's own mono S16 of the same mix, at Rate
	encodeMono16(ref, dot2, make([]byte, n*Channels*4))

	out := make([]byte, 2*n*Channels*2)
	lb := make([]byte, n*Channels*4)
	if !o.encode(mix, out, lb) {
		t.Fatal("a sine is not sound")
	}
	if o.up == nil {
		t.Fatal("the speaker's encode did not go through the upsampler")
	}
	for j := 0; j < 2*n; j++ {
		l, r := int16(binary.LittleEndian.Uint16(out[4*j:])), int16(binary.LittleEndian.Uint16(out[4*j+2:]))
		if l != r {
			t.Fatalf("frame %d is not mono: %d %d", j, l, r)
		}
	}
	for i := 0; i < n; i++ {
		m := (clip(ref[2*i]) + clip(ref[2*i+1])) / 2
		if mix[2*i] != m || mix[2*i+1] != m {
			t.Fatalf("frame %d of the mix is not the mono average: %v %v (want %v)", i, mix[2*i], mix[2*i+1], m)
		}
		if binary.LittleEndian.Uint32(lb[8*i:]) != math.Float32bits(m) || binary.LittleEndian.Uint32(lb[8*i+4:]) != math.Float32bits(m) {
			t.Errorf("the loopback's frame %d is not the mono mix", i)
		}
	}
	// n input frames are 2n output frames: frame 2(i+upHalf) carries input
	// i's own sample (the filter's centre tap is unity to 2e-5), as the Dot
	// 2 would write it; the frame after it the half-band's sample between
	// input i and i+1, which for a sine is the sine's own value there. The
	// first upM inputs still reach into the silent history before the
	// stream, so they are left out.
	for i := upM; i+upHalf < n; i++ {
		f := 2 * (i + upHalf)
		want := int16(binary.LittleEndian.Uint16(dot2[4*i:]))
		if got := int16(binary.LittleEndian.Uint16(out[4*f:])); got-want > 1 || want-got > 1 {
			t.Fatalf("frame %d: the mix's own sample %d, the Dot 2's %d", f, got, want)
		}
		x := (float64(i) + 0.5) / Rate
		want = int16((float64(math.Sin(2*math.Pi*1000*x))*0.8 + 0.1) / 2 * 32767)
		if got := int16(binary.LittleEndian.Uint16(out[4*f+4:])); got-want > 2 || want-got > 2 {
			t.Fatalf("frame %d: between two samples %d, the sine's own there %d", f+1, got, want)
		}
	}
	// what counts as sound is what the Dot 2's counts
	quiet := []float32{1e-6, -1e-6}
	if o.encode(quiet, make([]byte, 8), make([]byte, 16)) {
		t.Error("below the floor counts as sound")
	}
	cancelled := []float32{0.5, -0.5}
	if !o.encode(cancelled, make([]byte, 8), make([]byte, 16)) {
		t.Error("a pair that cancels to silence on one speaker is still sound, as on the Dot 2")
	}
}

// The jack: S24_LE, 24 bits in the low three bytes of a 32-bit
// little-endian container and the fourth the sign; stereo, or the mono mix
// where the line out is set to Mono; full scale symmetric as the Dot 2's
// S16 (+1 is 0x007FFFFF, so -1 is 0xFF800001).
func TestDonutEncodeJack(t *testing.T) {
	mix := []float32{1, -1, 2, -2, 0.5, -0.5, 0.25, 0.75, 1e-6, -1e-6}
	out, lb := make([]byte, len(mix)*4), make([]byte, len(mix)*4)
	if !encodeStereo24(mix, out, lb) {
		t.Error("sound not seen")
	}
	want := []uint32{0x007FFFFF, 0xFF800001, 0x007FFFFF, 0xFF800001, 0x003FFFFF, 0xFFC00001, 0x001FFFFF, 0x005FFFFF, 0x00000008, 0xFFFFFFF8}
	for i, w := range want {
		if got := binary.LittleEndian.Uint32(out[4*i:]); got != w {
			t.Errorf("stereo sample %d: %#08x, want %#08x", i, got, w)
		}
	}
	// +1 is the three low bytes full and the sign byte zero
	if b := out[:4]; b[0] != 0xff || b[1] != 0xff || b[2] != 0x7f || b[3] != 0x00 {
		t.Errorf("+1 as bytes: %v, want ff ff 7f 00", b)
	}
	if b := out[4:8]; b[3] != 0xff {
		t.Errorf("-1's sign byte: %v", b)
	}
	// the mix is clipped in place, and the loopback is it as float32 (the
	// tiny ones are 8 in 24 bits, where 16 bits round them to 0)
	for i, s := range []float32{1, -1, 1, -1, 0.5, -0.5, 0.25, 0.75, 1e-6, -1e-6} {
		if mix[i] != s || binary.LittleEndian.Uint32(lb[4*i:]) != math.Float32bits(s) {
			t.Errorf("sample %d: the mix is %v, the loopback %#08x, want %v", i, mix[i], binary.LittleEndian.Uint32(lb[4*i:]), s)
		}
	}
	if encodeStereo24([]float32{1e-6, -1e-6}, make([]byte, 8), make([]byte, 8)) {
		t.Error("below the floor counts as sound")
	}

	mono := []float32{0.5, -0.25, 2, 2}
	if !encodeMono24(mono, out, lb) {
		t.Error("sound not seen")
	}
	for i, w := range []uint32{0x000FFFFF, 0x000FFFFF, 0x007FFFFF, 0x007FFFFF} {
		if got := binary.LittleEndian.Uint32(out[4*i:]); got != w {
			t.Errorf("mono sample %d: %#08x, want %#08x", i, got, w)
		}
	}
	for i := 0; i < len(mono); i += 2 {
		if mono[i] != mono[i+1] || binary.LittleEndian.Uint32(lb[4*i:]) != math.Float32bits(mono[i]) {
			t.Errorf("mono frame %d: %v %v", i/2, mono[i], mono[i+1])
		}
	}
	if encodeMono24([]float32{1e-6, 1e-6}, make([]byte, 8), make([]byte, 16)) {
		t.Error("below the floor counts as sound")
	}
}

// The route and the line out's Mono setting pick the encode, each in its
// route's device format: the speaker's 2x S16, the jack's stereo S24_LE,
// and on the jack with Mono the mono mix in S24_LE.
func TestDonutEncodeRoutes(t *testing.T) {
	o := donutOutput()
	// the speaker: 64 frames of 0.125 become 128 S16 frames, each with its
	// sample on both channels; input i's own sample is in frame 2(i+upHalf)
	// (the filter's start from silence is before it)
	const frames = 64
	mix := make([]float32, frames*Channels)
	for i := range mix {
		mix[i] = 0.125
	}
	mix[0], mix[1] = 0.5, -0.25 // averages to the same 0.125
	out, lb := make([]byte, 2*frames*Channels*2), make([]byte, frames*Channels*4)
	o.encode(mix, out, lb)
	if o.up == nil {
		t.Fatal("the speaker did not encode through the upsampler")
	}
	if l, r := int16(binary.LittleEndian.Uint16(out[8*upHalf:])), int16(binary.LittleEndian.Uint16(out[8*upHalf+2:])); l != 4095 || r != 4095 {
		t.Errorf("the speaker's own sample of 0.125: %d %d, want 4095", l, r)
	}
	if binary.LittleEndian.Uint32(lb) != math.Float32bits(0.125) || mix[0] != 0.125 || mix[1] != 0.125 {
		t.Errorf("the speaker's loopback frame: %v, mix %v", binary.LittleEndian.Uint32(lb), mix)
	}

	s24 := func(out []byte) [2]uint32 {
		return [2]uint32{binary.LittleEndian.Uint32(out), binary.LittleEndian.Uint32(out[4:])}
	}
	o.onJack.Store(true)
	out = make([]byte, 8)
	o.encode([]float32{0.5, -0.25}, out, lb)
	if got := s24(out); got != [2]uint32{0x003FFFFF, 0xFFE00001} {
		t.Errorf("on the jack, stereo: %#08x %#08x", got[0], got[1])
	}
	o.SetJackMono(true)
	mix = []float32{0.5, -0.25}
	o.encode(mix, out, lb)
	if got := s24(out); got != [2]uint32{0x000FFFFF, 0x000FFFFF} || mix[0] != 0.125 || mix[1] != 0.125 {
		t.Errorf("on the jack, Mono: %#08x %#08x, mix %v", got[0], got[1], mix)
	}
	o.SetJackMono(false)
	o.onJack.Store(false)
	o.up = nil
	mix = make([]float32, frames*2)
	for i := range mix {
		mix[i] = 0.125
	}
	out = make([]byte, 2*frames*Channels*2)
	o.encode(mix, out, lb)
	if o.up == nil {
		t.Error("back on the speaker: no upsampler")
	}
	if l, r := int16(binary.LittleEndian.Uint16(out[8*upHalf:])), int16(binary.LittleEndian.Uint16(out[8*upHalf+2:])); l != 4095 || r != 4095 {
		t.Errorf("back on the speaker: %d %d, want the S16 pair of 0.125", l, r)
	}
}

// The Dot 3's volume curves (techo5 dotCurves): step k is at volume k/30,
// the ends are mute and unity, and they never fall. The speaker's low end is
// its own (-55 dB at the first step, where the Dot 2's is -33); the jack
// takes the same curve (its amplifier at 7 matches the levels).
func TestDonutCurves(t *testing.T) {
	for _, c := range []struct {
		name          string
		curve         *[31]float64
		gain          func(float32) float32
		first, halfDB float64
	}{
		{"speaker", &donutSpeakerCurve, donutSpeakerGain, -55, -9},
		{"jack", &donutJackCurve, donutJackGain, -55, -9},
	} {
		if c.gain(0) != 0 || c.gain(-1) != 0 {
			t.Errorf("%s: 0 is not mute", c.name)
		}
		if g := c.gain(1); math.Abs(float64(g)-1) > 1e-6 {
			t.Errorf("%s: 1 -> %v", c.name, g)
		}
		if g := c.gain(1.5); math.Abs(float64(g)-1) > 1e-6 {
			t.Errorf("%s: above 1 -> %v", c.name, g)
		}
		for k := 1; k < 30; k++ {
			want := math.Pow(10, c.curve[k]/20)
			if got := c.gain(float32(k) / 30); math.Abs(float64(got)-want) > 2e-6*want {
				t.Errorf("%s: step %d: %v, want %v (%v dB)", c.name, k, got, want, c.curve[k])
			}
		}
		if c.curve[0] >= c.curve[1] || c.curve[1] != c.first || c.curve[30] != 0 {
			t.Errorf("%s: the ends of the curve: %v %v %v", c.name, c.curve[0], c.curve[1], c.curve[30])
		}
		prev := float32(0)
		for i := 0; i <= 100; i++ {
			g := c.gain(float32(i) / 100)
			if g < prev {
				t.Errorf("%s: falls at %d", c.name, i)
			}
			prev = g
		}
		if db := 20 * math.Log10(float64(c.gain(0.5))); math.Abs(db-c.halfDB) > 1e-4 {
			t.Errorf("%s: half volume is %v dB, want %v", c.name, db, c.halfDB)
		}
	}
	// the headphones take the speaker's curve (the amplifier at 7 makes up
	// the rest): half volume sounds about the same on both (by ear)
	if donutSpeakerCurve[29] != -0.25 || donutSpeakerCurve[12] != -14 || donutJackCurve != donutSpeakerCurve {
		t.Errorf("speaker steps 13 and 30: %v %v; the jack's curve is not the speaker's", donutSpeakerCurve[12], donutSpeakerCurve[29])
	}
	if donut.curve(0.5) != donutSpeakerGain(0.5) || donut.jack.curve(0.5) != donutJackGain(0.5) {
		t.Error("the profile's routes do not take their own curves")
	}
	o := donutOutput()
	if o.curve()(0.5) != donutSpeakerGain(0.5) {
		t.Error("a new Output does not play through the speaker")
	}
	o.onJack.Store(true)
	if o.curve()(0.5) != donutJackGain(0.5) {
		t.Error("on the jack the jack's curve")
	}
}

// ---- the upsampler ----

// bessel is the Kaiser window's I0, as the resamplers compute it.
func bessel(x float64) float64 {
	s, t := 1.0, 1.0
	for k := 1; k < 30; k++ {
		t *= (x / 2) / float64(k)
		s += t * t
	}
	return s
}

// halfBand is the alarm copies' design (web.HalfBand24): a Kaiser-windowed
// sinc, 65 taps, beta 7.86, unity gain at DC; here doubled, as the
// zero-stuffed signal carries half the amplitude.
func halfBand() (float32, [upHalf]float32) {
	const n, beta = 2*upM + 1, 7.86
	h := make([]float64, n)
	for i := range h {
		u := float64(i - upM)
		s := 0.5
		if u != 0 {
			s = math.Sin(math.Pi*u/2) / (math.Pi * u)
		}
		x := 2*float64(i)/float64(n-1) - 1
		h[i] = s * bessel(beta*math.Sqrt(1-x*x)) / bessel(beta)
	}
	gain := h[upM]
	for k := 0; k < upHalf; k++ {
		gain += 2 * h[upM+2*k+1]
	}
	var odd [upHalf]float32
	for k := range odd {
		odd[k] = float32(2 * h[upM+2*k+1] / gain)
	}
	return float32(2 * h[upM] / gain), odd
}

// response is the upsampler's gain, in dB, for an input tone of f Hz: the
// half-band's response at f on the 96 kHz rate, over the 2 the doubled taps
// give (the stuffed copy of the tone has half the amplitude).
func response(f float64) float64 {
	h := float64(upCentre)
	for k, t := range upOdd {
		h += 2 * float64(t) * math.Cos(2*math.Pi*f*float64(2*k+1)/96000)
	}
	return 20 * math.Log10(math.Abs(h/2)+1e-30)
}

// The taps are that design, exactly; from them, unity gain at DC, flat to
// 20 kHz, -6 dB at the 24 kHz corner and 60 dB down from 27.7 kHz.
func TestUp2Taps(t *testing.T) {
	centre, odd := halfBand()
	if upCentre != centre || upOdd != odd {
		t.Fatalf("the taps are not the alarm copies' half-band doubled: centre %v (design %v), taps %v (design %v)", upCentre, centre, upOdd, odd)
	}
	if db := response(0); math.Abs(db) > 1e-3 {
		t.Errorf("gain at DC %v dB", db)
	}
	for f := 100.0; f <= 20000; f += 100 {
		if db := math.Abs(response(f)); db > 0.05 {
			t.Errorf("gain at %v Hz %v dB", f, db)
		}
	}
	// -6 dB at the corner (the centre tap is unity to 2e-5: 6.020 dB)
	if db := response(24000); math.Abs(db+6.02) > 0.01 {
		t.Errorf("gain at the corner %v dB, want -6", db)
	}
	for f := 27700.0; f < 48000; f += 100 {
		if db := response(f); db > -60 {
			t.Errorf("gain at %v Hz %v dB: the stopband is not 60 dB down from 27.7 kHz", f, db)
		}
	}
	if db := response(47000); db > -85 {
		t.Errorf("the image at 47 kHz is only %v dB down", -db)
	}
}

// run feeds mono frames x to the upsampler a period at a time and hands
// back the S16 samples it wrote (a frame carries its sample twice: the
// first channel is taken).
func run(u *up2, x []float32, period int) []int16 {
	var out []int16
	mix := make([]float32, period*Channels)
	for at := 0; at < len(x); at += period {
		n := min(period, len(x)-at)
		for i := 0; i < n; i++ {
			mix[2*i], mix[2*i+1] = x[at+i], x[at+i]
		}
		buf := make([]byte, 2*n*Channels*2)
		u.encode(mix[:n*Channels], buf, make([]byte, n*Channels*4))
		for j := 0; j < 2*n; j++ {
			l, r := int16(binary.LittleEndian.Uint16(buf[4*j:])), int16(binary.LittleEndian.Uint16(buf[4*j+2:]))
			if l != r {
				panic(fmt.Sprintf("frame %d is not mono: %d %d", j, l, r))
			}
			out = append(out, l)
		}
	}
	return out
}

// The impulse response is the filter's: the centre at unity, and around it
// the odd taps in symmetric pairs at the odd offsets, nothing at the even
// ones (linear phase: every output is as far from its neighbours as the
// rest).
func TestUp2Impulse(t *testing.T) {
	const period = 1024
	x := make([]float32, 2*period)
	x[300] = 1
	y := run(newUp2(period), x, period)
	c := 2 * (300 + upHalf) // the impulse's own frame in the output
	if y[c] != 32767 {
		t.Fatalf("the centre sample is %d, want 32767", y[c])
	}
	for d := 1; d <= 2*upM; d++ {
		if y[c-d] != y[c+d] {
			t.Fatalf("the response is not symmetric at %d: %d and %d", d, y[c-d], y[c+d])
		}
		if d%2 == 0 && y[c+d] != 0 {
			t.Fatalf("an even offset %d is not zero: %d", d, y[c+d])
		}
	}
	// the first pair is the first tap, and the taps fall off from there
	if int(y[c+1]) != int(s16(upOdd[0])) || int(y[c+3]) != int(s16(upOdd[1])) {
		t.Errorf("the taps at offsets 1 and 3: %d %d, want %v %v", y[c+1], y[c+3], s16(upOdd[0]), s16(upOdd[1]))
	}
	for i := range y {
		if i < c-2*upM || i > c+2*upM {
			if y[i] != 0 {
				t.Fatalf("the response reaches sample %d with %d", i, y[i])
			}
		}
	}
}

// A constant stays constant: the same in every period, the same across the
// period boundaries (the history is kept, not restarted), to within the
// last bit.
func TestUp2Constant(t *testing.T) {
	const period = 1024
	x := make([]float32, 5*period)
	for i := range x {
		x[i] = 0.25
	}
	y := run(newUp2(period), x, period)
	want := 0.25 * 32767
	// the stream's first 4*upHalf frames are the filter's start from the
	// silent history before it (its reach is upM inputs, each two frames);
	// from there every sample is the constant
	for i, s := range y[4*upHalf:] {
		if d := float64(s) - want; d > 1 || d < -1 {
			t.Fatalf("sample %d is %d, want %v", i+4*upHalf, s, want)
		}
	}
	// after the first period's start every period is the first one's end
	first := append([]int16(nil), y[2*period:4*period]...)
	for p := 2; p < 5; p++ {
		if got := y[2*p*period : 2*(p+1)*period]; !slices.Equal(got, first) {
			t.Fatalf("period %d differs from the periods before it: %v ... %v", p, got[:4], first[:4])
		}
	}
}

// The state is kept from one period to the next: a stream fed a period at a
// time is the same stream as fed whole, so nothing clicks at a boundary.
func TestUp2AcrossPeriods(t *testing.T) {
	const period = 1024
	x := make([]float32, 3*period)
	for i := range x {
		x[i] = float32(math.Sin(2*math.Pi*3000*float64(i)/Rate))*0.6 + float32(i%97)/300
	}
	whole := run(newUp2(3*period), x, 3*period)
	pieces := run(newUp2(period), x, period)
	if !slices.Equal(whole, pieces) {
		for i := range whole {
			if whole[i] != pieces[i] {
				t.Fatalf("sample %d: %d fed whole, %d a period at a time", i, whole[i], pieces[i])
			}
		}
	}
	// an output that needs a longer period than before starts over from silence, and says so by its length
	u := newUp2(period)
	long := make([]float32, 4*period*Channels)
	u.encode(long, make([]byte, 2*4*period*Channels*2), make([]byte, 4*period*Channels*4))
	if len(u.x) != upHist+4*period {
		t.Errorf("the history is %d long, want %d", len(u.x), upHist+4*period)
	}
}

// level is the RMS amplitude of the tone at f in s (S16 samples at rate),
// over a whole number of its cycles (Goertzel).
func level(s []int16, rate, f int) float64 {
	cycle := rate / gcd(rate, f) // samples a whole number of cycles takes
	n := len(s) / cycle * cycle
	w := 2 * math.Pi * float64(f) / float64(rate)
	c := 2 * math.Cos(w)
	var z1, z2 float64
	for i := 0; i < n; i++ {
		z0 := float64(s[i]) + c*z1 - z2
		z2, z1 = z1, z0
	}
	power := z1*z1 + z2*z2 - c*z1*z2 // |X|^2; a sine of amplitude A gives A*n/2
	return math.Sqrt(power) * math.Sqrt2 / (float64(n) * 32767)
}

func gcd(a, b int) int {
	for b != 0 {
		a, b = b, a%b
	}
	return a
}

// A 1 kHz sine keeps its level through the upsampler (within 0.1 dB) and its
// image at 47 kHz is 60 dB down or further (the stopband above 24 kHz).
func TestUp2Sine(t *testing.T) {
	const period, secs = 1024, 1.05
	in := make([]float32, int(Rate*secs))
	for i := range in {
		in[i] = float32(math.Sin(2*math.Pi*1000*float64(i)/Rate)) * 0.5
	}
	// what the mix hands the speaker: the mono average of a stereo pair
	x := make([]float32, len(in))
	for i := range x {
		x[i] = in[i]
	}
	y := run(newUp2(period), x, period)
	// past the first period (the fade-in from silence), 1 s of output: 1000
	// cycles of 1 kHz and 47000 of 47 kHz, both whole
	s := y[2*period : 2*period+96000]
	tone := level(s, 96000, 1000)
	image := level(s, 96000, 47000)
	if db := 20 * math.Log10(tone/(0.5/math.Sqrt2)); db > 0.1 || db < -0.1 {
		t.Errorf("the 1 kHz tone's level moved %v dB", db)
	}
	if db := 20 * math.Log10(image/tone); db > -60 {
		t.Errorf("the image at 47 kHz is %v dB below the tone, want 60 or more", -db)
	}
	// nothing else was added in the band above: the loudest of a few probes
	for _, f := range []int{28000, 33000, 41000} {
		if db := 20 * math.Log10(level(s, 96000, f)/tone); db > -60 {
			t.Errorf("%d kHz is %v dB below the tone", f/1000, -db)
		}
	}
}
