package release

import (
	"bytes"
	"crypto/ed25519"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// Two models, one package format: the Essential's (which the Echo Dots'
// packages carry too) and the Smart Clock with Alexa's, whose package holds
// the scripts of its own system. Each device takes only its own's.

// pkgModel is pkg for a model's package, with the script that model's
// packages carry next to clockd (start.sh, or run.sh on the Smart Clock with
// Alexa).
func pkgModel(t *testing.T, files map[string]string, version, model string, key ed25519.PrivateKey) []byte {
	t.Helper()
	src := t.TempDir()
	writeTree(t, src, files)
	var b bytes.Buffer
	if _, err := PackModel(&b, src, version, model, key, nil); err != nil {
		t.Fatal(err)
	}
	return b.Bytes()
}

func TestAllowedPerModel(t *testing.T) {
	for p, want := range map[string]bool{
		"clockd": true, "restart.sh": true, "setup-ap.sh": true, "run.sh": true, "udhcpc.sh": true,
		"noop.sh": true, "bin/busybox": true, "aec/apmd": true, "models/okay_nabu.json": true,
		"start.sh": false, "S46clockd": false, "install.sh": false, "config.json": false,
		"../run.sh": false, "run.sh/x": false, ".run.sh": false, "": false,
	} {
		if Allowed(ModelAlexa, p) != want {
			t.Errorf("Allowed(ModelAlexa, %q) = %v", p, !want)
		}
	}
	// the Essential's package (and the Echo Dots'): start.sh, none of the other's scripts
	for p, want := range map[string]bool{
		"start.sh": true, "run.sh": false, "udhcpc.sh": false, "noop.sh": false,
	} {
		if Allowed(Model, p) != want {
			t.Errorf("Allowed(Model, %q) = %v", p, !want)
		}
	}
	// a model clockd knows no package of: nothing
	for _, m := range []string{"", "CD-4N342Y ", "cd-4n342y", "Lenovo CD-4N342Y"} {
		if Allowed(m, "clockd") || Allowed(m, "bin/busybox") || KnownModel(m) {
			t.Errorf("model %q is allowed something", m)
		}
	}
}

// The package names: the architecture for the Essential and the Echo Dots
// (deployed clocks look for exactly these), the model in lower case for the
// Smart Clock with Alexa, whose package is the arm64 build with its own
// scripts.
func TestPackageTag(t *testing.T) {
	if got := PackageTag(ModelAlexa); got != "cd4n342y" {
		t.Errorf("the Smart Clock with Alexa's packages end in %q", got)
	}
	if got := PackageName("1.10.0", PackageTag(ModelAlexa)); got != "clockd-1.10.0-cd4n342y.tar.gz" {
		t.Errorf("its package is %q", got)
	}
	if got := PackageTag(Model); got != Arch() {
		t.Errorf("the Essential's packages end in %q, want the architecture %q", got, Arch())
	}
	for _, tag := range []string{"arm64", "armv7", "cd4n342y"} {
		if got := PackageName("1.10.0", tag); got != "clockd-1.10.0-"+tag+".tar.gz" {
			t.Errorf("PackageName(1.10.0, %s) = %q", tag, got)
		}
	}
}

// A package made for the Smart Clock with Alexa says so, carries its scripts
// and none of the Essential's, and nothing that is not a package's
// (install.sh, the boot hook S46clockd). Its files are the Essential's
// package's allowed ones otherwise: the same helpers, the same models.
func TestPackModel(t *testing.T) {
	pub, priv := newKey(t)
	src := t.TempDir()
	writeTree(t, src, map[string]string{
		"clockd": "c", "run.sh": "#!/bin/sh", "udhcpc.sh": "#!/bin/sh", "noop.sh": "exit 0",
		"start.sh": "#!/bin/sh", "S46clockd": "#!/bin/sh", "install.sh": "#!/bin/sh", "uninstall.sh": "#!/bin/sh",
		"bin/busybox": "b", "aec/apmd": "a", "models/x.json": "{}", "LICENSE": "text", "iris/run.sh": "nested",
	})
	var b bytes.Buffer
	if _, err := PackModel(&b, src, "1.10.0", ModelAlexa, priv, nil); err != nil {
		t.Fatal(err)
	}
	m, err := Verify(bytes.NewReader(b.Bytes()), []ed25519.PublicKey{pub})
	if err != nil {
		t.Fatal(err)
	}
	if m.Model != ModelAlexa || m.Product != "clockd" || m.Format != format {
		t.Errorf("manifest says model %q, product %q, format %d", m.Model, m.Product, m.Format)
	}
	var paths []string
	for _, f := range m.Files {
		paths = append(paths, f.Path)
	}
	if got := strings.Join(paths, ","); got != "aec/apmd,bin/busybox,clockd,models/x.json,noop.sh,run.sh,udhcpc.sh" {
		t.Errorf("files = %s", got)
	}
	// the Essential's package from the same tree: its script, none of the other's
	b.Reset()
	if _, err := Pack(&b, src, "1.10.0", priv, nil); err != nil {
		t.Fatal(err)
	}
	if m, err = Verify(bytes.NewReader(b.Bytes()), []ed25519.PublicKey{pub}); err != nil || m.Model != Model {
		t.Fatalf("the Essential's package: %+v %v", m, err)
	}
	paths = nil
	for _, f := range m.Files {
		paths = append(paths, f.Path)
	}
	if got := strings.Join(paths, ","); got != "aec/apmd,bin/busybox,clockd,models/x.json,start.sh" {
		t.Errorf("files = %s", got)
	}
	// no package for a model clockd doesn't know
	if _, err := PackModel(io.Discard, src, "1.10.0", "CD-4N343Y", priv, nil); err == nil || !strings.Contains(err.Error(), "CD-4N343Y") {
		t.Errorf("an unknown model was packed: %v", err)
	}
	// without clockd there is no package
	writeTree(t, src, map[string]string{"clockd": "c"})
	if err := os.Remove(filepath.Join(src, "clockd")); err != nil {
		t.Fatal(err)
	}
	if _, err := PackModel(io.Discard, src, "1.10.0", ModelAlexa, priv, nil); err == nil {
		t.Error("a package without clockd was made")
	}
}

// Each device takes only its own model's package, before anything is
// written: the Smart Clock with Alexa refuses the Essential's (which the Echo
// Dots' packages are too) and the reverse, Check and Install alike, with the
// model named. Verify, which only checks a package, takes both.
func TestInstallPerModel(t *testing.T) {
	pub, priv := newKey(t)
	alexa := pkgModel(t, map[string]string{"clockd": "alexa clockd", "run.sh": "#!/bin/sh\n", "models/a.json": "{}"}, "1.10.0", ModelAlexa, priv)
	essential := pkgModel(t, map[string]string{"clockd": "essential clockd", "start.sh": "#!/bin/sh\n"}, "1.10.0", Model, priv)
	if _, err := Verify(bytes.NewReader(alexa), []ed25519.PublicKey{pub}); err != nil {
		t.Errorf("Verify refuses the Smart Clock with Alexa's package: %v", err)
	}
	if _, err := Verify(bytes.NewReader(essential), []ed25519.PublicKey{pub}); err != nil {
		t.Errorf("Verify refuses the Essential's package: %v", err)
	}
	for model, mine := range map[string]struct {
		pkg  []byte
		want string
	}{
		ModelAlexa: {alexa, "alexa clockd"},
		Model:      {essential, "essential clockd"},
	} {
		other := essential
		otherName := Model
		if model == Model {
			other, otherName = alexa, ModelAlexa
		}
		dir := t.TempDir()
		writeTree(t, dir, map[string]string{"clockd": "old clockd"})
		keys := []ed25519.PublicKey{pub}
		// the other model's package: refused, the clock untouched, nothing staged
		if pl, err := Check(bytes.NewReader(other), dir, keys, "1.9.6", model); err == nil || pl != nil ||
			!strings.Contains(err.Error(), "package is for model \""+otherName+"\", not "+model) {
			t.Errorf("%s: Check took the other's package: %+v, %v", model, pl, err)
		}
		if _, err := Install(bytes.NewReader(other), dir, Options{Keys: keys, Current: "1.9.6", Model: model}); err == nil ||
			!strings.Contains(err.Error(), "package is for model \""+otherName+"\", not "+model) {
			t.Errorf("%s: Install took the other's package: %v", model, err)
		}
		if read(t, filepath.Join(dir, "clockd")) != "old clockd" || exists(filepath.Join(dir, "update", "trial")) || exists(filepath.Join(dir, "update", "new")) {
			t.Errorf("%s: the refused package changed the clock", model)
		}
		// its own: checked, installed, on trial
		pl, err := Check(bytes.NewReader(mine.pkg), dir, keys, "1.9.6", model)
		if err != nil || strings.Join(pl.Changed, ",") == "" {
			t.Fatalf("%s: Check of its own package: %+v, %v", model, pl, err)
		}
		res, err := Install(bytes.NewReader(mine.pkg), dir, Options{Keys: keys, Current: "1.9.6", Model: model})
		if err != nil {
			t.Fatalf("%s: Install of its own package: %v", model, err)
		}
		if read(t, filepath.Join(dir, "clockd")) != mine.want || res.To != "1.10.0" || !exists(filepath.Join(dir, "update", "trial")) {
			t.Errorf("%s: clockd = %q, result %+v", model, read(t, filepath.Join(dir, "clockd")), res)
		}
		// the model's script came along, not the other's
		script, otherScript := "run.sh", "start.sh"
		if model == Model {
			script, otherScript = "start.sh", "run.sh"
		}
		if !exists(filepath.Join(dir, script)) || exists(filepath.Join(dir, otherScript)) {
			t.Errorf("%s: %s there %v, %s there %v", model, script, exists(filepath.Join(dir, script)), otherScript, exists(filepath.Join(dir, otherScript)))
		}
		// a second update replaces the script too: going back checks the kept
		// files against the model's list (the other's would refuse the script)
		if _, err := Commit(dir); err != nil {
			t.Fatal(err)
		}
		next := pkgModel(t, map[string]string{"clockd": "next clockd", script: "#!/bin/sh\n# next\n"}, "1.10.1", model, priv)
		if _, err := Install(bytes.NewReader(next), dir, Options{Keys: keys, Current: "1.10.0", Model: model}); err != nil {
			t.Fatal(err)
		}
		if _, err := Commit(dir); err != nil {
			t.Fatal(err)
		}
		back := func(string) (string, error) { return "1.10.0", nil }
		if _, err := Revert(dir, otherName, "1.10.1", back); err == nil || !strings.Contains(err.Error(), "unexpected file in update/prev: "+script) {
			t.Errorf("%s: going back with the other model's list: %v", model, err)
		}
		if read(t, filepath.Join(dir, "clockd")) != "next clockd" {
			t.Errorf("%s: the refused going back changed the clock", model)
		}
		if to, err := Revert(dir, model, "1.10.1", back); err != nil || to != "1.10.0" || read(t, filepath.Join(dir, "clockd")) != mine.want {
			t.Errorf("%s: going back: %q, %v, clockd %q", model, to, err, read(t, filepath.Join(dir, "clockd")))
		}
	}
	// without a model a device is the Essential's: it refuses the Smart Clock with Alexa's package too
	dir := t.TempDir()
	writeTree(t, dir, map[string]string{"clockd": "old clockd"})
	if _, err := Install(bytes.NewReader(alexa), dir, Options{Keys: []ed25519.PublicKey{pub}}); err == nil {
		t.Error("the default model installed the Smart Clock with Alexa's package")
	}
	// Check with no model (a tool that only looks) takes both
	for _, p := range [][]byte{alexa, essential} {
		if _, err := Check(bytes.NewReader(p), dir, []ed25519.PublicKey{pub}, "", ""); err != nil {
			t.Errorf("Check without a model refuses a package: %v", err)
		}
	}
}

// The manifest is what every released clockd reads: the same fields in the
// same order and spelling, so a package of one commit is the same bytes
// whoever packs it. Adding a field is a format change, not a repair.
func TestManifestBytes(t *testing.T) {
	m := Manifest{Format: format, Product: "clockd", Version: "1.10.0", Model: Model, Created: "2026-12-30T00:00:00Z",
		Files: []File{{Path: "clockd", Size: 1, SHA256: "00", Mode: 0o755}}, Notes: []Note{{"1.10.0", "new"}}}
	b, err := json.MarshalIndent(m, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want := `{
  "format": 1,
  "product": "clockd",
  "version": "1.10.0",
  "model": "CD-4N341Y",
  "created": "2026-12-30T00:00:00Z",
  "files": [
    {
      "path": "clockd",
      "size": 1,
      "sha256": "00",
      "mode": 493
    }
  ],
  "notes": [
    {
      "version": "1.10.0",
      "text": "new"
    }
  ]
}`
	if string(b) != want {
		t.Errorf("the manifest's bytes changed:\n%s", b)
	}
}
