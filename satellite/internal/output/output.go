// Package output owns the speaker (hw:0,2 on the Lenovo clock, hw:0,23 on the
// Echo Dot 2, hw:0,6 on the Echo Dot 3, hw:0,0 on the Smart Clock with Alexa).
// It mixes any number of sources,
// writes continuously (silence when idle, so the AEC reference never stops)
// and serves the Cast mixer-service loopback that iot_audio_capture uses as
// its echo-cancellation reference (abstract socket @/tmp/mixer-service). What
// differs between the devices is in one profile per board (luna here, dot.go,
// donut.go, iris.go); a profile with no device opens nothing at all.
package output

import (
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
	"os"
	"os/exec"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"github.com/yobert/alsa"
	"golang.org/x/sys/unix"

	"lenovo-satellite/internal/board"
)

const (
	Rate     = 48000
	Channels = 2

	// The clock's device: hw:0,2 takes 10 ms periods, 80 ms buffered.
	period       = 480
	bufferFrames = period * 8

	// The amp hisses quietly whenever it is powered, so it is switched off
	// after ampIdle of digital silence and back on with the first sound.
	// Switching is pop-free (docs/notes.md, 2026-11-12e). The sound that
	// wakes it is still a full buffer (80 ms) away from the speaker; ampWarm
	// periods of extra silence can be put in front of it if the amp turns
	// out to need longer than that.
	ampIdle   = 10 * time.Second
	ampWarm   = 6    // periods (10 ms each)
	ampSilent = 1e-5 // below 16-bit resolution
)

// profile is the playback hardware of one board. The clock's is the code as
// it always ran; the Dot's (dot.go) differs in every field but Rate and
// Channels.
type profile struct {
	name   string // "hw:0,2", "hw:0,23"
	device int    // the playback device on card 0
	format alsa.FormatType
	sample int // bytes per sample
	period int // frames the device takes a write (a mix step: mix if set)
	buffer int // frames the device buffers
	// rate is the device's sample rate where it is not Rate (the Dot 3's
	// speaker: 2*Rate, the mix upsampled); the mix is Rate on every board.
	// ring is the floor under which its ring in bytes is not opened (the
	// Dot 3's, donut.go); 0: neither.
	rate, ring int
	// mix is the frames a mix step where they are not the device's period
	// (the Dot 3 mixes the same time on both its routes); 0: period
	mix int
	// mono: one speaker; left and right are averaged into both channels
	mono bool
	// curve maps the master volume (0-1) to a gain
	curve func(float32) float32
	// gate: the amp is switched off after ampIdle of silence (ampLoop)
	gate bool
	// routeFirst puts the board's route on before every open and says the
	// device format of the output in use (the Dot 3: its two routes differ
	// in rate, format and ring, donut.go). nil: the device opens in the
	// profile's format (devFormat).
	routeFirst func(o *Output) (devFormat, error)
	// setup prepares the path once the device is open (the Dot's mixer); it
	// runs once per Run, not again on a reopen (see keepOpen)
	setup func(o *Output) error
	// upsample: the device runs at 2*Rate and the speaker's encode goes
	// through the upsampler, whose state lives in the Output (donut.go)
	upsample bool
	// keepOpen: an xrun is recovered on the open PCM (RecoverPCM) and the
	// stream goes on; the device is closed and reopened only when that
	// fails, without the route again. false (the clock): a write error ends
	// the session and Run opens the device again, as it always did.
	keepOpen bool
	// encode clips the mix to [-1,1] in place and writes it to out in the
	// device's format and to lb as float32; it says whether anything above
	// ampSilent is in it. nil where the speaker encodes through the
	// upsampler (Output.encode).
	encode func(mix []float32, out, lb []byte) bool
	// jack: the board's headphone jack (the Dot's line out), nil without
	// one. While the route is the jack (Output.onJack), its curve and
	// encode replace the speaker's; watch follows the plug from Run.
	jack *jackRoute
}

// devFormat is the PCM's format: what the device is negotiated as and
// written in. The clock's and the Dot 2's is their profile's own (profile.
// devFormat); the Dot 3's two routes each have theirs (donut.go).
type devFormat struct {
	rate   int // samples a second
	format alsa.FormatType
	sample int // bytes per sample
	period int // frames a write
	buffer int // frames in the ring
	// ring: the ring must be over this many bytes (the Dot 3: 36 KB or less
	// is SRAM the kernel crashes clearing). 0: not checked.
	ring int
}

// devFormat is the device format of the profile's own route (at Rate unless
// the profile says another rate).
func (p profile) devFormat() devFormat {
	rate := p.rate
	if rate == 0 {
		rate = Rate
	}
	return devFormat{rate: rate, format: p.format, sample: p.sample, period: p.period, buffer: p.buffer, ring: p.ring}
}

// String is what a session asks the device for, as the log says it when the
// device refuses.
func (f devFormat) String() string {
	return fmt.Sprintf("%s %d Hz, %d ch, period %d, buffer %d", f.format, f.rate, Channels, f.period, f.buffer)
}

// mixPeriod is the frames a mix step: the device's period, or the board's
// own where the device runs at another rate.
func (p profile) mixPeriod() int {
	if p.mix != 0 {
		return p.mix
	}
	return p.period
}

// latency is how long the ring is: the device's frames at the device's rate.
func (f devFormat) latency() time.Duration {
	return time.Duration(f.buffer) * time.Second / time.Duration(f.rate)
}

