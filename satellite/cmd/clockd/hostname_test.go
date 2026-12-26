package main

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"lenovo-satellite/internal/board"
)

// hostRig replaces the kernel call, the kernel's answer and the file for a
// test: the kernel is kernel, every set is recorded in calls; fail is what
// the kernel call answers instead of setting.
type hostRig struct {
	kernel string
	calls  []string
	fail   error
}

func newHostRig(t *testing.T) *hostRig {
	t.Helper()
	r := &hostRig{kernel: "techo5"}
	origSet, origGet, origFile, origData := setKernelHostName, kernelHostName, etcHostName, dataHostName
	dir := t.TempDir()
	setKernelHostName, kernelHostName = r.set, r.get
	etcHostName, dataHostName = filepath.Join(dir, "etc", "hostname"), filepath.Join(dir, "data", "halo", "hostname")
	for _, p := range []string{etcHostName, dataHostName} {
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(func() {
		setKernelHostName, kernelHostName, etcHostName, dataHostName = origSet, origGet, origFile, origData
	})
	return r
}

func (r *hostRig) set(name string) error {
	r.calls = append(r.calls, name)
	if r.fail != nil {
		return r.fail
	}
	r.kernel = name
	return nil
}

func (r *hostRig) get() (string, error) { return r.kernel, nil }

// file is /etc/hostname's content, "" without the file.
func (r *hostRig) file() string {
	b, err := os.ReadFile(etcHostName)
	if err != nil {
		return ""
	}
	return string(b)
}

// dataFile is /data/halo/hostname's content, "" without the file.
func (r *hostRig) dataFile() string {
	b, err := os.ReadFile(dataHostName)
	if err != nil {
		return ""
	}
	return string(b)
}

// The name goes to userdata too, for a slot fresh from a base update (boot.sh
// of halo base 0.1.2 applies it before the DHCP client starts).
func TestHostNameOnUserdata(t *testing.T) {
	r := newHostRig(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if err := applyHostName("halo-5e6f", log); err != nil {
		t.Fatal(err)
	}
	if r.file() != "halo-5e6f\n" || r.dataFile() != "halo-5e6f\n" {
		t.Fatalf("etc %q, data %q", r.file(), r.dataFile())
	}
	// a fresh slot: /etc/hostname back to the image's, the userdata copy kept
	os.WriteFile(etcHostName, []byte("techo5\n"), 0o644)
	if err := applyHostName("halo-5e6f", log); err != nil || r.file() != "halo-5e6f\n" {
		t.Fatalf("fresh slot: %q %v", r.file(), err)
	}
	// a rename reaches both
	if err := applyHostName("halo-kitchen", log); err != nil || r.dataFile() != "halo-kitchen\n" {
		t.Fatalf("rename: %q %v", r.dataFile(), err)
	}
}

func TestHostNameOf(t *testing.T) {
	for name, want := range map[string]string{
		"halo-5e6f":          "halo-5e6f",
		"Halo-5E6F":          "halo-5e6f",
		"Wohnzimmer!":        "wohnzimmer",
		"Echo Dot 2":         "echo-dot-2",
		"Lenovo_Smart.Clock": "lenovo-smart-clock",
		"--x--":              "x",
		"***":                "halo",
		"":                   "halo",
		"Küche":              "k-che",
		"lenovo-clock-1a2b":  "lenovo-clock-1a2b",
	} {
		if got := hostNameOf(name); got != want {
			t.Errorf("hostNameOf(%q) = %q, want %q", name, got, want)
		}
	}
	// one label: at most 63 bytes, and the cut leaves no hyphen at the end
	if got := hostNameOf(strings.Repeat("a", 70) + "-b"); got != strings.Repeat("a", 63) {
		t.Errorf("70+ chars: %d bytes, want 63: %q", len(got), got)
	}
	if got := hostNameOf(strings.Repeat("a", 62) + "-b"); got != strings.Repeat("a", 62) {
		t.Errorf("cut at a hyphen: %q", got)
	}
	if got := hostNameOf(strings.Repeat("halo-", 40)); len(got) > 63 || strings.HasSuffix(got, "-") {
		t.Errorf("long repeating name: %q", got)
	}
}

func TestApplyHostName(t *testing.T) {
	r := newHostRig(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	// the first time (a fresh install: the base's "techo5" everywhere)
	if err := applyHostName("halo-5e6f", log); err != nil {
		t.Fatal(err)
	}
	if r.kernel != "halo-5e6f" || r.file() != "halo-5e6f\n" {
		t.Fatalf("kernel %q, file %q", r.kernel, r.file())
	}
	fi, err := os.Stat(etcHostName)
	if err != nil || fi.Mode().Perm() != 0o644 {
		t.Fatalf("file mode %v, %v; want 0644", fi.Mode().Perm(), err)
	}
	// again: nothing set, nothing written (the file's time is the same)
	mod := fi.ModTime()
	time.Sleep(10 * time.Millisecond)
	if err := applyHostName("halo-5e6f", log); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) != 1 {
		t.Fatalf("set %d times, want 1", len(r.calls))
	}
	if fi, _ = os.Stat(etcHostName); !fi.ModTime().Equal(mod) {
		t.Fatal("the unchanged file was written")
	}
	// the kernel already has it (boot.sh applied the file) but the file says
	// otherwise: only the file is written
	os.WriteFile(etcHostName, []byte("techo5\n"), 0o644)
	if err := applyHostName("halo-5e6f", log); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) != 1 || r.file() != "halo-5e6f\n" {
		t.Fatalf("file repair: %d sets, file %q", len(r.calls), r.file())
	}
	// a rename: both, through hostNameOf
	if err := applyHostName("Echo Dot Küche", log); err != nil {
		t.Fatal(err)
	}
	if r.kernel != "echo-dot-k-che" || r.file() != "echo-dot-k-che\n" || len(r.calls) != 2 {
		t.Fatalf("rename: kernel %q, file %q, %d sets", r.kernel, r.file(), len(r.calls))
	}
	// the same name in other case or with spaces around: nothing
	if err := applyHostName("  ECHO DOT KÜCHE ", log); err != nil {
		t.Fatal(err)
	}
	if len(r.calls) != 2 {
		t.Fatalf("same name: %d sets, want 2", len(r.calls))
	}
	// no temporary file left beside it
	entries, _ := os.ReadDir(filepath.Dir(etcHostName))
	if len(entries) != 1 || entries[0].Name() != "hostname" {
		var names []string
		for _, e := range entries {
			names = append(names, e.Name())
		}
		t.Fatalf("beside the file: %q", names)
	}
}

func TestApplyHostNamePartsFailAlone(t *testing.T) {
	r := newHostRig(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	// the kernel refuses (no CAP_ADMIN): the file is written all the same
	r.fail = syscall.EPERM
	err := applyHostName("halo-1a2b", log)
	if err == nil || !strings.Contains(err.Error(), "kernel") || !strings.Contains(err.Error(), "not permitted") {
		t.Fatalf("kernel refusal: %v", err)
	}
	if r.file() != "halo-1a2b\n" {
		t.Fatalf("the file was not written: %q", r.file())
	}
	// the file cannot be written (a read-only root): the kernel is set all the same
	r.fail = nil
	etcHostName = filepath.Join(t.TempDir(), "missing", "hostname")
	err = applyHostName("halo-1a2b", log)
	if err == nil || !strings.Contains(err.Error(), "hostname file") {
		t.Fatalf("file refusal: %v", err)
	}
	if r.kernel != "halo-1a2b" {
		t.Fatalf("the kernel was not set: %q", r.kernel)
	}
	// both refused: both named (another name, so the kernel is asked again)
	r.fail = syscall.EPERM
	err = applyHostName("halo-3a2b", log)
	if err == nil || !strings.Contains(err.Error(), "kernel") || !strings.Contains(err.Error(), "hostname file") {
		t.Fatalf("both: %v", err)
	}
}

func TestDotHostName(t *testing.T) {
	r := newHostRig(t)
	log := slog.New(slog.NewTextHandler(io.Discard, nil))

	// the clock: nothing (Android's init names it; its udhcpc gets the name itself)
	t.Setenv("CLOCKD_BOARD", "")
	if dotHostName(board.Luna, "lenovo-clock-1a2b", log) || len(r.calls) != 0 || r.file() != "" {
		t.Fatalf("the clock: %d sets, file %q", len(r.calls), r.file())
	}
	// a PC rig naming the Dot (CLOCKD_BOARD=halo): nothing, the rig keeps its host's name
	t.Setenv("CLOCKD_BOARD", "halo")
	if dotHostName(board.Biscuit, "halo-1a2b", log) || len(r.calls) != 0 {
		t.Fatalf("the rig: %d sets", len(r.calls))
	}
	// the Dot: both
	t.Setenv("CLOCKD_BOARD", "")
	if !dotHostName(board.Biscuit, "halo-1a2b", log) || r.kernel != "halo-1a2b" || r.file() != "halo-1a2b\n" {
		t.Fatalf("the Dot: kernel %q, file %q", r.kernel, r.file())
	}
	// a failing part is still "done here" (and logged by the caller's logger)
	r.fail = syscall.EPERM
	if !dotHostName(board.Biscuit, "halo-2a2b", log) {
		t.Fatal("a refusal made it look like the Dot was skipped")
	}
	// the Echo Dot 3 is a Dot too: both; nothing on a rig naming it
	// (CLOCKD_BOARD=donut)
	r.fail = nil
	if !dotHostName(board.Donut, "halo-3a2b", log) || r.kernel != "halo-3a2b" || r.file() != "halo-3a2b\n" {
		t.Fatalf("the Dot 3: kernel %q, file %q", r.kernel, r.file())
	}
	t.Setenv("CLOCKD_BOARD", "donut")
	if dotHostName(board.Donut, "halo-3a2b", log) || r.kernel != "halo-3a2b" {
		t.Fatalf("the rig naming the Dot 3: kernel %q", r.kernel)
	}
	t.Setenv("CLOCKD_BOARD", "")
	// the daemon's method follows its own name: the start's call and the rename's
	r.fail = nil
	d := &daemon{board: board.Biscuit, name: "Echo Dot 5E6F", log: log}
	d.hostNameFollows()
	if r.kernel != "echo-dot-5e6f" || r.file() != "echo-dot-5e6f\n" {
		t.Fatalf("hostNameFollows: kernel %q, file %q", r.kernel, r.file())
	}
	d.name = "halo-0001" // the rename
	d.hostNameFollows()
	if r.kernel != "halo-0001" || r.file() != "halo-0001\n" {
		t.Fatalf("after the rename: kernel %q, file %q", r.kernel, r.file())
	}
	// a clock's daemon: nothing
	d.board, d.name = board.Luna, "lenovo-clock-1a2b"
	before := len(r.calls)
	d.hostNameFollows()
	if len(r.calls) != before || r.kernel != "halo-0001" {
		t.Fatal("the clock's daemon was renamed")
	}
}
