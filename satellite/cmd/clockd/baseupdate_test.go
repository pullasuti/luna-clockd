package main

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lenovo-satellite/internal/baseupdate"
	"lenovo-satellite/internal/board"
)

// testBaseBundle is a halo base update for version v, signed with key.
func testBaseBundle(t *testing.T, v string, key ed25519.PrivateKey) []byte {
	t.Helper()
	var rb bytes.Buffer
	z := gzip.NewWriter(&rb)
	tw := tar.NewWriter(z)
	for _, n := range baseupdate.Required {
		body := []byte("x\n")
		if n == "etc/techo5-release" {
			body = []byte("halo-base " + v + " (techo5-dot v1.0.89 57443e5)\n")
		}
		tw.WriteHeader(&tar.Header{Name: n, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg})
		tw.Write(body)
	}
	tw.Close()
	z.Close()
	sum := sha256.Sum256(rb.Bytes())
	name := "halo-base-" + v + ".tar.gz"
	raw, _ := json.Marshal(map[string]any{"version": v, "title": "halo base " + v, "format": baseupdate.Format,
		"rootfs": map[string]any{baseupdate.RootfsKey: map[string]any{"url": name, "sha256": hex.EncodeToString(sum[:]), "size": rb.Len()}}})
	var b bytes.Buffer
	ow := tar.NewWriter(&b)
	for _, f := range []struct {
		n string
		d []byte
	}{{"manifest.json", raw}, {"manifest.json.sig", []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(key, raw)))}, {name, rb.Bytes()}} {
		ow.WriteHeader(&tar.Header{Name: f.n, Mode: 0o644, Size: int64(len(f.d)), Typeflag: tar.TypeReg})
		ow.Write(f.d)
	}
	ow.Close()
	return b.Bytes()
}

// baseRig: a halo Dot's slot store in a temp dir, booted from b (halo base
// 0.1.0), techo5-dot in a; a fake slotctl that does what the real one does
// to the store; the reboot recorded.
func baseRig(t *testing.T) (*webBackend, string, chan struct{}, ed25519.PrivateKey) {
	t.Helper()
	d := t.TempDir()
	store := filepath.Join(d, "store")
	for _, x := range []string{"a", "b"} {
		os.MkdirAll(filepath.Join(store, "slots", x, "etc"), 0o755)
		os.WriteFile(filepath.Join(store, "slots", x+".state"), []byte("good\n"), 0o644)
	}
	os.WriteFile(filepath.Join(store, ".techo5-store"), nil, 0o644)
	os.WriteFile(filepath.Join(store, "active"), []byte("b\n"), 0o644)
	os.WriteFile(filepath.Join(store, "slots", "a", "etc", "techo5-release"), []byte("techo5-dot v1.0.89 (57443e5)\n"), 0o644)
	os.WriteFile(filepath.Join(store, "slots", "b", "etc", "techo5-release"), []byte("halo-base 0.1.0 (techo5-dot v1.0.89 57443e5)\n"), 0o644)
	os.WriteFile(filepath.Join(d, "booted"), []byte("b\n"), 0o644)
	os.WriteFile(filepath.Join(d, "release"), []byte("halo-base 0.1.0 (techo5-dot v1.0.89 57443e5)\n"), 0o644)
	slotctl := filepath.Join(d, "slotctl")
	os.WriteFile(slotctl, []byte("#!/bin/sh\n[ \"$1\" = install ] && [ -s \"$2\" ] || exit 1\n"+
		"echo 'trial 2' > "+store+"/slots/a.state; echo a > "+store+"/active; echo 'slotctl: slot a: trial 2'\n"), 0o755)
	oldS, oldB, oldR, oldC, oldRb, oldK := baseStore, baseBootedFile, baseReleaseFile, baseSlotctl, baseReboot, baseKeys
	t.Cleanup(func() {
		baseStore, baseBootedFile, baseReleaseFile, baseSlotctl, baseReboot, baseKeys = oldS, oldB, oldR, oldC, oldRb, oldK
	})
	pub, priv, _ := ed25519.GenerateKey(nil)
	rebooted := make(chan struct{}, 1)
	baseStore, baseBootedFile, baseReleaseFile, baseSlotctl = store, filepath.Join(d, "booted"), filepath.Join(d, "release"), slotctl
	baseReboot = func(*daemon) { rebooted <- struct{}{} }
	baseKeys = func() []ed25519.PublicKey { return []ed25519.PublicKey{pub} }
	uploadDirs(t)
	dd := statusDaemon(t, board.Biscuit)
	return &webBackend{d: dd, dir: filepath.Join(d, "clockd")}, store, rebooted, priv
}