// jackRoute is what changes while a board plays through its jack.
type jackRoute struct {
	curve  func(float32) float32
	encode func(mix []float32, out, lb []byte) bool
	watch  func(o *Output, ctx context.Context)
	// mono is the mono mix for the jack where its format is not the
	// speaker's (the Dot 3's S24_LE jack); nil: the speaker's own encode
	// plays it, as on the Dot 2.
	mono func(mix []float32, out, lb []byte) bool
	// dev is the jack's device format where it differs from the speaker's
	// (zero: the speaker's). reopen: the routes cannot share a stream (the
	// Dot 3: the jack's codec refuses 96 kHz, the speaker's amplifier
	// 48 kHz), so a plug change closes the PCM before a write of the other
	// route and opens it again in that route's format.
	dev    devFormat
	reopen bool
}

// luna is the Lenovo Smart Clock's device: S32_LE, hw:0,2, the amp gated
// through amixer, volume squared ("rough perceptual curve").
var luna = profile{
	name:   "hw:0,2",
	device: 2,
	format: alsa.S32_LE,
	sample: 4,
	period: period,
	buffer: bufferFrames,
	curve:  func(v float32) float32 { return v * v },
	gate:   true,
	encode: func(mix []float32, out, lb []byte) bool {
		sound := false
		for i, s := range mix {
			if s > 1 {
				s = 1
			} else if s < -1 {
				s = -1
			}
			if s > ampSilent || s < -ampSilent {
				sound = true
			}
			mix[i] = s
			binary.LittleEndian.PutUint32(out[i*4:], uint32(int32(float64(s)*2147483647)))
			binary.LittleEndian.PutUint32(lb[i*4:], math.Float32bits(s))
		}
		return sound
	},
}

// latency is how long a sample handed to the mixer takes to reach the
// speaker: the device's ring at the device's rate (on the Dot 3 both routes'
// rings are as long, donut_test.go).
func (p profile) latency() time.Duration { return p.devFormat().latency() }

// profileFor is the playback hardware of a board: the Dot 2's, the Dot 3's,
// the Smart Clock with Alexa's (iris.go), else the clock's.
func profileFor(k board.Kind) profile {
	switch k {
	case board.Biscuit:
		return biscuit
	case board.Donut:
		return donut
	case board.Iris:
		return iris
	}
	return luna
}

// none reports a board without a playback device: the name is what a
// session logs for its device, so a device has one.
func (p profile) none() bool { return p.name == "" }

// Latency is how long a sample handed to the mixer takes to reach the
// speaker (the ALSA buffer), for scheduling synchronised playback.
func Latency() time.Duration { return profileFor(board.Current()).latency() }

// Source produces interleaved stereo float32 samples at 48 kHz. Read must not
// block: return 0 with ok=true when nothing is ready yet (an underrun plays as
// silence), and ok=false once the source is finished.
type Source interface {
	Read(dst []float32) (n int, ok bool)
}

// TimedSource is a Source that schedules its samples itself: ReadAt gets
// the time dst[0] will be heard, measured from the device's queue.
type TimedSource interface {
	Source
	ReadAt(dst []float32, audible time.Time) (n int, ok bool)
}

// Voice is one playing source.
type Voice struct {
	src     Source
	gain    float32
	group   string
	done    chan struct{}
	stopped bool
}

// Done is closed when the voice has finished or was stopped.
func (v *Voice) Done() <-chan struct{} { return v.done }

type Output struct {
	Log  *slog.Logger
	prof profile // the board's playback hardware (New)

	mu        sync.Mutex
	voices    []*Voice
	volume    float32
	groupGain map[string]float32

	lbMu      sync.Mutex
	lbClients []*lbClient

	// recent loudness per group, stamped with when it reaches the speaker
	lvMu   sync.Mutex
	levels map[string]*levelRing

	// tap records what is sent to the speaker (echo canceller experiments)
	mixSums   map[string]float64 // mixPeriod scratch (playback loop only)
	mixVoices []*Voice
	tapMu     sync.Mutex
	tap       []float32
	tapLeft   int
	tapDone   func([]float32)

	// ref receives every period of the mix as it goes to the speaker (the
	// local echo canceller's reference); nil when unused
	ref atomic.Pointer[func([]float32)]

	ampWant atomic.Bool
	ampKick chan struct{}

	// xruns counts the write errors the playback recovered from or reopened
	// after (Xruns). started is when the last session opened the device,
	// xrunAt the recent xruns (a burst means the device does not start: the
	// session is given up); routeUp: the board's setup ran in this Run
	xruns   atomic.Uint64
	started time.Time
	xrunAt  []time.Time
	routeUp bool
	// open: a playback session holds the device (from "playback open" to
	// the session's end). Open() tells it; halo's boot health asks.
	open atomic.Bool

	// The Dot's route (dot.go): pathMu orders the mixer writes of the
	// setup and of the jack switches; routed: the setup wrote a route
	// (pathMu); onJack: the route is the jack, so the mix takes the jack's
	// curve and encode (read lock-free by the playback loop).
	pathMu sync.Mutex
	routed bool
	onJack atomic.Bool
	// jackMono: the jack plays the mono mix (the line out's Mono setting)
	jackMono atomic.Bool
	// The Dot 3 (donut.go): up is the speaker's upsampler, made per PCM
	// by the playback thread; reroute is the jack's switch asking for the
	// other output, which ends the session so that the PCM is closed before
	// the other route is written (set under pathMu, read by the loop).
	up      *up2
	reroute atomic.Bool
}

// SetJackMono chooses the mono mix (both channels mixed into each side) or
// stereo for the jack; it applies from the next period.
func (o *Output) SetJackMono(mono bool) {
	if o != nil {
		o.jackMono.Store(mono)
	}
}

// JackMono reports the SetJackMono choice.
func (o *Output) JackMono() bool { return o != nil && o.jackMono.Load() }

// OnJack reports whether the sound goes out of the headphone jack (the
// Dot's line out) rather than the speaker.
func (o *Output) OnJack() bool {
	if o == nil {
		return false
	}
	return o.onJack.Load()
}

// curve is the volume curve of the route in use.
func (o *Output) curve() func(float32) float32 {
	if o.prof.jack != nil && o.onJack.Load() {
		return o.prof.jack.curve
	}
	return o.prof.curve
}

