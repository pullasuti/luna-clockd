package main

import (
	"bytes"
	"crypto/ed25519"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/release"
)

// uploadDirs points the RAM place at a temp dir and gives the clockd dir.
func uploadDirs(t *testing.T) (ram, dir string) {
	t.Helper()
	old := uploadRAM
	t.Cleanup(func() { uploadRAM = old })
	uploadRAM = filepath.Join(t.TempDir(), "clockd-upload.tar.gz")
	return uploadRAM, filepath.Join(t.TempDir(), "clockd")
}

func TestCreateUploadPlace(t *testing.T) {
	ram, dir := uploadDirs(t)
	flash := uploadFlash(dir)
	place := func(what string, size int64, want string) {
		t.Helper()
		f, room, err := createUpload(dir, size)
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		f.Close()
		if f.Name() != want || room < size {
			t.Errorf("%s: %s with room for %d, want %s", what, f.Name(), room, want)
		}
		if other := map[string]string{ram: flash, flash: ram}[want]; exists(other) {
			t.Errorf("%s: a file at %s too", what, other)
		}
	}
	place("a known size", 15<<20, ram)
	if fi, err := os.Stat(ram); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the RAM file: %v %v, want 0600", fi, err)
	}
	place("an unknown size", -1, flash) // and the one in RAM is dropped
	place("a known size again", 1, ram) // and the one on flash
	// more than /tmp has
	if f, _, err := createUpload(dir, 1<<60); err != nil || f.Name() != flash {
		t.Errorf("a huge size: %v %v, want %s", f, err, flash)
	}
	// no /tmp to write to
	uploadRAM = filepath.Join(t.TempDir(), "gone", "x")
	ram = uploadRAM
	place("no RAM place", 1, flash)
}

// /tmp is everyone's: a link waiting under the name is replaced, not followed.
func TestCreateUploadLink(t *testing.T) {
	ram, dir := uploadDirs(t)
	victim := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(victim, []byte("mine"), 0o600)
	if err := os.Symlink(victim, ram); err != nil {
		t.Fatal(err)
	}
	f, _, err := createUpload(dir, 5)
	if err != nil {
		t.Fatal(err)
	}
	f.WriteString("evil!")
	f.Close()
	if b, _ := os.ReadFile(victim); string(b) != "mine" {
		t.Errorf("the link's target now holds %q", b)
	}
	if fi, err := os.Lstat(ram); err != nil || !fi.Mode().IsRegular() {
		t.Errorf("the upload is %v %v, want a file of its own", fi, err)
	}
}

// testPackage is a signed package whose clockd is a script that says v.
func testPackage(t *testing.T, v string, key ed25519.PrivateKey) []byte {
	t.Helper()
	return testPackageFor(t, v, release.Model, key)
}

// testPackageFor is testPackage for a model's package, with the script that
// model's packages carry next to clockd (start.sh, or run.sh on the Smart
// Clock with Alexa): a package without it would be one no device's stage
// makes.
func testPackageFor(t *testing.T, v, model string, key ed25519.PrivateKey) []byte {
	t.Helper()
	d := t.TempDir()
	os.WriteFile(filepath.Join(d, "clockd"), []byte("#!/bin/sh\necho "+v+"\n"), 0o755)
	script := "start.sh"
	if model == release.ModelAlexa {
		script = "run.sh"
	}
	os.WriteFile(filepath.Join(d, script), []byte("#!/bin/sh\n"), 0o755)
	var b bytes.Buffer
	if _, err := release.PackModel(&b, d, v, model, key, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

// The whole route of System > Update: the package waits in RAM (on /data
// without a size), Install puts its clockd in place, and nothing of it is left
// behind, nor by a refusal or Cancel.
func TestUpdateUploadInstall(t *testing.T) {
	pub, key, _ := ed25519.GenerateKey(nil)
	_, other, _ := ed25519.GenerateKey(nil)
	oldK := updateKeys
	t.Cleanup(func() { updateKeys = oldK })
	updateKeys = func() []ed25519.PublicKey { return []ed25519.PublicKey{pub} }
	for _, tc := range []struct {
		name   string
		inRAM  bool
		sizeOf func([]byte) int64
	}{
		{"with its size", true, func(p []byte) int64 { return int64(len(p)) }},
		{"without", false, func([]byte) int64 { return -1 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ram, dir := uploadDirs(t)
			clean := func(after string) {
				t.Helper()
				for _, p := range []string{ram, uploadFlash(dir), filepath.Join(dir, "update", "new")} {
					if exists(p) {
						t.Errorf("after %s: %s is left", after, p)
					}
				}
			}
			os.MkdirAll(dir, 0o755)
			os.WriteFile(filepath.Join(dir, "clockd"), []byte("old"), 0o755)
			b := &webBackend{d: statusDaemon(t, board.Luna), dir: dir, restart: func() {}}
			up := func(p []byte) (map[string]any, error) { return b.UpdateUpload(bytes.NewReader(p), tc.sizeOf(p)) }

			if _, err := up(testPackage(t, "99.0.0", other)); err == nil || !strings.Contains(err.Error(), "sign") {
				t.Errorf("another key's package: %v", err)
			}
			clean("a refusal")
			if _, err := b.UpdateInstall(false); err == nil {
				t.Error("installed without a package")
			}

			p := testPackage(t, "99.0.0", key)
			if _, err := up(p); err != nil {
				t.Fatal(err)
			}
			b.UpdateCancel()
			clean("Cancel")

			m, err := up(p)
			if err != nil || m["pending"].(map[string]any)["version"] != "99.0.0" {
				t.Fatalf("upload: %v %v", m, err)
			}
			if exists(ram) != tc.inRAM || exists(uploadFlash(dir)) == tc.inRAM {
				t.Errorf("waiting in RAM %v, on flash %v; want RAM %v", exists(ram), exists(uploadFlash(dir)), tc.inRAM)
			}
			if m, err = b.UpdateInstall(false); err != nil || m["restarting"] != true {
				t.Fatalf("install: %v %v", m, err)
			}
			if raw, _ := os.ReadFile(filepath.Join(dir, "clockd")); !strings.Contains(string(raw), "echo 99.0.0") {
				t.Errorf("clockd is %q", raw)
			}
			clean("the install")
		})
	}
}

// An older package waits on: the page asks, then installs it.
func TestUpdateUploadDowngradeKept(t *testing.T) {
	ram, dir := uploadDirs(t)
	pub, key, _ := ed25519.GenerateKey(nil)
	oldK := updateKeys
	t.Cleanup(func() { updateKeys = oldK })
	updateKeys = func() []ed25519.PublicKey { return []ed25519.PublicKey{pub} }
	b := &webBackend{d: statusDaemon(t, board.Luna), dir: dir, restart: func() {}}
	p := testPackage(t, "0.0.1", key)
	if _, err := b.UpdateUpload(bytes.NewReader(p), int64(len(p))); err != nil {
		t.Fatal(err)
	}
	if _, err := b.UpdateInstall(false); err == nil || !exists(ram) {
		t.Fatalf("a downgrade unasked: %v, still waiting %v", err, exists(ram))
	}
	if _, err := b.UpdateInstall(true); err != nil || exists(ram) {
		t.Errorf("the downgrade: %v, left behind %v", err, exists(ram))
	}
}
