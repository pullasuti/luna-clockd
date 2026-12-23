// Package baseupdate checks and installs a halo base image: the Echo Dot 2's
// root filesystem (echo_dot_2 tools/halo/build-base.py), written into the
// spare slot of techo5-dot's A/B store by its slotctl (System > Update).
//
// The update is one file, halo-base-<ver>-update.tar: a plain tar of
// manifest.json, manifest.json.sig (Ed25519 over the manifest's bytes, the
// key one of clockd's release keys) and the base's tarball, in that order, so
// the signature is known good before the big part is written anywhere. The
// manifest carries the tarball's sha256 and size (format halo-base-manifest-1,
// techo5-dot's release manifest with our key).
//
// The slot trial is techo5's: slotctl marks the written slot "trial 2" and
// makes it active; the next boot tries it, halo-mark-good commits it once
// clockd is healthy, and two failed tries bring the initramfs back to the
// other slot, which stays "good".
package baseupdate

import (
	"archive/tar"
	"compress/gzip"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"lenovo-satellite/internal/release"
)

const (
	Format    = "halo-base-manifest-1"
	RootfsKey = "arm-dot" // the manifest's key for the Echo Dot 2's root filesystem

	maxManifest = 64 << 10
	maxSig      = 1 << 10
)

// Required are the files a halo base must carry: slotctl's own four (a
// techo5-dot root filesystem), the release line, and halo-mark-good, without
// which the slot could never be committed and every update would end in a
// fallback two boots later.
var Required = []string{"sbin/init", "usr/local/bin/echod", "etc/techo5/boot.sh", "etc/inittab",
	"etc/techo5-release", "usr/local/sbin/halo-mark-good"}

type Asset struct {
	URL    string `json:"url"`
	SHA256 string `json:"sha256"`
	Size   int64  `json:"size"`
}

type Manifest struct {
	Version   string           `json:"version"`
	Title     string           `json:"title"`
	Notes     string           `json:"notes"`
	Format    string           `json:"format"`
	BuiltFrom map[string]any   `json:"built_from"`
	Rootfs    map[string]Asset `json:"rootfs"`
}

// Plan is a checked update, waiting for Install.
type Plan struct {
	Manifest  Manifest
	Release   string // the image's etc/techo5-release line
	Tarball   string // the checked root filesystem tarball, ready for slotctl
	Downgrade bool   // older than the running base
	Same      bool   // the running base's version
}

// Version is the halo base version of a release line ("halo-base 0.1.0
// (techo5-dot v1.0.89 57443e5)"), "" for anything else (techo5-dot's own).
func Version(line string) string {
	f := strings.Fields(line)
	if len(f) >= 2 && f[0] == "halo-base" {
		return f[1]
	}
	return ""
}

// IsBundle tells an update bundle (a plain tar) from a clockd package
// (gzip) by the file's first 512 bytes.
func IsBundle(head []byte) bool {
	return len(head) >= 262 && string(head[257:262]) == "ustar"
}

// Check reads a bundle, verifies it against keys and writes the base's
// tarball to outTar (removed again on any error). current is the running
// base's version ("" on techo5-dot).
func Check(bundle io.Reader, keys []ed25519.PublicKey, current, outTar string) (*Plan, error) {
	tr := tar.NewReader(bundle)
	next := func(want string, max int64) ([]byte, error) {
		h, err := tr.Next()
		if err != nil {
			return nil, fmt.Errorf("not a halo base update: %w", err)
		}
		if path.Clean(h.Name) != want {
			return nil, fmt.Errorf("not a halo base update: %s where %s belongs", h.Name, want)
		}
		if h.Size > max {
			return nil, fmt.Errorf("%s: too large", want)
		}
		return io.ReadAll(io.LimitReader(tr, max))
	}
	raw, err := next("manifest.json", maxManifest)
	if err != nil {
		return nil, err
	}
	sig, err := next("manifest.json.sig", maxSig)
	if err != nil {
		return nil, err
	}
	s, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(sig)))
	if err != nil || len(s) != ed25519.SignatureSize {
		return nil, errors.New("manifest.json.sig: not an Ed25519 signature")
	}
	signed := false
	for _, k := range keys {
		if ed25519.Verify(k, raw, s) {
			signed = true
			break
		}
	}
	if !signed {
		return nil, errors.New("the manifest is not signed by a key this device trusts")
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("manifest.json: %w", err)
	}
	if m.Format != Format {
		return nil, fmt.Errorf("manifest format %q: this clockd reads %s", m.Format, Format)
	}
	if _, err := release.ParseVersion(m.Version); err != nil {
		return nil, fmt.Errorf("manifest version %q: %w", m.Version, err)
	}
	a, ok := m.Rootfs[RootfsKey]
	if !ok || a.Size <= 0 || len(a.SHA256) != 64 {
		return nil, fmt.Errorf("the manifest has no %s root filesystem", RootfsKey)
	}
	name := path.Base(a.URL)
	h, err := tr.Next()
	if err != nil {
		return nil, fmt.Errorf("the bundle has no %s: %w", name, err)
	}
	if path.Clean(h.Name) != name {
		return nil, fmt.Errorf("the bundle carries %s, the manifest names %s", h.Name, name)
	}
	if h.Size != a.Size {
		return nil, fmt.Errorf("%s: %d bytes, the manifest says %d", name, h.Size, a.Size)
	}
	ok = false
	defer func() {
		if !ok {
			os.Remove(outTar)
		}
	}()
	if err := os.MkdirAll(filepath.Dir(outTar), 0o755); err != nil {
		return nil, err
	}
	f, err := os.Create(outTar)
	if err != nil {
		return nil, err
	}
	sum := sha256.New()
	n, err := io.Copy(io.MultiWriter(f, sum), io.LimitReader(tr, a.Size))
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if n != a.Size {
		return nil, fmt.Errorf("%s: cut off at %d of %d bytes", name, n, a.Size)
	}
	if got := hex.EncodeToString(sum.Sum(nil)); got != a.SHA256 {
		return nil, fmt.Errorf("%s: sha256 %s, the manifest says %s", name, got, a.SHA256)
	}
	line, err := scan(outTar)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", name, err)
	}
	if Version(line) != m.Version {
		return nil, fmt.Errorf("%s: its release line %q is not halo-base %s", name, line, m.Version)
	}
	ok = true
	p := &Plan{Manifest: m, Release: line, Tarball: outTar}
	if current != "" {
		c := release.CompareVersions(m.Version, current)
		p.Downgrade, p.Same = c < 0, c == 0
	}
	return p, nil
}