// encode writes this period's mix to out in the route's device format and
// to lb as float32 at Rate, clipping the mix in place, and says whether
// anything above ampSilent is in it: on the jack the jack's own (stereo),
// or the mono mix where the line out is set to mono; on the speaker the
// speaker's, through the upsampler where the board has one (the Dot 3).
// Called by the playback thread.
func (o *Output) encode(mix []float32, out, lb []byte) bool {
	if o.prof.jack != nil && o.onJack.Load() {
		if !o.jackMono.Load() {
			return o.prof.jack.encode(mix, out, lb)
		}
		if o.prof.jack.mono != nil {
			return o.prof.jack.mono(mix, out, lb)
		}
		// the Dot 2: the speaker's own encode plays the mono mix
	}
	if o.prof.upsample {
		if o.up == nil { // before the first PCM: the session makes one
			o.up = newUp2(len(mix) / Channels)
		}
		return o.up.encode(mix, out, lb)
	}
	return o.prof.encode(mix, out, lb)
}

// Open reports whether the playback stream is open right now (a session
// running). False before the first session, between a failed session and
// its reopen, and for a nil Output (no speaker).
func (o *Output) Open() bool {
	if o == nil {
		return false
	}
	return o.open.Load()
}

// Xruns is how many playback xruns (write errors) this Run has seen,
// recovered on the open device or not.
func (o *Output) Xruns() uint64 {
	if o == nil { // no speaker (tests, a failed start)
		return 0
	}
	return o.xruns.Load()
}

const (
	// startGrace: a session that ends sooner never ran (the device did not
	// start); its reopen sets the route up again, as the clock's reopen
	// always did.
	startGrace = 10 * time.Second
	// xrunBurst xruns within xrunWindow on the open device: given up, the
	// device is reopened (the stream cannot be kept running this way).
	xrunBurst, xrunWindow = 5, 10 * time.Second
)

// setAmp asks for the amp to be powered or not; ampLoop does the switching so
// the playback thread never waits for it. Nothing to ask on a board that
// never gates (the Dot's amp stays on).
func (o *Output) setAmp(on bool) {
	if !o.prof.gate {
		return
	}
	o.ampWant.Store(on)
	select {
	case o.ampKick <- struct{}{}:
	default:
	}
}

func (o *Output) ampLoop(ctx context.Context) {
	on := true // Run powered it
	for {
		select {
		case <-ctx.Done():
			return
		case <-o.ampKick:
		}
		for want := o.ampWant.Load(); want != on; want = o.ampWant.Load() {
			val := "off"
			if want {
				val = "on"
			}
			if err := exec.Command("amixer", "-c0", "cset", "name=Dummy Power", val).Run(); err != nil {
				o.Log.Warn("amp power switch failed", "to", val, "err", err)
			} else {
				o.Log.Debug("amp power", "to", val)
			}
			on = want
		}
	}
}

// SetReference registers fn to receive each period of the mix (48 kHz stereo
// float, after volume and clipping) right after it is written to the speaker;
// nil stops it. fn runs on the playback thread and must not block.
func (o *Output) SetReference(fn func(mix []float32)) {
	if fn == nil {
		o.ref.Store(nil)
		return
	}
	o.ref.Store(&fn)
}

// Tap records the next d of the mix exactly as it goes to the speaker
// (48 kHz stereo float, after volume and clipping) and hands it to done.
func (o *Output) Tap(d time.Duration, done func(samples []float32)) {
	o.tapMu.Lock()
	n := int(d.Seconds()*Rate) * Channels
	// allocated here: growing it in tapWrite copied megabytes on the playback loop
	o.tap, o.tapLeft, o.tapDone = make([]float32, 0, n), n, done
	o.tapMu.Unlock()
}

func (o *Output) tapWrite(mix []float32) {
	o.tapMu.Lock()
	if o.tapLeft <= 0 {
		o.tapMu.Unlock()
		return
	}
	n := min(len(mix), o.tapLeft)
	o.tap = append(o.tap, mix[:n]...)
	o.tapLeft -= n
	var done func([]float32)
	var got []float32
	if o.tapLeft == 0 {
		done, got, o.tap, o.tapDone = o.tapDone, o.tap, nil, nil
	}
	o.tapMu.Unlock()
	if done != nil {
		go done(got)
	}
}

// levelRing holds the RMS of the last periods of one group (before the volume,
// so a quiet setting still has a level), with the time each becomes audible.
type levelRing struct {
	at  [64]time.Time
	rms [64]float32
	n   int
}

// Level is the loudest RMS (0-1) of a group's sound that reaches the speaker
// between from and to; 0 when nothing of the group played then.
func (o *Output) Level(group string, from, to time.Time) float32 {
	o.lvMu.Lock()
	defer o.lvMu.Unlock()
	r := o.levels[group]
	if r == nil {
		return 0
	}
	var m float32
	for i := range r.at {
		if t := r.at[i]; !t.Before(from) && !t.After(to) {
			m = max(m, r.rms[i])
		}
	}
	return m
}

