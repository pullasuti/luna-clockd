package output

// The open PCM after an xrun: what yobert/alsa does not wrap. An underrun
// (playback) or overrun (capture) puts the stream in XRUN and every write or
// read returns EPIPE; SNDRV_PCM_IOCTL_PREPARE on the same descriptor brings
// it back to PREPARED with its pointers reset, and the stream starts again
// as after an open. Nothing behind the PCM is touched: on the Echo Dot 2 the
// speaker route and the amplifier stay as they are, where closing and
// reopening the device re-applied the route and clicked.

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"runtime"
	"strings"
	"unsafe"

	"github.com/yobert/alsa"
	"golang.org/x/sys/unix"
)

// PCM ioctls (uapi/sound/asound.h). _IO() encodes no size, so the numbers
// are the same on every ABI.
const ioctlPrepare = 0x4140 // SNDRV_PCM_IOCTL_PREPARE: XRUN or SUSPENDED -> PREPARED

var errNotOpen = errors.New("alsa: the device is not open")

// xferi is struct snd_xferi, what SNDRV_PCM_IOCTL_READI_FRAMES and
// SNDRV_PCM_IOCTL_WRITEI_FRAMES carry: one C long per field, so 12 bytes on
// the Dot (32-bit ARM) and 24 on the clock. The ioctl number carries the size,
// and the kernel dispatches on the whole number (sound/core/pcm_native.c).
type xferi struct {
	result int     // snd_pcm_sframes_t: what the kernel hands back
	buf    uintptr // void __user *
	frames uintptr // snd_pcm_uframes_t
}

// _IOC(dir, 'A', nr, sizeof(struct snd_xferi)): dir 1 is write, 2 is read.
const (
	iocWriteI = uintptr(1)<<30 | uintptr(unsafe.Sizeof(xferi{}))<<16 | 'A'<<8 | 0x50
	iocReadI  = uintptr(2)<<30 | uintptr(unsafe.Sizeof(xferi{}))<<16 | 'A'<<8 | 0x51
)

// PCMFile is the open PCM's file, for ReadFrames and WriteFrames.
func PCMFile(d *alsa.Device) (*os.File, error) { return pcmFd(d) }

// ReadFrames reads frames of the open PCM into buf; WriteFrames writes frames
// from buf. frameBytes is the device's BytesPerFrame(). These are the two
// blocking transfers, here and not through yobert/alsa's Device.Read and
// Device.Write.
//
// The kernel copies the request in, sleeps until the transfer is done (a
// period: 20-43 ms, with a collection passing in the meantime), and only then
// writes the result into the request's first field (snd_pcm_xferi_frames_ioctl).
// By that time the library's ioctl reaches the request through a plain uintptr
// only, so a collection during the sleep frees it and the kernel's write lands
// in whatever was allocated there since: on the Dot 2048, the playback period,
// four bytes into an unrelated object (TestXferRequestLiveness shows the
// rule). Here the request is referenced until the call returns, and buf with it.
func ReadFrames(f *os.File, buf []byte, frames, frameBytes int) error {
	return xfer(f, iocReadI, buf, frames, frameBytes)
}

// WriteFrames is ReadFrames the other way: frames of buf to the device.
func WriteFrames(f *os.File, buf []byte, frames, frameBytes int) error {
	return xfer(f, iocWriteI, buf, frames, frameBytes)
}

func xfer(f *os.File, req uintptr, buf []byte, frames, frameBytes int) error {
	if f == nil {
		return errNotOpen
	}
	// The kernel moves frames * frameBytes bytes through buf: never ask for
	// more than buf holds (the device's frame size comes from its hw params).
	if frames <= 0 || frameBytes <= 0 || frames*frameBytes > len(buf) {
		return fmt.Errorf("alsa: %d frames of %d bytes into a buffer of %d bytes", frames, frameBytes, len(buf))
	}
	what := "read"
	if req == iocWriteI {
		what = "write"
	}
	x := xferi{buf: uintptr(unsafe.Pointer(&buf[0])), frames: uintptr(frames)}
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, f.Fd(), req, uintptr(unsafe.Pointer(&x))); e != 0 {
		return fmt.Errorf("PCM %s: %w", what, e)
	}
	runtime.KeepAlive(buf)
	return nil
}

