// Package output owns the speaker (hw:0,2 on the Lenovo clock, hw:0,23 on the
// Echo Dot 2). It mixes any number of sources, writes continuously (silence
// when idle, so the AEC reference never stops) and serves the Cast
// mixer-service loopback that iot_audio_capture uses as its echo-cancellation
// reference (abstract socket @/tmp/mixer-service). What differs between the
// two devices is in one profile per board (profile, dot.go).
package output

import (
	"context"
	"encoding/binary"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net"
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
	// Switching is pop-free (Engineering Notes 2026-11-12e). The sound that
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
	period int // frames per mix step
	buffer int // frames the device buffers
	// mono: one speaker; left and right are averaged into both channels
	mono bool
	// curve maps the master volume (0-1) to a gain
	curve func(float32) float32
	// gate: the amp is switched off after ampIdle of silence (ampLoop)
	gate bool
	// setup prepares the path once the device is open (the Dot's mixer); it
	// runs once per Run, not again on a reopen (see keepOpen)
	setup func(o *Output) error
	// keepOpen: an xrun is recovered on the open PCM (RecoverPCM) and the
	// stream goes on; the device is closed and reopened only when that
	// fails, without the route again. false (the clock): a write error ends
	// the session and Run opens the device again, as it always did.
	keepOpen bool
	// encode clips the mix to [-1,1] in place and writes it to out in the
	// device's format and to lb as float32; it says whether anything above
	// ampSilent is in it
	encode func(mix []float32, out, lb []byte) bool
	// jack: the board's headphone jack (the Dot's line out), nil without
	// one. While the route is the jack (Output.onJack), its curve and
	// encode replace the speaker's; watch follows the plug from Run.
	jack *jackRoute
}

// jackRoute is what changes while a board plays through its jack.
type jackRoute struct {
	curve  func(float32) float32
	encode func(mix []float32, out, lb []byte) bool
	watch  func(o *Output, ctx context.Context)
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

// latency is how long a sample handed to the mixer takes to reach the speaker.
func (p profile) latency() time.Duration { return time.Duration(p.buffer) * time.Second / Rate }

// profileFor is the playback hardware of a board.
func profileFor(k board.Kind) profile {
	if k == board.Biscuit {
		return biscuit
	}
	return luna
}

// Latency is how long a sample handed to the mixer takes to reach the
// speaker (the ALSA buffer), for scheduling synchronised playback.
func Latency() time.Duration { return profileFor(board.Current()).latency() }

// Source produces interleaved stereo float32 samples at 48 kHz. Read must not
// block: return 0 with ok=true when nothing is ready yet (an underrun plays as
// silence), and ok=false once the source is finished.
type Source interface {
	Read(dst []float32) (n int, ok bool)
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

// encoder is the encode of the route in use: on the jack its own (stereo),
// or the speaker's mono one where the line out is set to mono.
func (o *Output) encoder() func(mix []float32, out, lb []byte) bool {
	if o.prof.jack != nil && o.onJack.Load() && !o.jackMono.Load() {
		return o.prof.jack.encode
	}
	return o.prof.encode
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
// level as audible at the given time.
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
		n, ok := v.src.Read(tmp)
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
func (o *Output) Play(src Source, gain float32, group string) *Voice {
	v := &Voice{src: src, gain: gain, group: group, done: make(chan struct{})}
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

// Run opens the device and plays until ctx is done.
func (o *Output) Run(ctx context.Context) error {
	if o.prof.gate {
		if err := exec.Command("amixer", "-c0", "cset", "name=Dummy Power", "on").Run(); err != nil {
			o.Log.Warn("amp power on failed", "err", err)
		}
		o.ampWant.Store(true)
		go o.ampLoop(ctx)
	}
	ln, err := net.Listen("unix", "@/tmp/mixer-service")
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
	// daemon.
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
		o.Log.Warn("playback session ended, reopening", "err", err)
		select {
		case <-ctx.Done():
		case <-time.After(200 * time.Millisecond):
		}
	}
	return ctx.Err()
}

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
	dev, cards, err := openPlayback(p)
	if err != nil {
		return err
	}
	defer alsa.CloseCards(cards)
	defer dev.Close()
	// The route is set up once per Run: a device reopened after a failed
	// recovery keeps it (on the Dot the sequence switches the amplifier
	// off and on: a loud pop).
	if err := o.route(); err != nil {
		return err
	}
	defer o.open.Store(false)
	o.open.Store(true)
	o.Log.Info("playback open", "device", p.name, "format", p.format.String(), "rate", Rate,
		"channels", Channels, "period", p.period, "buffer", p.buffer, "latency_ms", p.latency().Milliseconds())

	latency := p.latency()
	mix := make([]float32, p.period*Channels)
	tmp := make([]float32, p.period*Channels)
	out := make([]byte, p.period*Channels*p.sample)
	lb := make([]byte, p.period*Channels*4)
	// every period goes to the device through pcm.go (the library's Write
	// lets a collection free its request under the blocking ioctl)
	pcm, err := PCMFile(dev)
	if err != nil {
		return err
	}
	frameBytes := dev.BytesPerFrame()
	// write hands one period to the device; an xrun on a board that keeps
	// its PCM is recovered on the open device and the period written again
	write := func(out []byte) error {
		err := WriteFrames(pcm, out, p.period, frameBytes)
		if err == nil || ctx.Err() != nil {
			return err
		}
		if err := o.recoverXrun(dev, err); err != nil {
			return err
		}
		return WriteFrames(pcm, out, p.period, frameBytes)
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
		zmix, zout = make([]float32, p.period*Channels), make([]byte, p.period*Channels*p.sample)
	}
	o.setAmp(true) // a session that failed may have left it off
	ampOn, quiet := true, 0
	idlePeriods := int(ampIdle / (time.Second * time.Duration(p.period) / Rate))
	for ctx.Err() == nil {
		o.mixPeriod(mix, tmp, time.Now().Add(latency))

		sound := o.encoder()(mix, out, lb)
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
	}
	return ctx.Err()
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

// openPlayback finds the profile's playback device on card 0 and negotiates
// its format, rate, period and buffer.
func openPlayback(p profile) (*alsa.Device, []*alsa.Card, error) {
	cards, err := alsa.OpenCards()
	if err != nil {
		return nil, nil, err
	}
	// a step that fails hands the cards and the device back: Run opens the
	// device again every time a session ends, and a failure here that left
	// them open would run the clock out of file descriptors in minutes
	fail := func(d *alsa.Device, err error) (*alsa.Device, []*alsa.Card, error) {
		if d != nil {
			d.Close()
		}
		alsa.CloseCards(cards)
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
			if _, err := d.NegotiateChannels(Channels); err != nil {
				return fail(d, err)
			}
			if _, err := d.NegotiateRate(Rate); err != nil {
				return fail(d, err)
			}
			if _, err := d.NegotiateFormat(p.format); err != nil {
				return fail(d, err)
			}
			if _, err := d.NegotiatePeriodSize(p.period); err != nil {
				return fail(d, err)
			}
			if _, err := d.NegotiateBufferSize(p.buffer); err != nil {
				return fail(d, err)
			}
			if err := d.Prepare(); err != nil {
				return fail(d, err)
			}
			return d, cards, nil
		}
	}
	alsa.CloseCards(cards)
	return nil, nil, fmt.Errorf("%s playback not found", p.name)
}

// ---- mixer-service loopback (AEC reference) ----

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