// mixPeriod mixes one period of every voice into mix and records each group's
// level as audible at the given time: that is also when a voice that
// schedules itself (TimedSource) plays dst[0].
func (o *Output) mixPeriod(mix, tmp []float32, audible time.Time) {
	for i := range mix {
		mix[i] = 0
	}
	// reused between periods: no allocations on the real-time loop
	if o.mixSums == nil {
		o.mixSums = map[string]float64{}
	}
	sums := o.mixSums
	clear(sums)
	o.mu.Lock()
	vol := o.curve()(o.volume)
	o.mixVoices = append(o.mixVoices[:0], o.voices...)
	for _, v := range o.mixVoices {
		var n int
		var ok bool
		switch src := v.src.(type) {
		case TimedSource:
			n, ok = src.ReadAt(tmp, audible)
		default:
			n, ok = src.Read(tmp)
		}
		g := v.gain * vol
		if gg, has := o.groupGain[v.group]; has {
			g *= gg
		}
		var sq float64
		for i := 0; i < n; i++ {
			mix[i] += tmp[i] * g
			x := float64(tmp[i] * v.gain)
			sq += x * x
		}
		sums[v.group] += sq
		if !ok {
			o.remove(v)
		}
	}
	o.mu.Unlock()
	o.lvMu.Lock()
	if o.levels == nil {
		o.levels = map[string]*levelRing{}
	}
	for g, sq := range sums {
		r := o.levels[g]
		if r == nil {
			r = &levelRing{}
			o.levels[g] = r
		}
		i := r.n % len(r.at)
		r.at[i], r.rms[i] = audible, float32(math.Sqrt(sq/float64(len(mix))))
		r.n++
	}
	o.lvMu.Unlock()
}

func New(log *slog.Logger) *Output {
	return &Output{Log: log, prof: profileFor(board.Current()), volume: 0.5, groupGain: map[string]float32{}, ampKick: make(chan struct{}, 1)}
}

// SetVolume sets the master volume (0-1, applied with a perceptual curve).
func (o *Output) SetVolume(v float32) {
	o.mu.Lock()
	o.volume = v
	o.mu.Unlock()
}

// SetGroupGain scales every voice in a group (used for ducking media).
func (o *Output) SetGroupGain(group string, g float32) {
	o.mu.Lock()
	o.groupGain[group] = g
	o.mu.Unlock()
}

// Play starts a source in the given group ("media", "voice", "alert"...).
// On a board without a playback device the voice ends at once: nothing
// would ever mix it. A stream fed into it (a Buffer: TTS, an announcement)
// is aborted too, so its writer returns at once instead of blocking on a
// full buffer until its own timeout.
func (o *Output) Play(src Source, gain float32, group string) *Voice {
	v := &Voice{src: src, gain: gain, group: group, done: make(chan struct{})}
	if o.prof.none() {
		if b, ok := src.(*Buffer); ok {
			b.Abort()
		}
		v.stopped = true
		close(v.done)
		return v
	}
	o.mu.Lock()
	o.voices = append(o.voices, v)
	o.mu.Unlock()
	return v
}

// Stop ends a voice early.
func (o *Output) Stop(v *Voice) {
	if v == nil {
		return
	}
	o.mu.Lock()
	defer o.mu.Unlock()
	o.remove(v)
}

// StopGroup ends every voice in a group.
func (o *Output) StopGroup(group string) {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, v := range append([]*Voice(nil), o.voices...) {
		if v.group == group {
			o.remove(v)
		}
	}
}

// Busy reports whether any voice in the group is playing.
func (o *Output) Busy(group string) bool {
	o.mu.Lock()
	defer o.mu.Unlock()
	for _, v := range o.voices {
		if v.group == group {
			return true
		}
	}
	return false
}

// Voices is how many voices play in the group.
func (o *Output) Voices(group string) int {
	o.mu.Lock()
	defer o.mu.Unlock()
	n := 0
	for _, v := range o.voices {
		if v.group == group {
			n++
		}
	}
	return n
}

// Mix mixes one period into dst as the playback loop does, without the
// device: voices end here as they would at the speaker (tests, offline
// rendering). dst holds period*Channels samples.
func (o *Output) Mix(dst []float32) {
	o.mixPeriod(dst, make([]float32, len(dst)), time.Now())
}

func (o *Output) remove(v *Voice) {
	for i, x := range o.voices {
		if x == v {
			// slices.Delete clears the freed slot: the append idiom left the
			// last voice in the array past len, and with it its source (an
			// announcement's 5 s buffer, 1.9 MB) until the next sound was
			// played; seen as a step in a soak's RSS (2026-12-08)
			o.voices = slices.Delete(o.voices, i, i+1)
			if !v.stopped {
				v.stopped = true
				close(v.done)
			}
			return
		}
	}
}

// Run opens the device and plays until ctx is done. On a board without a
// playback device it opens nothing, says so once and waits: no session to
// fail, so no reopen loop.
func (o *Output) Run(ctx context.Context) error {
	if o.prof.none() {
		o.Log.Info("speaker: this board has no playback device")
		<-ctx.Done()
		return ctx.Err()
	}
	if o.prof.gate {
		if err := exec.Command("amixer", "-c0", "cset", "name=Dummy Power", "on").Run(); err != nil {
			o.Log.Warn("amp power on failed", "err", err)
		}
		o.ampWant.Store(true)
		go o.ampLoop(ctx)
	}
	ln, err := net.Listen("unix", mixerSocket)
	if err != nil {
		return fmt.Errorf("mixer-service socket: %w", err)
	}
	go o.acceptLoopback(ctx, ln)
	defer ln.Close()
	if o.prof.jack != nil && o.prof.jack.watch != nil {
		go o.prof.jack.watch(o, ctx)
	}

	type lbItem struct {
		at  time.Time
		msg []byte
	}
	lbq := make(chan lbItem, 512)
	go func() {
		for it := range lbq {
			time.Sleep(time.Until(it.at))
			o.sendLoopback(it.msg)
		}
	}()
	defer close(lbq)

	// The device is reopened after any write error a session could not
	// recover from (the clock's: an underrun leaves it in a state
	// yobert/alsa cannot re-prepare), so playback problems never stop the
	// daemon. Every reopen waits reopenWait: never a tight loop, whatever
	// ended the session (the Dot 3's ring guard included, donut.go). A device
	// another program holds (EBUSY at the open: the stock player on a board
	// clockd is new on) is waited for quietly instead: said once, then a try
	// every busyWait with nothing in the log until it is clockd's.
	busy := false
	for ctx.Err() == nil {
		err := o.session(ctx, func(at time.Time, msg []byte) {
			select {
			case lbq <- lbItem{at: at, msg: msg}:
			default: // pacer is behind; drop rather than block playback
			}
		})
		if ctx.Err() != nil {
			break
		}
		wait, isBusy := reopenWait, errors.Is(err, unix.EBUSY)
		switch {
		case errors.Is(err, errReroute):
			o.Log.Info("playback: the output changed, opening the device again in its format")
		case isBusy:
			if busy {
				o.Log.Debug("playback: the device is still another program's, waiting", "err", err)
			} else {
				o.Log.Warn("playback: another program holds the device, waiting for it", "device", o.prof.name, "err", err)
			}
			wait = busyWait
		default:
			o.Log.Warn("playback session ended, reopening", "err", err)
		}
		busy = isBusy
		select {
		case <-ctx.Done():
		case <-time.After(wait):
		}
	}
	return ctx.Err()
}

