package hw

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unsafe"

	"golang.org/x/sys/unix"
)

// sysfsWatch records what is opened and what is written under a directory
// (inotify): for the files of a driver that must only ever be read.
type sysfsWatch struct {
	fd int
}

// sysfsEvents is what an event under the directory is called.
var sysfsEvents = []struct {
	what string
	bit  uint32
}{
	{"open", unix.IN_OPEN},
	{"read", unix.IN_ACCESS},
	{"write", unix.IN_MODIFY | unix.IN_CLOSE_WRITE},
	{"create", unix.IN_CREATE},
	{"remove", unix.IN_DELETE},
	{"move", unix.IN_MOVED_FROM | unix.IN_MOVED_TO},
	{"change", unix.IN_ATTRIB},
}

// watchDir records every open, read, write, creation, removal, move and
// attribute change under dir from now on.
func watchDir(t *testing.T, dir string) *sysfsWatch {
	t.Helper()
	fd, err := unix.InotifyInit1(unix.IN_CLOEXEC | unix.IN_NONBLOCK)
	if err != nil {
		t.Fatalf("inotify: %v", err)
	}
	var mask uint32
	for _, e := range sysfsEvents {
		mask |= e.bit
	}
	if _, err := unix.InotifyAddWatch(fd, dir, mask); err != nil {
		unix.Close(fd)
		t.Fatalf("inotify on %s: %v", dir, err)
	}
	t.Cleanup(func() { unix.Close(fd) })
	return &sysfsWatch{fd: fd}
}

// events is what happened under the directory so far, in order: "what name"
// (open state, read state, write enable, ...).
func (w *sysfsWatch) events() []string {
	var buf [4096]byte
	var out []string
	for {
		n, err := unix.Read(w.fd, buf[:])
		if err != nil {
			return out // EAGAIN: nothing more is queued
		}
		for off := 0; off+unix.SizeofInotifyEvent <= n; {
			raw := (*unix.InotifyEvent)(unsafe.Pointer(&buf[off]))
			off += unix.SizeofInotifyEvent
			name := strings.TrimRight(string(buf[off:off+int(raw.Len)]), "\x00")
			off += int(raw.Len)
			for _, e := range sysfsEvents {
				if raw.Mask&e.bit != 0 {
					out = append(out, e.what+" "+name)
				}
			}
		}
	}
}

// The Echo Dot 3's mute latch is read where its driver reports it ("1" = cut,
// "0" = live), and nothing else in that directory is ever opened or written:
// enable there can cut the microphones but never release them, which is the
// button's alone. A missing file is an error, as on the Dot 2, and the Dot
// 2's read stays on its own file, which the Dot 3 does not have.
func TestDonutPrivacyState(t *testing.T) {
	for _, c := range []struct {
		state string
		cut   bool
	}{{"1", true}, {"0", false}, {"1\n", true}, {"0\n", false}} {
		dir := t.TempDir() // stands for /sys/devices/platform/gpio-privacy
		for f, content := range map[string]string{"state": c.state, "enable": "write-only: never opened"} {
			if err := os.WriteFile(filepath.Join(dir, f), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
		w := watchDir(t, dir)
		old := donutPrivacyState
		donutPrivacyState = filepath.Join(dir, "state")
		t.Cleanup(func() { donutPrivacyState = old })

		for i := 0; i < 2; i++ {
			if cut, err := DonutPrivacyState(); err != nil || cut != c.cut {
				t.Errorf("state %q: cut %v, %v; want %v", c.state, cut, err, c.cut)
			}
		}
		events := w.events()
		opened := false
		for _, e := range events {
			if e == "open state" {
				opened = true
			}
			if e != "open state" && e != "read state" {
				t.Errorf("state %q: the Echo Dot 3's mute read did %q under gpio-privacy; state may be opened and read, nothing else", c.state, e)
			}
		}
		if !opened {
			t.Errorf("state %q: the Dot 3's state file was not read (%v)", c.state, events)
		}
		if b, err := os.ReadFile(filepath.Join(dir, "enable")); err != nil || string(b) != "write-only: never opened" {
			t.Errorf("state %q: enable is %q, %v", c.state, b, err)
		}
	}

	// without the driver's file: an error, never a guess
	old := donutPrivacyState
	donutPrivacyState = filepath.Join(t.TempDir(), "state")
	t.Cleanup(func() { donutPrivacyState = old })
	if cut, err := DonutPrivacyState(); err == nil || cut {
		t.Errorf("without the file: cut %v, %v; want an error", cut, err)
	}

	// The Echo Dot 2's read is where it was: its own file, not the Dot 3's
	// (absent here, so the error names it).
	if _, err := PrivacyState(); err == nil || !strings.Contains(err.Error(), privacyState) {
		t.Errorf("the Dot 2's read answers %v; want its own file, %s", err, privacyState)
	}
}