// RecoverPCM brings an open PCM back from an xrun (EPIPE) or a suspend
// (ESTRPIPE) without closing it: SNDRV_PCM_IOCTL_PREPARE on the open
// descriptor, which this kernel's prepare accepts from XRUN and from
// SUSPENDED. The stream is PREPARED again with its pointers reset and
// starts as after an open: a playback once the buffer is full (the writer
// refills it), a capture on a read of at least the buffer (yalsa's start
// threshold). No RESUME: on a stream that was never suspended it sets the
// state to OPEN without a trigger, and the close then never stops the
// device (Dot #1, 2026-12-04: the DL1 memory interface's use count stayed
// at one, the AFE came back without the interface enabled, and nothing
// played until a reboot).
//
// Only on a stopped stream: the callers look at PCMStatus first. A PREPARE
// on a running stream is refused here (EBUSY) and changes nothing.
func RecoverPCM(dev *alsa.Device) error {
	f, err := pcmFd(dev)
	if err != nil {
		return err
	}
	if e := pcmIoctl(f.Fd(), ioctlPrepare); e != nil {
		return fmt.Errorf("PCM prepare: %w", e)
	}
	return nil
}

func pcmIoctl(fd, cmd uintptr) error {
	_, _, e := unix.Syscall(unix.SYS_IOCTL, fd, cmd, 0)
	if e != 0 {
		return e
	}
	return nil
}

// iocDelay is SNDRV_PCM_IOCTL_DELAY's request number for a C long of
// size bytes (_IOR('A', 0x21, snd_pcm_sframes_t): dir 2 is read, as
// iocReadI). The answer is a C long, and the kernel dispatches on the
// whole number: a 32-bit process (the Dots, the clocks) asks 0x80044121,
// a 64-bit one 0x80084121.
func iocDelay(size uintptr) uintptr {
	return uintptr(2)<<30 | size<<16 | 'A'<<8 | 0x21
}

// pcmDelay is how many frames the open PCM still has to play of what was
// written to it (SNDRV_PCM_IOCTL_DELAY): the session schedules a mix step
// by it (Output.session), so when its first sample is heard does not
// depend on the moment the last write returned. A driver can report
// less than nothing (its own delay, runtime->delay); the callers check.
func pcmDelay(f *os.File) (int, error) {
	if f == nil {
		return 0, errNotOpen
	}
	var d int // snd_pcm_sframes_t: a C long, int's size on every Linux target
	if _, _, e := unix.Syscall(unix.SYS_IOCTL, f.Fd(), iocDelay(unsafe.Sizeof(d)), uintptr(unsafe.Pointer(&d))); e != 0 {
		return 0, fmt.Errorf("PCM delay: %w", e)
	}
	return d, nil
}

// pcmFd is the open PCM's file. yobert/alsa keeps it in an unexported field
// (Device.fh) and offers no accessor, so it is read by name: a library
// update that moves or retypes it fails here (TestPcmFd catches it on the
// PC), and the callers close and reopen the device as they did before.
func pcmFd(d *alsa.Device) (*os.File, error) {
	if d == nil {
		return nil, errNotOpen
	}
	f := reflect.ValueOf(d).Elem().FieldByName("fh")
	if !f.IsValid() || f.Kind() != reflect.Pointer {
		return nil, errors.New("alsa: Device.fh (the open file) is not where it was")
	}
	fh, _ := reflect.NewAt(f.Type(), unsafe.Pointer(f.UnsafeAddr())).Elem().Interface().(*os.File)
	if fh == nil {
		return nil, errNotOpen
	}
	return fh, nil
}

// PCMStatus is the stream's ALSA state (OPEN, SETUP, PREPARED, RUNNING,
// XRUN, SUSPENDED...) and avail_max from its status file, read just before
// a recovery: avail_max is the deepest the ring ran dry (playback) or the
// most it held unread (capture), the stall's length in frames at the
// stream's rate. "", "" when it cannot be read.
func PCMStatus(d *alsa.Device) (state, availMax string) {
	state, availMax, _ = pcmStatus(d)
	return state, availMax
}

