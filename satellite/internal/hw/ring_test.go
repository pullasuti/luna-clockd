package hw

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"
)

// fakeRing is a ring's sysfs directory as regular files: the frame file
// keeps what was written (the driver's readback), boot_animation and
// led_current start as the driver's defaults (animation on, current 3).
func fakeRing(t *testing.T) string {
	t.Helper()
	dir := t.TempDir()
	for n, v := range map[string]string{"frame": strings.Repeat("00", 36) + "\n", "boot_animation": "1\n", "led_current": "3\n"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte(v), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestRingFrameFormat(t *testing.T) {
	dir := fakeRing(t)
	r, err := OpenRingDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	// segment 0 red, segment 11 blue at 0x20: R, G, B per segment, hex, newline
	c := [RingSegments]RGB{}
	c[0], c[11] = RGB{R: 0xff}, RGB{B: 0x20}
	if err := r.Set(c); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, "frame"))
	want := "ff0000" + strings.Repeat("00", 10*3) + "000020\n"
	if string(b) != want {
		t.Errorf("frame file %q, want %q", b, want)
	}
	if len(b) != 73 {
		t.Errorf("%d bytes written, want 72 hex characters and a newline", len(b))
	}
	// read back as segments
	back, err := r.Frame()
	if err != nil || back != c {
		t.Errorf("Frame() = %v, %v; want %v", back, err, c)
	}
	if r.Last() != c || r.Frames() != 1 {
		t.Errorf("Last() %v, Frames() %d", r.Last(), r.Frames())
	}
	// the same frame again: not written
	if err := r.Set(c); err != nil || r.Frames() != 1 {
		t.Errorf("same frame: %v, frames %d (want 1)", err, r.Frames())
	}
	if err := r.Off(); err != nil {
		t.Fatal(err)
	}
	if back, err := r.Frame(); err != nil || back != ([RingSegments]RGB{}) {
		t.Errorf("after Off: %v, %v", back, err)
	}
	if r.Frames() != 2 {
		t.Errorf("frames %d, want 2", r.Frames())
	}
	// Setup: the driver's boot animation off, the current at full
	if err := r.Setup(); err != nil {
		t.Fatal(err)
	}
	for n, want := range map[string]string{"boot_animation": "0", "led_current": "0"} {
		if b, _ := os.ReadFile(filepath.Join(dir, n)); string(b) != want {
			t.Errorf("%s = %q, want %q", n, b, want)
		}
	}
	if cur, err := r.Current(); err != nil || cur != 0 {
		t.Errorf("Current() = %d, %v", cur, err)
	}
	// a driver without the two files (another kernel's): Setup still works
	if err := os.Remove(filepath.Join(dir, "boot_animation")); err != nil {
		t.Fatal(err)
	}
	if err := r.Setup(); err != nil {
		t.Errorf("Setup without boot_animation: %v", err)
	}
}

func TestRingOpen(t *testing.T) {
	if _, err := OpenRingDir(t.TempDir()); err == nil {
		t.Error("a directory without the frame file opened as a ring")
	}
	r, err := OpenRingDir(fakeRing(t))
	if err != nil || r == nil || r.Frames() != 0 || r.Last() != ([RingSegments]RGB{}) {
		t.Errorf("OpenRingDir: %v %v", r, err)
	}
	// a frame file that cannot be parsed is an error, not a frame of zeros
	os.WriteFile(filepath.Join(r.dir, "frame"), []byte("zz\n"), 0o644)
	if _, err := r.Frame(); err == nil {
		t.Error("a bad frame read back without an error")
	}
	// a missing file on a write: the error comes back, the next write goes through
	os.Remove(filepath.Join(r.dir, "frame"))
	if err := r.Set([RingSegments]RGB{}); err == nil {
		t.Error("write to a missing frame file succeeded")
	}
	os.WriteFile(filepath.Join(r.dir, "frame"), nil, 0o644)
	if err := r.Set([RingSegments]RGB{}); err != nil || r.Frames() != 1 {
		t.Errorf("after the error: %v, frames %d", err, r.Frames())
	}
}

