package release

import (
	"bytes"
	"crypto/ed25519"
	"debug/elf"
	"encoding/binary"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
)

// Two architectures, one package format: the clock's (GOARCH arm64, the
// package says arm64) and the Echo Dot 2's (GOARCH arm, armv7).

func TestArchAndPackageName(t *testing.T) {
	for goarch, want := range map[string]string{"arm64": "arm64", "arm": "armv7", "amd64": "amd64"} {
		if got := archName(goarch); got != want {
			t.Errorf("archName(%s) = %s, want %s", goarch, got, want)
		}
	}
	if got := PackageName("1.8.0", archName("arm64")); got != "clockd-1.8.0-arm64.tar.gz" {
		t.Errorf("the clock's package is %q", got) // deployed clocks look for exactly this name
	}
	if got := PackageName("1.8.0", archName("arm")); got != "clockd-1.8.0-armv7.tar.gz" {
		t.Errorf("the Dot's package is %q", got)
	}
	if Arch() != archName(runtime.GOARCH) {
		t.Errorf("Arch() = %s on GOARCH=%s", Arch(), runtime.GOARCH)
	}
}

// minimalELF writes an executable file that is nothing but an ELF header of
// the given class and machine: all CheckELF reads.
func minimalELF(t *testing.T, class elf.Class, machine elf.Machine) []byte {
	t.Helper()
	ident := [16]byte{0x7f, 'E', 'L', 'F', byte(class), byte(elf.ELFDATA2LSB), byte(elf.EV_CURRENT), byte(elf.ELFOSABI_NONE)}
	var buf bytes.Buffer
	if class == elf.ELFCLASS64 {
		binary.Write(&buf, binary.LittleEndian, &elf.Header64{Ident: ident, Type: uint16(elf.ET_EXEC), Machine: uint16(machine), Version: uint32(elf.EV_CURRENT), Ehsize: 64})
	} else {
		binary.Write(&buf, binary.LittleEndian, &elf.Header32{Ident: ident, Type: uint16(elf.ET_EXEC), Machine: uint16(machine), Version: uint32(elf.EV_CURRENT), Ehsize: 52})
	}
	return buf.Bytes()
}

func TestCheckELF(t *testing.T) {
	cases := []struct {
		name     string
		b        []byte
		accepted string // the GOARCH that takes it ("" = neither)
	}{
		{"aarch64 64-bit (the clock's build)", minimalELF(t, elf.ELFCLASS64, elf.EM_AARCH64), "arm64"},
		{"ARM 32-bit (the Dot's build)", minimalELF(t, elf.ELFCLASS32, elf.EM_ARM), "arm"},
		{"x86-64 (a PC build)", minimalELF(t, elf.ELFCLASS64, elf.EM_X86_64), ""},
		{"ARM 64-bit (no Go build makes this)", minimalELF(t, elf.ELFCLASS64, elf.EM_ARM), ""},
		{"aarch64 32-bit", minimalELF(t, elf.ELFCLASS32, elf.EM_AARCH64), ""},
	}
	dir := t.TempDir()
	for i, c := range cases {
		p := filepath.Join(dir, "clockd"+strconv.Itoa(i))
		if err := os.WriteFile(p, c.b, 0o755); err != nil {
			t.Fatal(err)
		}
		for _, goarch := range []string{"arm64", "arm"} {
			err := checkELF(p, goarch)
			if (err == nil) != (goarch == c.accepted) {
				t.Errorf("GOARCH=%s, %s: %v", goarch, c.name, err)
				continue
			}
			if err != nil && !strings.Contains(err.Error(), "not "+archName(goarch)) {
				t.Errorf("GOARCH=%s, %s: %v (the message should name the wanted architecture)", goarch, c.name, err)
			}
		}
		// CheckELF is the same check for the running architecture
		if err, err2 := CheckELF(p), checkELF(p, runtime.GOARCH); (err == nil) != (err2 == nil) {
			t.Errorf("CheckELF and checkELF(GOARCH=%s) disagree on %s", runtime.GOARCH, c.name)
		}
	}
	notELF := filepath.Join(dir, "notelf")
	os.WriteFile(notELF, []byte("new clockd"), 0o755)
	if err := CheckELF(notELF); err == nil || !strings.HasPrefix(err.Error(), "notelf: not an executable") {
		t.Errorf("not an ELF: %v", err)
	}
	if err := CheckELF(filepath.Join(dir, "none")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("missing file: %v", err)
	}
}