// reopenWait is how long Run waits between a session's end and the next
// open.
const reopenWait = 200 * time.Millisecond

// busyWait is how long Run waits between two tries on a device another
// program holds; a variable for the tests.
var busyWait = 2 * time.Second

// errReroute ends a session because the board's jack switch asked for the
// other output (the Dot 3): the next session writes that route after this
// one's PCM is closed, and opens the device in its format (donut.go).
var errReroute = errors.New("the jack's switch moved: the device opens again for the other output")

func (o *Output) session(ctx context.Context, loopback func(time.Time, []byte)) error {
	// Keep the real-time loop on its own OS thread with a raised priority so
	// HTTP fetches, decoding and GC on other threads cannot starve it.
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := unix.Setpriority(unix.PRIO_PROCESS, unix.Gettid(), -15); err != nil {
		o.Log.Debug("raise playback priority", "err", err)
	}
	// Real-time scheduling on top: with the microphone processing and a music
	// stream running, nice -15 alone still underran the 80 ms buffer every
	// 5-30 s. The loop blocks in ALSA writes, so it can't hog a core.
	if err := RealtimeThread(40); err != nil {
		o.Log.Debug("real-time playback", "err", err)
	}

	p := o.prof
	// f is the device format of the route in use: the profile's own, or,
	// where a board's routes differ (the Dot 3), the one its route step
	// picks once it has put that route on, before anything is opened.
	f := p.devFormat()
	if p.routeFirst != nil {
		var err error
		if f, err = p.routeFirst(o); err != nil {
			return err
		}
	}
	s, err := openStream(o, p, f)
	if err != nil {
		return err
	}
	defer s.close()
	defer o.open.Store(false)
	o.open.Store(true)
	o.Log.Info("playback open", "device", p.name, "format", f.format.String(), "rate", f.rate,
		"channels", Channels, "period", f.period, "buffer", f.buffer, "latency_ms", f.latency().Milliseconds())

	latency := f.latency()
	// frames is what a mix step mixes (Rate); the device takes f.period
	// frames a write: the same time, more where the device runs faster
	frames := p.mixPeriod()
	mix := make([]float32, frames*Channels)
	tmp := make([]float32, frames*Channels)
	out := make([]byte, f.period*Channels*f.sample)
	lb := make([]byte, frames*Channels*4)
	// the Dot 3's speaker: its upsampler is made for this PCM, so no filter
	// state of the stream before is heard at the reopen (donut.go)
	o.up = nil
	if p.upsample {
		o.up = newUp2(frames)
	}
	// write hands one period to the device; an xrun on a board that keeps
	// its PCM is recovered on the open device and the period written again
	write := func(out []byte) error {
		err := s.write(out, f.period)
		if err == nil || ctx.Err() != nil {
			return err
		}
		if err := s.xrun(err); err != nil {
			return err
		}
		return s.write(out, f.period)
	}
	// everything that follows the speaker (tap, echo reference, loopback) gets
	// every period written, silence included, so their timing never shifts
	emit := func(mix []float32, out, lb []byte) error {
		if err := write(out); err != nil {
			return err
		}
		o.tapWrite(mix)
		if fn := o.ref.Load(); fn != nil {
			(*fn)(mix)
		}
		if o.hasLoopback() {
			loopback(time.Now().Add(latency), audioMsg(monoUs()+latency.Microseconds(), lb))
		}
		return nil
	}
	var zmix []float32
	var zout []byte
	if ampWarm > 0 && p.gate {
		zmix, zout = make([]float32, frames*Channels), make([]byte, f.period*Channels*f.sample)
	}
	o.setAmp(true) // a session that failed may have left it off
	ampOn, quiet := true, 0
	idlePeriods := int(ampIdle / (time.Second * time.Duration(frames) / Rate))
	// Each mix step is scheduled by the device's queue: when its first
	// sample is heard is measured before the step, not the ring taken as
	// full. Reported once, ~2 s in, by steps counted: no timer on this loop.
	q := &queueMeter{o: o, dev: s, rate: f.rate, limit: f.buffer + f.period, latency: latency}
	queueReport := int(2 * time.Second / (time.Second * time.Duration(frames) / Rate))
	steps := 0
	for ctx.Err() == nil {
		now := time.Now()
		o.mixPeriod(mix, tmp, q.audible(now))
		if steps++; steps == queueReport {
			queue := -1 // nothing measured
			if q.measured {
				queue = int(q.last / time.Millisecond)
			}
			o.Log.Info("playback queue", "queue_ms", queue, "latency_ms", latency.Milliseconds(), "fallbacks", q.fallbacks)
		}

		sound := o.encode(mix, out, lb)
		if p.gate {
			switch {
			case sound && !ampOn:
				ampOn, quiet = true, 0
				o.setAmp(true)
				for i := 0; i < ampWarm; i++ {
					if err := emit(zmix, zout, zout); err != nil {
						return err
					}
				}
			case sound:
				quiet = 0
			case ampOn:
				if quiet++; quiet >= idlePeriods {
					ampOn = false
					o.setAmp(false)
				}
			}
		}
		if err := emit(mix, out, lb); err != nil {
			return err
		}
		// the Dot 3: the jack's switch asked for the other output. Ending
		// here closes this PCM before a write of the other route, which
		// opens the device again in that route's format (donut.go).
		if p.jack != nil && p.jack.reopen && o.reroute.Load() {
			return errReroute
		}
	}
	return ctx.Err()
}