// TestRingOnDevice drives the real ring (the Dot's /sys/bus/i2c/devices/
// 0-003f): the frame format, the readback, and how fast frames go and what
// they cost. Only when CLOCKD_RING_DEVICE=1 (cross-compiled test binary, run
// on the Dot while no clockd drives the ring): it lights one segment briefly.
func TestRingOnDevice(t *testing.T) {
	if os.Getenv("CLOCKD_RING_DEVICE") == "" {
		t.Skip("set CLOCKD_RING_DEVICE=1 on an Echo Dot 2")
	}
	r, err := OpenRing()
	if err != nil {
		t.Skip(err)
	}
	if cur, _ := r.Current(); cur != 0 {
		t.Logf("led_current was %d", cur)
	}
	if err := r.Setup(); err != nil {
		t.Fatal(err)
	}
	defer r.Off()
	c := [RingSegments]RGB{}
	c[0] = RGB{R: 0x20}
	start := time.Now()
	if err := r.Set(c); err != nil {
		t.Fatal(err)
	}
	t.Logf("first frame written in %v", time.Since(start).Round(time.Microsecond))
	back, err := r.Frame()
	if err != nil || back != c {
		t.Errorf("read back %v, %v; want %v", back, err, c)
	}
	raw, _ := os.ReadFile(RingDir + "/frame")
	t.Logf("frame reads back as %d bytes", len(raw))
	if !bytes.Equal(raw, []byte("20"+strings.Repeat("00", 35)+"\n")) {
		t.Errorf("frame file %q", raw)
	}
	// the formats the driver refuses (measured: EINVAL): one byte short, or
	// bytes separated by spaces
	for _, bad := range []string{"20" + strings.Repeat("00", 34) + "\n", strings.Repeat("00 ", 35) + "00\n"} {
		if err := os.WriteFile(RingDir+"/frame", []byte(bad), 0); err == nil {
			t.Errorf("the driver took %q (%d bytes)", bad, len(bad))
		}
	}
	// the same frame without the newline is taken too, and reads back the same
	if err := os.WriteFile(RingDir+"/frame", []byte("20"+strings.Repeat("00", 35)), 0); err != nil {
		t.Errorf("72 hex characters without a newline: %v", err)
	}
	if back, err := r.Frame(); err != nil || back != c {
		t.Errorf("read back %v, %v; want %v", back, err, c)
	}
	if cur, err := r.Current(); err != nil || cur != 0 {
		t.Errorf("led_current %d, %v", cur, err)
	}
	// throughput: 100 frames, two alternating dim frames (what an animation
	// writes), wall time and CPU time per frame
	var ru0, ru1 syscall.Rusage
	syscall.Getrusage(syscall.RUSAGE_SELF, &ru0)
	start = time.Now()
	const n = 100
	for i := 0; i < n; i++ {
		c[0] = RGB{R: 0x10, G: byte(0x10 + i%16)}
		if err := r.Set(c); err != nil {
			t.Fatal(err)
		}
	}
	wall := time.Since(start)
	syscall.Getrusage(syscall.RUSAGE_SELF, &ru1)
	cpu := time.Duration(ru1.Utime.Nano() - ru0.Utime.Nano() + ru1.Stime.Nano() - ru0.Stime.Nano())
	t.Logf("%d frames in %v: %.1f frames/s, %.2f ms and %.0f us CPU per frame (user+sys)", n, wall.Round(time.Millisecond),
		float64(n)/wall.Seconds(), float64(wall.Microseconds())/n/1000, float64(cpu.Microseconds())/n)
	if r.Frames() != n+1 {
		t.Errorf("frames counted %d, want %d", r.Frames(), n+1)
	}
	if err := r.Off(); err != nil {
		t.Fatal(err)
	}
	if back, _ := r.Frame(); back != ([RingSegments]RGB{}) {
		t.Errorf("after Off: %v", back)
	}
}