// scan reads the root filesystem tarball through: every Required file is
// there, and the release line.
func scan(p string) (string, error) {
	f, err := os.Open(p)
	if err != nil {
		return "", err
	}
	defer f.Close()
	z, err := gzip.NewReader(f)
	if err != nil {
		return "", fmt.Errorf("not a gzip tarball: %w", err)
	}
	tr := tar.NewReader(z)
	seen := map[string]bool{}
	line := ""
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return "", fmt.Errorf("not a tarball: %w", err)
		}
		n := strings.TrimPrefix(path.Clean(h.Name), "/")
		seen[n] = true
		if n == "etc/techo5-release" && h.Typeflag == tar.TypeReg {
			b, _ := io.ReadAll(io.LimitReader(tr, 4<<10))
			line = strings.TrimSpace(string(b))
		}
	}
	for _, r := range Required {
		if !seen[r] {
			return "", fmt.Errorf("not a halo base: %s missing", r)
		}
	}
	return line, nil
}

// ---- the slot store (techo5-dot's, /store/techo5) ----

// Slots is the store's state as slotctl status shows it.
type Slots struct {
	Store   bool              // the store is there (a halo or techo5-dot Linux)
	Active  string            // the slot the next boot tries
	Booted  string            // the running one
	State   map[string]string // "good", "trial 2", "bad", "none"
	Release map[string]string // each slot's release line
}

// Other is the slot an install writes: the one not running.
func (s Slots) Other() string {
	if s.Booted == "a" {
		return "b"
	}
	return "a"
}

// ReadSlots reads the store's files directly (what slotctl status prints).
func ReadSlots(store, bootedFile string) Slots {
	s := Slots{State: map[string]string{}, Release: map[string]string{}}
	if _, err := os.Stat(filepath.Join(store, ".techo5-store")); err != nil {
		return s
	}
	s.Store = true
	rd := func(p string) string {
		b, _ := os.ReadFile(p)
		return strings.TrimSpace(string(b))
	}
	s.Active = rd(filepath.Join(store, "active"))
	s.Booted = rd(bootedFile)
	for _, x := range []string{"a", "b"} {
		st := rd(filepath.Join(store, "slots", x+".state"))
		if st == "" {
			st = "none"
		}
		s.State[x] = st
		s.Release[x] = rd(filepath.Join(store, "slots", x, "etc", "techo5-release"))
	}
	return s
}

// Ready is nil when an install may go ahead: the running slot is good (an
// install while it is on trial would leave no good slot to come back to).
func (s Slots) Ready() error {
	switch {
	case !s.Store:
		return errors.New("this device has no slot store (not a halo Linux install)")
	case s.Booted != "a" && s.Booted != "b":
		return errors.New("the running slot is unknown")
	case s.State[s.Booted] != "good":
		return fmt.Errorf("the running base (slot %s) is %s, not yet good: wait until it has been marked good", s.Booted, s.State[s.Booted])
	}
	return nil
}

// ---- what the last base update did ----

// Record is written before the reboot into a fresh slot; the next start
// tells from it whether that slot came up.
type Record struct {
	To   string    `json:"to"`   // the version installed
	From string    `json:"from"` // the release line it replaced as the running base
	Slot string    `json:"slot"` // the slot it was written into
	Over string    `json:"over"` // what that slot held before (techo5-dot, an older halo base)
	At   time.Time `json:"at"`
}

func RecordPath(dir string) string { return filepath.Join(dir, "update", "base.json") }

func WriteRecord(dir string, r Record) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	p := RecordPath(dir)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(p+".tmp", b, 0o644); err != nil {
		return err
	}
	return os.Rename(p+".tmp", p)
}

func ReadRecord(dir string) (Record, bool) {
	var r Record
	b, err := os.ReadFile(RecordPath(dir))
	if err != nil || json.Unmarshal(b, &r) != nil || r.Slot == "" {
		return r, false
	}
	return r, true
}

// Outcome of the last update: "trial" (running it, not yet committed), "ok"
// (running it, committed), "failed" (the device is back on the other slot).
func (r Record) Outcome(s Slots, running string) string {
	if s.Booted == r.Slot && running == r.To {
		if strings.HasPrefix(s.State[r.Slot], "trial") {
			return "trial"
		}
		return "ok"
	}
	if s.Booted != r.Slot && s.Active == r.Slot && strings.HasPrefix(s.State[r.Slot], "trial") {
		return "pending" // written, the reboot not yet done
	}
	return "failed"
}

func (p *Plan) String() string { return fmt.Sprintf("%s (%s)", p.Manifest.Title, p.Release) }