// queueMeter tells a session when the mix step it is about to mix is
// heard: now plus the frames the device still has queued (playback.
// delay, SNDRV_PCM_IOCTL_DELAY on the open PCM). The ring is not always
// full when a write returns: one that returns late (two periods went by)
// is followed by another at once, and the step mixed between them is
// heard a period sooner than "the full ring from now" says. A source that
// schedules by the clock alone then plays silence and skips (Sendspin on
// the Dot 3, 2026-12-13). Without a measurement, an error or a value that
// is not the queue, the ring is taken as full (latency), as every board
// was before: the first fallback of a session is logged with what the
// device said, the rest are counted.
type queueMeter struct {
	o         *Output
	dev       playback
	rate      int           // the device's frames a second
	limit     int           // frames over which a value is not the queue: the ring and a period
	latency   time.Duration // the fallback: the ring taken as full
	last      time.Duration // the last queue measured (measured)
	measured  bool
	fallbacks int
}

func (m *queueMeter) audible(now time.Time) time.Time {
	d, err := m.dev.delay()
	if err == nil && d >= 0 && d <= m.limit {
		m.last = time.Duration(d) * time.Second / time.Duration(m.rate) // as a Duration first: int is 32 bits on the Dots
		m.measured = true
		return now.Add(m.last)
	}
	m.fallbacks++
	if m.fallbacks == 1 {
		if err != nil {
			m.o.Log.Warn("playback queue not read: the ring is taken as full", "err", err, "latency_ms", m.latency.Milliseconds())
		} else {
			m.o.Log.Warn("playback queue out of the ring: the ring is taken as full", "frames", d, "limit", m.limit, "latency_ms", m.latency.Milliseconds())
		}
	}
	return now.Add(m.latency)
}

// route runs the board's setup (the Dot's speaker path) once the device is
// open: at the first session, and again when the previous session did not
// last startGrace (a start that failed: the reopen sets the path up as the
// clock's reopen always did). A session that ran, then ended in an xrun,
// is reopened with the mixer as it is: the amplifier never switches on a
// recovery.
func (o *Output) route() error {
	now := time.Now()
	ran := now.Sub(o.started)
	o.started = now
	if o.prof.setup == nil || (o.routeUp && ran >= startGrace) {
		return nil
	}
	if err := o.prof.setup(o); err != nil {
		return err
	}
	o.routeUp = true
	return nil
}

// recoverXrun handles a write error by the stream's ALSA state (its status
// file). On the clock (keepOpen false) the error ends the session and Run
// reopens the device, as it always did. On the Dot an xrun (XRUN, or
// SUSPENDED) is recovered on the open device and the stream goes on (the
// loop refills the ring: silence when nothing plays); a stream still RUNNING
// was not xrunned (the write was interrupted: it is written again); any
// other state, a burst of xruns (the device does not stay running), and a
// recovery that fails end the session, and the reopened device keeps its
// route. One INFO line per xrun, with the count.
func (o *Output) recoverXrun(dev *alsa.Device, err error) error {
	if !o.prof.keepOpen {
		return err
	}
	state, availMax := PCMStatus(dev)
	return o.recover(dev, err, state, availMax)
}

func (o *Output) recover(dev *alsa.Device, err error, state, availMax string) error {
	switch state {
	case "XRUN", "SUSPENDED":
		n := o.xruns.Add(1)
		now := time.Now()
		o.xrunAt = append(o.xrunAt, now)
		for len(o.xrunAt) > 0 && now.Sub(o.xrunAt[0]) > xrunWindow {
			o.xrunAt = o.xrunAt[1:]
		}
		if len(o.xrunAt) > xrunBurst {
			o.Log.Warn("playback xrun: too many in a row, reopening the device", "xruns", n, "count", len(o.xrunAt))
			return err
		}
		o.Log.Info("playback xrun: recovering on the open device", "xruns", n, "err", err, "state", state, "avail_max", availMax)
		if rerr := RecoverPCM(dev); rerr != nil {
			o.Log.Warn("playback xrun: prepare failed, reopening the device (route kept)", "xruns", n, "err", rerr)
			return err
		}
		return nil
	case "RUNNING":
		o.Log.Debug("playback: a write was interrupted, not an xrun", "err", err)
		return nil
	}
	o.Log.Warn("playback: write failed, reopening the device (route kept)", "err", err, "state", state)
	return err
}

// RealtimeThread switches the calling OS thread (runtime.LockOSThread first)
// to SCHED_FIFO at prio (1-99).
func RealtimeThread(prio int) error {
	return unix.SchedSetAttr(0, &unix.SchedAttr{Size: unix.SizeofSchedAttr, Policy: unix.SCHED_FIFO, Priority: uint32(prio)}, 0)
}

// openCards is the ALSA cards openDevice looks the device up in; a
// variable for the tests (no machine here has either board's card).
var openCards = alsa.OpenCards

