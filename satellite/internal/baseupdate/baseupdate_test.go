package baseupdate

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
)

// rootfs is a tiny base tarball: the Required files and a release line.
func rootfs(t *testing.T, line string, skip string) []byte {
	t.Helper()
	var b bytes.Buffer
	z := gzip.NewWriter(&b)
	tw := tar.NewWriter(z)
	for _, n := range Required {
		if n == skip {
			continue
		}
		body := []byte("#!/bin/sh\n")
		if n == "etc/techo5-release" {
			body = []byte(line + "\n")
		}
		tw.WriteHeader(&tar.Header{Name: "./" + n, Mode: 0o755, Size: int64(len(body)), Typeflag: tar.TypeReg})
		tw.Write(body)
	}
	tw.Close()
	z.Close()
	return b.Bytes()
}

type bundleOpt struct {
	version, format string
	key             ed25519.PrivateKey
	tarball         []byte
	badSum, swap    bool
}

func bundle(t *testing.T, o bundleOpt) []byte {
	t.Helper()
	sum := sha256.Sum256(o.tarball)
	h := hex.EncodeToString(sum[:])
	if o.badSum {
		h = strings.Repeat("0", 64)
	}
	name := "halo-base-" + o.version + ".tar.gz"
	m := map[string]any{"version": o.version, "title": "halo base " + o.version, "format": o.format, "notes": "n",
		"rootfs": map[string]any{RootfsKey: map[string]any{"url": name, "sha256": h, "size": len(o.tarball)}}}
	raw, _ := json.MarshalIndent(m, "", "  ")
	sig := []byte(base64.StdEncoding.EncodeToString(ed25519.Sign(o.key, raw)) + "\n")
	var b bytes.Buffer
	tw := tar.NewWriter(&b)
	add := func(n string, d []byte) {
		tw.WriteHeader(&tar.Header{Name: n, Mode: 0o644, Size: int64(len(d)), Typeflag: tar.TypeReg})
		tw.Write(d)
	}
	if o.swap {
		add("manifest.json.sig", sig)
		add("manifest.json", raw)
	} else {
		add("manifest.json", raw)
		add("manifest.json.sig", sig)
	}
	add(name, o.tarball)
	tw.Close()
	return b.Bytes()
}

func TestCheck(t *testing.T) {
	pub, priv, _ := ed25519.GenerateKey(nil)
	_, other, _ := ed25519.GenerateKey(nil)
	keys := []ed25519.PublicKey{pub}
	good := rootfs(t, "halo-base 0.1.1 (techo5-dot v1.0.89 57443e5)", "")
	out := filepath.Join(t.TempDir(), "update", "base.tar.gz")

	b := bundle(t, bundleOpt{version: "0.1.1", format: Format, key: priv, tarball: good})
	if !IsBundle(b[:512]) {
		t.Fatal("IsBundle: a bundle not recognised")
	}
	p, err := Check(bytes.NewReader(b), keys, "0.1.0", out)
	if err != nil {
		t.Fatal(err)
	}
	if p.Manifest.Version != "0.1.1" || p.Downgrade || p.Same || !strings.HasPrefix(p.Release, "halo-base 0.1.1") {
		t.Errorf("plan: %+v", p)
	}
	if got, _ := os.ReadFile(out); !bytes.Equal(got, good) {
		t.Error("the tarball was not written as it came")
	}
	// over techo5-dot (no halo version): neither newer nor older
	if p, err := Check(bytes.NewReader(b), keys, "", out); err != nil || p.Downgrade || p.Same {
		t.Errorf("from techo5: %+v %v", p, err)
	}
	if p, _ := Check(bytes.NewReader(b), keys, "0.2.0", out); p == nil || !p.Downgrade {
		t.Error("an older base not flagged a downgrade")
	}
	if p, _ := Check(bytes.NewReader(b), keys, "0.1.1", out); p == nil || !p.Same {
		t.Error("the same base not flagged")
	}

	bad := map[string][]byte{
		"not signed by a key":    bundle(t, bundleOpt{version: "0.1.1", format: Format, key: other, tarball: good}),
		"manifest format":        bundle(t, bundleOpt{version: "0.1.1", format: "techo5-manifest-1", key: priv, tarball: good}),
		"sha256":                 bundle(t, bundleOpt{version: "0.1.1", format: Format, key: priv, tarball: good, badSum: true}),
		"where manifest.json":    bundle(t, bundleOpt{version: "0.1.1", format: Format, key: priv, tarball: good, swap: true}),
		"halo-mark-good missing": bundle(t, bundleOpt{version: "0.1.1", format: Format, key: priv, tarball: rootfs(t, "halo-base 0.1.1", "usr/local/sbin/halo-mark-good")}),
		"is not halo-base 0.1.2": bundle(t, bundleOpt{version: "0.1.2", format: Format, key: priv, tarball: good}),
		"not a gzip tarball":     bundle(t, bundleOpt{version: "0.1.1", format: Format, key: priv, tarball: []byte("plain text, no gzip")}),
		"not a halo base update": []byte("x"),
	}
	for want, b := range bad {
		os.Remove(out)
		_, err := Check(bytes.NewReader(b), keys, "0.1.0", out)
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%s: %v", want, err)
		}
		if _, serr := os.Stat(out); serr == nil {
			t.Errorf("%s: the refused tarball was left behind", want)
		}
	}
	gz := rootfs(t, "x", "")
	if IsBundle(append(gz, make([]byte, 512)...)) {
		t.Error("a gzip package taken for a bundle")
	}
}