// negotiatedRing is the buffer the negotiation ended on, in frames, from the
// hw params yobert/alsa keeps for Prepare: its NegotiateBufferSize hands
// back the size asked, not the kernel's answer, and offers no accessor, so
// it is read by name as pcmFd reads the file (Device.hwparams.Intervals at
// the buffer size's place: the library's paramBufferSize less
// paramFirstInterval). A library update that moves or retypes it fails
// here, and the caller commits nothing.
func negotiatedRing(d *alsa.Device) (lo, hi int, err error) {
	if d == nil {
		return 0, 0, errNotOpen
	}
	iv := reflect.ValueOf(d).Elem().FieldByName("hwparams")
	if iv.IsValid() && iv.Kind() == reflect.Struct {
		iv = iv.FieldByName("Intervals")
	}
	if !iv.IsValid() || iv.Kind() != reflect.Array || iv.Len() <= hwParamBufferSize {
		return 0, 0, errors.New("alsa: Device.hwparams.Intervals is not where it was")
	}
	e := iv.Index(hwParamBufferSize)
	lov, hiv := e.FieldByName("Min"), e.FieldByName("Max")
	if !lov.IsValid() || lov.Kind() != reflect.Uint32 || !hiv.IsValid() || hiv.Kind() != reflect.Uint32 {
		return 0, 0, errors.New("alsa: the buffer size's interval is not where it was")
	}
	return int(lov.Uint()), int(hiv.Uint()), nil
}

// hwParamBufferSize is SNDRV_PCM_HW_PARAM_BUFFER_SIZE's place in yobert/
// alsa's hwParams.Intervals (uapi/sound/asound.h: 17, less the first
// interval parameter, 8).
const hwParamBufferSize = 17 - 8

// pcmHwParams is what the kernel committed to the stream, from its
// hw_params file: "format=S16_LE rate=96000 ...", "" when it cannot be read.
func pcmHwParams(d *alsa.Device) string {
	dir := procSub(d)
	if dir == "" {
		return ""
	}
	b, err := os.ReadFile(dir + "hw_params")
	if err != nil {
		return ""
	}
	return hwParamsText(b)
}

// hwParamsText picks the stream's format, rate, channels, period and buffer
// out of the hw_params file's text, whatever its layout: each of these names
// is followed by its value.
func hwParamsText(b []byte) string {
	var s []string
	f := strings.Fields(string(b))
	for i := 0; i+1 < len(f); i++ {
		k := strings.TrimSuffix(f[i], ":")
		switch k {
		case "format", "rate", "channels", "period_size", "periods", "buffer_size":
			s = append(s, k+"="+strings.TrimSuffix(f[i+1], ","))
		}
	}
	return strings.Join(s, " ")
}

// procSub is the stream's directory under /proc/asound (its status,
// hw_params...), "" without a PCM's path: /dev/snd/pcmC0D23p is
// /proc/asound/card0/pcm23p/sub0/.
func procSub(d *alsa.Device) string {
	if d == nil {
		return ""
	}
	// /dev/snd/pcmC0D23p -> /proc/asound/card0/pcm23p/sub0/status
	name := strings.TrimPrefix(d.Path, "/dev/snd/")
	card, rest, has := strings.Cut(strings.TrimPrefix(name, "pcmC"), "D")
	if !has || card == name || rest == "" {
		return ""
	}
	return "/proc/asound/card" + card + "/pcm" + rest + "/sub0/"
}

func pcmStatus(d *alsa.Device) (state, availMax string, ok bool) {
	dir := procSub(d)
	if dir == "" {
		return "", "", false
	}
	b, err := os.ReadFile(dir + "status")
	if err != nil {
		return "", "", false
	}
	for _, l := range strings.Split(string(b), "\n") {
		k, v, _ := strings.Cut(l, ":")
		switch strings.TrimSpace(k) {
		case "state":
			state = strings.TrimSpace(v)
		case "avail_max":
			availMax = strings.TrimSpace(v)
		}
	}
	return state, availMax, state != ""
}
