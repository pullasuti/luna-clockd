package main

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"golang.org/x/crypto/ssh"

	"lenovo-satellite/internal/board"
)

func pubLine(t *testing.T, k any, comment string) string {
	t.Helper()
	pk, err := ssh.NewPublicKey(k)
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pk))) + " " + comment
}

func TestParseNewKey(t *testing.T) {
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	good := pubLine(t, pub, "timo@desk")
	k, err := parseNewKey("  " + good + "  ")
	if err != nil || k.Type != "ssh-ed25519" || k.Comment != "timo@desk" || !strings.HasPrefix(k.Fingerprint, "SHA256:") || k.line != good {
		t.Fatalf("good key: %+v %v", k, err)
	}
	weak, _ := rsa.GenerateKey(rand.Reader, 1024)
	for name, in := range map[string]string{
		"empty":     "",
		"two lines": good + "\n" + good,
		"options":   `command="ls" ` + good,
		"private":   "-----BEGIN OPENSSH PRIVATE KEY-----",
		"garbage":   "ssh-ed25519 notbase64!!",
		"weak rsa":  pubLine(t, &weak.PublicKey, "old"),
		"two keys":  good + " " + good,
	} {
		if _, err := parseNewKey(in); err == nil {
			t.Errorf("%s: accepted", name)
		}
	}
	// control characters leave the comment
	k, err = parseNewKey(strings.TrimSuffix(good, "timo@desk") + "a\x1b[31mb")
	if err != nil || k.Comment != "a[31mb" {
		t.Errorf("comment %q %v", k.Comment, err)
	}
}

func TestIsDropbear(t *testing.T) {
	multi, dot := "dropbearmulti", "dropbear"
	for exe, want := range map[string][2]bool{ // [the clock's, the Dot's]
		"/data/local/clockd/bin/dropbearmulti":           {true, false},
		"/data/local/clockd/bin/dropbearmulti (deleted)": {true, false}, // binary replaced by an update, still running
		"/system/bin/sh": {false, false},
		"/data/local/clockd/bin/busybox (deleted)": {false, false},
		"/data/local/clockd/bin/dropbearmulti.tmp": {false, false},
		"/usr/sbin/dropbear":                       {false, true},
		"/usr/sbin/dropbear (deleted)":             {false, true},
		"/usr/bin/dropbearkey":                     {false, false},
		"/usr/sbin/dropbear.dbclient":              {false, false},
	} {
		if got := [2]bool{isServer(exe, multi), isServer(exe, dot)}; got != want {
			t.Errorf("%s: clock %v, Dot %v; want clock %v, Dot %v", exe, got[0], got[1], want[0], want[1])
		}
	}
}

func TestSSHKeysFile(t *testing.T) {
	dir := t.TempDir()
	s := &sshCtl{dir: dir}
	if keys, err := s.readKeys(); err != nil || len(keys) != 0 {
		t.Fatalf("no file: %v %v", keys, err)
	}
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	k, _ := parseNewKey(pubLine(t, pub, "a"))
	os.MkdirAll(filepath.Join(dir, "ssh"), 0o700)
	// a hand-made file: a comment, a key with options, a broken line
	hand := "# mine\n" + `from="10.0.0.0/8" ` + pubLine(t, pub, "opt") + "\nbroken line\n"
	os.WriteFile(s.keysPath(), []byte(hand), 0o600)
	keys, err := s.readKeys()
	if err != nil || len(keys) != 2 || !keys[0].Options || keys[1].Type != "unreadable" {
		t.Fatalf("hand file: %+v %v", keys, err)
	}
	if err := s.writeKeys(append(keys[1:], k)); err != nil {
		t.Fatal(err)
	}
	keys, _ = s.readKeys()
	if len(keys) != 2 || keys[1].Fingerprint != k.Fingerprint {
		t.Fatalf("after write: %+v", keys)
	}
	if fi, _ := os.Stat(s.keysPath()); fi.Mode().Perm() != 0o600 {
		t.Errorf("mode %v", fi.Mode())
	}
	if !s.enabled() || s.available() {
		t.Error("enabled/available")
	}
}