func TestBaseUpdate(t *testing.T) {
	b, store, rebooted, key := baseRig(t)
	st := b.UpdateStatus()["base"].(map[string]any)
	if st["version"] != "0.1.0" || st["slot"] != "b" || st["other"].(map[string]any)["release"] != "techo5-dot v1.0.89 (57443e5)" {
		t.Fatalf("status: %v", st)
	}
	// a bundle signed by an unknown key is refused, and leaves nothing behind
	_, other, _ := ed25519.GenerateKey(nil)
	if _, err := b.UpdateUpload(bytes.NewReader(testBaseBundle(t, "0.1.1", other)), -1); err == nil || !strings.Contains(err.Error(), "not signed") {
		t.Errorf("unknown key: %v", err)
	}
	if _, err := os.Stat(baseTarPath(b.dir)); err == nil {
		t.Error("a refused tarball left on /data")
	}
	// the same version: shown, not installable
	if _, err := b.UpdateUpload(bytes.NewReader(testBaseBundle(t, "0.1.0", key)), -1); err != nil {
		t.Fatal(err)
	}
	if _, err := b.UpdateInstall(false); err == nil || !strings.Contains(err.Error(), "already running") {
		t.Errorf("same version: %v", err)
	}
	// the real thing
	bundle := testBaseBundle(t, "0.1.1", key)
	m, err := b.UpdateUpload(bytes.NewReader(bundle), int64(len(bundle)))
	if err != nil {
		t.Fatal(err)
	}
	if p := m["base"].(map[string]any)["pending"].(map[string]any); p["version"] != "0.1.1" || p["downgrade"] != false {
		t.Errorf("pending: %v", p)
	}
	if exists(uploadRAM) || exists(uploadFlash(b.dir)) {
		t.Error("the bundle was kept beside its tarball")
	}
	if m, err := b.UpdateInstall(false); err != nil || m["base_installing"] != "0.1.1" {
		t.Fatalf("install: %v %v", m, err)
	}
	select {
	case <-rebooted:
	case <-time.After(10 * time.Second):
		t.Fatal("no reboot after the write")
	}
	if s, _ := os.ReadFile(filepath.Join(store, "slots", "a.state")); strings.TrimSpace(string(s)) != "trial 2" {
		t.Errorf("slot a: %q", s)
	}
	r, ok := baseupdate.ReadRecord(b.dir)
	if !ok || r.To != "0.1.1" || r.Slot != "a" || r.Over != "techo5-dot v1.0.89 (57443e5)" {
		t.Errorf("record: %+v", r)
	}
	if _, err := os.Stat(baseTarPath(b.dir)); err == nil {
		t.Error("the tarball stayed after the write")
	}
	if last := b.UpdateStatus()["base"].(map[string]any)["last"].(map[string]any); last["outcome"] != "pending" {
		t.Errorf("before the reboot: %v", last)
	}
	// while slot b is on trial (as after a reboot into an update), nothing is installed
	os.WriteFile(filepath.Join(store, "slots", "b.state"), []byte("trial 1\n"), 0o644)
	if _, err := b.UpdateUpload(bytes.NewReader(testBaseBundle(t, "0.1.2", key)), -1); err == nil || !strings.Contains(err.Error(), "not yet good") {
		t.Errorf("on trial: %v", err)
	}
}

// the clock takes no base image
func TestBaseUpdateNotOnClock(t *testing.T) {
	b, _, _, key := baseRig(t)
	b.d = statusDaemon(t, board.Luna)
	if _, err := b.UpdateUpload(bytes.NewReader(testBaseBundle(t, "0.1.1", key)), -1); err == nil || !strings.Contains(err.Error(), "Echo Dot 2") {
		t.Errorf("clock: %v", err)
	}
	if _, ok := b.UpdateStatus()["base"]; ok {
		t.Error("the clock's status has a base part")
	}
}