// openDevice finds the profile's playback device on card 0, opens it and
// commits f to it (commit). A step that fails hands the cards and the
// device back: Run opens the device again every time a session ends, and a
// failure here that left them open would run the clock out of file
// descriptors in minutes. A device that refuses f says what it was asked for
// and what it offers instead (HWOffer): what the log needs the first time a
// board's parameters meet its hardware.
func openDevice(p profile, f devFormat) (*alsa.Device, []*alsa.Card, error) {
	cards, err := openCards()
	if err != nil {
		return nil, nil, err
	}
	for _, c := range cards {
		if c.Number != 0 {
			continue
		}
		ds, _ := c.Devices()
		for _, d := range ds {
			if d.Number != p.device || !d.Play {
				continue
			}
			if err := d.Open(); err != nil {
				alsa.CloseCards(cards)
				return nil, nil, err
			}
			offer := HWOffer(d)
			if err := commit(alsaDev{d}, f); err != nil {
				alsa.CloseCards(cards) // commit closed the device
				return nil, nil, fmt.Errorf("%s refuses %s: %w (the device offers %s)", p.name, f, err, offer)
			}
			return d, cards, nil
		}
	}
	alsa.CloseCards(cards)
	return nil, nil, fmt.Errorf("%s playback not found", p.name)
}

// pcmDev is an open PCM as commit needs it: yobert/alsa's Device (alsaDev),
// or a test's fake.
type pcmDev interface {
	NegotiateChannels(channels ...int) (int, error)
	NegotiateRate(rates ...int) (int, error)
	NegotiateFormat(formats ...alsa.FormatType) (alsa.FormatType, error)
	NegotiatePeriodSize(period_sizes ...int) (int, error)
	NegotiateBufferSize(buffer_sizes ...int) (int, error)
	Prepare() error
	Close()
	BytesPerFrame() int
	// ring is the buffer the negotiation ended on, in frames
	ring() (lo, hi int, err error)
}

// alsaDev is the library's device as pcmDev: its ring is where the library
// keeps the negotiated parameters (negotiatedRing, pcm.go).
type alsaDev struct{ *alsa.Device }

func (a alsaDev) ring() (int, int, error) { return negotiatedRing(a.Device) }

// commit asks the open device for f and commits the parameters to it: each
// negotiation pins its value (the library sets it and hands the set to the
// kernel's refine, which takes it or refuses it), and Prepare is the one
// call that applies them (SNDRV_PCM_IOCTL_HW_PARAMS; on the Dot 3 that is
// where the DL1 ring is allocated). So the ring is proved between the two
// (devFormat.checkRing), and a device that is refused is closed here,
// whatever refused it.
func commit(d pcmDev, f devFormat) error {
	fail := func(err error) error {
		d.Close()
		return err
	}
	if _, err := d.NegotiateChannels(Channels); err != nil {
		return fail(err)
	}
	if _, err := d.NegotiateRate(f.rate); err != nil {
		return fail(err)
	}
	if _, err := d.NegotiateFormat(f.format); err != nil {
		return fail(err)
	}
	if _, err := d.NegotiatePeriodSize(f.period); err != nil {
		return fail(err)
	}
	if _, err := d.NegotiateBufferSize(f.buffer); err != nil {
		return fail(err)
	}
	if err := f.checkRing(d); err != nil {
		return fail(err)
	}
	if err := d.Prepare(); err != nil {
		return fail(err)
	}
	return nil
}

// checkRing is the guard before the parameters are committed, on a board
// whose ring has a floor (ring, the Dot 3): the buffer the negotiation ended
// on must be the frames asked for, exactly, and over the floor in bytes at
// the device's frame size. Nothing is left to "nearest": a device that
// ends elsewhere is not committed to.
func (f devFormat) checkRing(d pcmDev) error {
	if f.ring <= 0 {
		return nil
	}
	lo, hi, err := d.ring()
	if err != nil {
		return fmt.Errorf("%s at %d Hz: the ring cannot be read back, parameters not committed: %w", f.format, f.rate, err)
	}
	if lo != f.buffer || hi != f.buffer {
		return fmt.Errorf("%s at %d Hz: the device's ring is %d-%d frames, not %d: parameters not committed", f.format, f.rate, lo, hi, f.buffer)
	}
	if b := f.buffer * d.BytesPerFrame(); b <= f.ring {
		return fmt.Errorf("%s at %d Hz: the ring would be %d bytes, %d or less is not opened: parameters not committed", f.format, f.rate, b, f.ring)
	}
	return nil
}

// playback is the session's open device: what the loop does on it between
// the open and the close. The real one is yobert/alsa's device behind the
// file the loop writes through (Output.openPlayback); a test fakes it.
type playback interface {
	// write hands frames of out, in the device's format, to the device
	write(out []byte, frames int) error
	// delay is how many frames the device still has to play of what was
	// written: the next write's first frame is heard after them
	delay() (frames int, err error)
	// xrun brings the stream back after a failed write, or hands the error
	// back (recoverXrun)
	xrun(err error) error
	close()
}

// openStream opens the device for a session and readies it for the loop; a
// variable for the tests (no machine here has the boards' cards).
var openStream = (*Output).openPlayback

// openPlayback is the real openStream: the device opened and committed in
// f, then the board's route once the device is open (the Dot's mixer
// sequence: Output.route), then the file the loop writes through (pcm.go:
// the library's Write lets a collection free its request under the blocking
// ioctl). Everything that was opened is closed when a step fails.
func (o *Output) openPlayback(p profile, f devFormat) (playback, error) {
	dev, cards, err := openDevice(p, f)
	if err != nil {
		return nil, err
	}
	s := &alsaPlayback{o: o, dev: dev, cards: cards, frame: dev.BytesPerFrame()}
	if f.ring > 0 {
		// what the kernel says it committed, for the log (the first runs
		// on the Dot 3 read it: the ring must be the 48 KB asked for)
		o.Log.Info("playback: hardware parameters committed", "hw_params", pcmHwParams(dev))
	}
	open := false
	defer func() {
		if !open {
			s.close()
		}
	}()
	// The route is set up once per Run: a device reopened after a failed
	// recovery keeps it (on the Dot the sequence switches the amplifier
	// off and on: a loud pop).
	if err := o.route(); err != nil {
		return nil, err
	}
	if s.pcm, err = PCMFile(dev); err != nil {
		return nil, err
	}
	open = true
	return s, nil
}