// A package built for the other architecture is refused before anything is
// swapped, on either device; its own architecture's installs.
func TestInstallArchitectures(t *testing.T) {
	pub, priv := newKey(t)
	clockBin := minimalELF(t, elf.ELFCLASS64, elf.EM_AARCH64)
	dotBin := minimalELF(t, elf.ELFCLASS32, elf.EM_ARM)
	packages := map[string]struct {
		pkg   []byte
		clock string
	}{
		"clockd-1.8.0-arm64.tar.gz": {pkg(t, map[string]string{"clockd": string(clockBin), "start.sh": "same"}, "1.8.0", priv), string(clockBin)},
		"clockd-1.8.0-armv7.tar.gz": {pkg(t, map[string]string{"clockd": string(dotBin), "start.sh": "same"}, "1.8.0", priv), string(dotBin)},
	}
	for arch, want := range map[string]string{"arm64": "clockd-1.8.0-arm64.tar.gz", "arm": "clockd-1.8.0-armv7.tar.gz"} {
		for name, pk := range packages {
			dir := t.TempDir()
			writeTree(t, dir, map[string]string{"clockd": "old clockd"})
			_, err := Install(bytes.NewReader(pk.pkg), dir, Options{Keys: []ed25519.PublicKey{pub}, Arch: arch})
			if name == want {
				if err != nil {
					t.Errorf("GOARCH=%s: its own package: %v", arch, err)
				} else if got := read(t, filepath.Join(dir, "clockd")); got != pk.clock {
					t.Errorf("GOARCH=%s: the package's clockd was not installed", arch)
				}
				continue
			}
			if err == nil {
				t.Fatalf("GOARCH=%s installed %s", arch, name)
			}
			if read(t, filepath.Join(dir, "clockd")) != "old clockd" || exists(filepath.Join(dir, "update/trial")) {
				t.Errorf("GOARCH=%s: %s changed the clock", arch, name)
			}
			if !strings.Contains(err.Error(), "not "+archName(arch)) {
				t.Errorf("GOARCH=%s: %s: %v", arch, name, err)
			}
		}
	}
}

// An executable installs as one whatever permissions the build machine's copy
// has: apmd was packed as 0644 up to 1.8.19, and an update that changed it
// would have left the clock's microphones without their helper.
func TestPackExecutables(t *testing.T) {
	pub, priv := newKey(t)
	bin := string(minimalELF(t, elf.ELFCLASS64, elf.EM_AARCH64))
	src := t.TempDir()
	files := map[string]string{"clockd": bin, "aec/apmd": bin, "bin/soundd": bin,
		"aec/yamnet.tflite": "a model", "start.sh": "#!/sbin/busybox sh"}
	writeTree(t, src, files)
	for p := range files {
		if err := os.Chmod(filepath.Join(src, p), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	var b bytes.Buffer
	if _, err := Pack(&b, src, "1.9.0", priv, nil); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"clockd": "old clockd", "aec/apmd": "old apmd"})
	if _, err := Install(&b, dir, Options{Keys: []ed25519.PublicKey{pub}, Arch: "arm64"}); err != nil {
		t.Fatal(err)
	}
	for p, c := range files {
		fi, err := os.Stat(filepath.Join(dir, p))
		if err != nil {
			t.Fatal(err)
		}
		if runs := fi.Mode()&0o111 != 0; runs != (c == bin) {
			t.Errorf("%s installed with mode %v", p, fi.Mode())
		}
	}
}