// On the Dot the kept authorized_keys (under /data, group-writable there, which
// dropbear refuses) is copied to a clean directory the server reads, on every
// write; the server's -D names that copy.
func TestSSHServeCopy(t *testing.T) {
	saved := dotSSH
	t.Cleanup(func() { dotSSH = saved })
	keep, serve := t.TempDir(), filepath.Join(t.TempDir(), "serve")
	dotSSH.keysDir, dotSSH.serveDir = keep, serve
	s := &sshCtl{dir: t.TempDir(), conn: board.Biscuit}
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	k, err := parseNewKey(pubLine(t, pub, "timo@pc"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.writeKeys([]sshKey{k}); err != nil {
		t.Fatal(err)
	}
	kept, _ := os.ReadFile(filepath.Join(keep, "authorized_keys"))
	got, err := os.ReadFile(filepath.Join(serve, "authorized_keys"))
	if err != nil || string(got) != string(kept) || len(got) == 0 {
		t.Fatalf("served copy %q (%v), kept %q", got, err, kept)
	}
	if fi, _ := os.Stat(serve); fi.Mode().Perm() != 0o700 {
		t.Fatalf("serve dir mode %v", fi.Mode().Perm())
	}
	if err := s.writeKeys(nil); err != nil {
		t.Fatal(err)
	}
	if got, _ := os.ReadFile(filepath.Join(serve, "authorized_keys")); len(got) != 0 {
		t.Fatalf("a removed key stays served: %q", got)
	}
	if !slices.Contains(saved.server, dotSSHServeDir) || saved.serveDir != dotSSHServeDir {
		t.Fatalf("the Dot's dropbear does not read the copy: %v", saved.server)
	}
	if clockSSH("/x").serveDir != "" {
		t.Fatal("the clock's dropbear reads its keys in place")
	}
}

// The stand-in for the SSH server in TestSSHOutdated: this test program under
// the server's name. Like dropbear it goes into the background and writes its
// pid file.
func TestSSHStandIn(t *testing.T) {
	pidFile := os.Getenv("SSH_STAND_IN")
	if pidFile == "" {
		t.Skip("only as a stand-in")
	}
	if os.Getenv("SSH_STAND_IN_BACK") == "" {
		exe, _ := os.Executable()
		c := exec.Command(exe, "-test.run=^TestSSHStandIn$")
		c.Env = append(os.Environ(), "SSH_STAND_IN_BACK=1")
		if err := c.Start(); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(pidFile, []byte(strconv.Itoa(c.Process.Pid)), 0o600); err != nil {
			t.Fatal(err)
		}
		return
	}
	time.Sleep(20 * time.Second)
}

// An update replaces the server's program while the server runs: sync starts it
// anew, from the new file. Without an update the running one is left alone.
func TestSSHOutdated(t *testing.T) {
	if runtime.GOARCH == "arm" {
		t.Skip("under qemu-arm the program a process runs is the emulator")
	}
	saved := dotSSH
	t.Cleanup(func() { dotSSH = saved })
	dir := t.TempDir()
	bin := filepath.Join(dir, "dropbearmulti")
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	b, err := os.ReadFile(self)
	if err != nil {
		t.Fatal(err)
	}
	install := func() { // as an update does it: a new file under the same name
		if err := os.WriteFile(bin+".tmp", b, 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.Rename(bin+".tmp", bin); err != nil {
			t.Fatal(err)
		}
	}
	install()
	dotSSH = sshPlaces{server: []string{bin, "-test.run=^TestSSHStandIn$"}, keysDir: dir,
		pidFile: filepath.Join(dir, "pid"), exe: "dropbearmulti", packaged: true}
	t.Setenv("SSH_STAND_IN", dotSSH.pidFile)
	s := &sshCtl{dir: t.TempDir(), conn: board.Biscuit}
	t.Cleanup(func() { s.stop() })
	pub, _, _ := ed25519.GenerateKey(rand.Reader)
	k, err := parseNewKey(pubLine(t, pub, "a@b"))
	if err != nil {
		t.Fatal(err)
	}
	if err := s.writeKeys([]sshKey{k}); err != nil {
		t.Fatal(err)
	}
	sync := func() int {
		t.Helper()
		if err := s.sync(); err != nil {
			t.Fatal(err)
		}
		return s.pid()
	}
	first := sync()
	if first == 0 || s.outdated() {
		t.Fatalf("started: pid %d, outdated %v", first, s.outdated())
	}
	if again := sync(); again != first {
		t.Errorf("restarted without an update: %d, then %d", first, again)
	}
	install()
	if !s.outdated() {
		t.Fatal("the replaced program is not noticed")
	}
	if next := sync(); next == 0 || next == first || s.outdated() {
		t.Errorf("after the update: pid %d (was %d), outdated %v", next, first, s.outdated())
	}
	// a server that is not clockd's to update is never outdated
	install()
	dotSSH.packaged = false
	if s.outdated() {
		t.Error("a server from elsewhere counts as outdated")
	}
}