// alsaPlayback is the open device as the loop's playback.
type alsaPlayback struct {
	o     *Output
	dev   *alsa.Device
	cards []*alsa.Card
	pcm   *os.File // the device's file, written through
	frame int      // bytes a frame
}

func (s *alsaPlayback) write(out []byte, frames int) error {
	return WriteFrames(s.pcm, out, frames, s.frame)
}

// delay asks the kernel on the open PCM's file (pcm.go), as the writes go
// through it.
func (s *alsaPlayback) delay() (int, error) { return pcmDelay(s.pcm) }

func (s *alsaPlayback) xrun(err error) error { return s.o.recoverXrun(s.dev, err) }

func (s *alsaPlayback) close() {
	s.dev.Close()
	alsa.CloseCards(s.cards)
}

// ---- mixer-service loopback (AEC reference) ----

// mixerSocket is the name iot_audio_capture connects to. The tests take another.
var mixerSocket = "@/tmp/mixer-service"

type lbClient struct {
	c  net.Conn
	mu sync.Mutex
}

func (o *Output) hasLoopback() bool {
	o.lbMu.Lock()
	defer o.lbMu.Unlock()
	return len(o.lbClients) > 0
}

func (o *Output) sendLoopback(msg []byte) {
	o.lbMu.Lock()
	cl := append([]*lbClient(nil), o.lbClients...)
	o.lbMu.Unlock()
	for _, c := range cl {
		c.c.SetWriteDeadline(time.Now().Add(100 * time.Millisecond))
		if _, err := c.c.Write(msg); err != nil {
			o.dropLoopback(c)
		}
	}
}

func (o *Output) dropLoopback(c *lbClient) {
	o.lbMu.Lock()
	defer o.lbMu.Unlock()
	for i, x := range o.lbClients {
		if x == c {
			o.lbClients = slices.Delete(o.lbClients, i, i+1)
			c.c.Close()
			return
		}
	}
}

func (o *Output) acceptLoopback(ctx context.Context, ln net.Listener) {
	for ctx.Err() == nil {
		c, err := ln.Accept()
		if err != nil {
			return
		}
		go o.serveMixerClient(c)
	}
}

// serveMixerClient handles one connection. Only loopback requests are supported;
// everything else is read and ignored.
func (o *Output) serveMixerClient(c net.Conn) {
	cl := &lbClient{c: c}
	defer o.dropLoopback(cl)
	hdr := make([]byte, 2)
	for {
		if _, err := io.ReadFull(c, hdr); err != nil {
			c.Close()
			return
		}
		body := make([]byte, binary.BigEndian.Uint16(hdr))
		if _, err := io.ReadFull(c, body); err != nil {
			c.Close()
			return
		}
		if len(body) < 6 || binary.LittleEndian.Uint16(body) != 0 {
			continue
		}
		pad := int(binary.BigEndian.Uint32(body[2:]))
		if pad > 3 || 6+pad > len(body) {
			continue
		}
		if hasField(body[6:len(body)-pad], 10) { // Generic.loopback_request
			c.SetWriteDeadline(time.Now().Add(time.Second))
			if _, err := c.Write(metadataMsg(streamConfig())); err != nil {
				c.Close()
				return
			}
			o.lbMu.Lock()
			o.lbClients = append(o.lbClients, cl)
			o.lbMu.Unlock()
			o.Log.Info("AEC loopback client subscribed")
		}
	}
}

func monoUs() int64 { return time.Now().UnixMicro() } // only differences matter

func metadataMsg(proto []byte) []byte {
	pad := (4 - len(proto)%4) % 4
	body := binary.BigEndian.AppendUint16(nil, 0)
	body = binary.BigEndian.AppendUint32(body, uint32(pad))
	body = append(body, proto...)
	body = append(body, make([]byte, pad)...)
	return append(binary.BigEndian.AppendUint16(nil, uint16(len(body))), body...)
}

func audioMsg(ts int64, samples []byte) []byte {
	msg := make([]byte, 2+14+len(samples))
	binary.BigEndian.PutUint16(msg[0:], uint16(14+len(samples)))
	binary.LittleEndian.PutUint16(msg[2:], 1)
	binary.LittleEndian.PutUint64(msg[4:], uint64(ts))
	copy(msg[16:], samples)
	return msg
}

func streamConfig() []byte {
	var sc []byte
	sc = pbField(sc, 1, 2) // SAMPLE_FORMAT_FLOAT_I
	sc = pbField(sc, 2, Rate)
	sc = pbField(sc, 3, Channels)
	b := pbVarint(nil, 9<<3|2) // Generic.stream_config
	b = pbVarint(b, uint64(len(sc)))
	return append(b, sc...)
}

func pbVarint(b []byte, v uint64) []byte {
	for v >= 0x80 {
		b = append(b, byte(v)|0x80)
		v >>= 7
	}
	return append(b, byte(v))
}

func pbField(b []byte, field int, v uint64) []byte {
	return pbVarint(pbVarint(b, uint64(field<<3)), v)
}

func hasField(b []byte, want int) bool {
	for i := 0; i < len(b); {
		key, n := binary.Uvarint(b[i:])
		if n <= 0 {
			return false
		}
		i += n
		if int(key>>3) == want {
			return true
		}
		switch key & 7 {
		case 0:
			_, n = binary.Uvarint(b[i:])
			i += n
		case 1:
			i += 8
		case 2:
			l, n := binary.Uvarint(b[i:])
			i += n + int(l)
		case 5:
			i += 4
		default:
			return false
		}
	}
	return false
}