func TestSlots(t *testing.T) {
	d := t.TempDir()
	store, run := filepath.Join(d, "store"), filepath.Join(d, "slot")
	if s := ReadSlots(store, run); s.Store || s.Ready() == nil {
		t.Errorf("no store: %+v", s)
	}
	for _, x := range []string{"a", "b"} {
		os.MkdirAll(filepath.Join(store, "slots", x, "etc"), 0o755)
	}
	os.WriteFile(filepath.Join(store, ".techo5-store"), nil, 0o644)
	os.WriteFile(filepath.Join(store, "active"), []byte("b\n"), 0o644)
	os.WriteFile(run, []byte("b\n"), 0o644)
	os.WriteFile(filepath.Join(store, "slots", "a.state"), []byte("good\n"), 0o644)
	os.WriteFile(filepath.Join(store, "slots", "b.state"), []byte("good\n"), 0o644)
	os.WriteFile(filepath.Join(store, "slots", "a", "etc", "techo5-release"), []byte("techo5-dot v1.0.89 (57443e5)\n"), 0o644)
	os.WriteFile(filepath.Join(store, "slots", "b", "etc", "techo5-release"), []byte("halo-base 0.1.0 (techo5-dot v1.0.89 57443e5)\n"), 0o644)
	s := ReadSlots(store, run)
	if err := s.Ready(); err != nil || s.Other() != "a" || Version(s.Release["b"]) != "0.1.0" || Version(s.Release["a"]) != "" {
		t.Errorf("%+v %v", s, err)
	}
	os.WriteFile(filepath.Join(store, "slots", "b.state"), []byte("trial 1\n"), 0o644)
	if err := ReadSlots(store, run).Ready(); err == nil || !strings.Contains(err.Error(), "not yet good") {
		t.Errorf("a slot on trial: %v", err)
	}
}

func TestOutcome(t *testing.T) {
	r := Record{To: "0.1.1", Slot: "a", At: time.Now()}
	st := func(active, booted, a string) Slots {
		return Slots{Store: true, Active: active, Booted: booted, State: map[string]string{"a": a, "b": "good"}}
	}
	cases := []struct {
		s       Slots
		running string
		want    string
	}{
		{st("a", "b", "trial 2"), "0.1.0", "pending"}, // written, not yet rebooted
		{st("a", "a", "trial 1"), "0.1.1", "trial"},   // up, not yet committed
		{st("a", "a", "good"), "0.1.1", "ok"},
		{st("b", "b", "bad"), "0.1.0", "failed"}, // two tries, back on b
	}
	for i, c := range cases {
		if got := r.Outcome(c.s, c.running); got != c.want {
			t.Errorf("%d: %s, want %s", i, got, c.want)
		}
	}
	dir := t.TempDir()
	if _, ok := ReadRecord(dir); ok {
		t.Error("a record out of nothing")
	}
	if err := WriteRecord(dir, r); err != nil {
		t.Fatal(err)
	}
	if got, ok := ReadRecord(dir); !ok || got.To != "0.1.1" || got.Slot != "a" {
		t.Errorf("read back: %+v", got)
	}
}
