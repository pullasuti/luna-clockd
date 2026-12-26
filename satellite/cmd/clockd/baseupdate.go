package main

// Base updates on the Echo Dot 2 (System > Update): the same file picker
// takes a halo base update (halo-base-<ver>-update.tar), told from a clockd
// package by its first bytes. clockd checks it
// (internal/baseupdate: a clockd release key's signature, the tarball's
// sha256, the files a halo base needs), then on Install hands the tarball to
// techo5-dot's slotctl, which writes it into the slot that is not running and
// puts it on trial, and reboots. The slot trial is techo5's (two tries, then
// the other slot); halo-mark-good commits the new slot once clockd is healthy.

import (
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"lenovo-satellite/internal/baseupdate"
	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/release"
)

// the base's places on a halo Dot (tests point them elsewhere)
var (
	baseStore       = "/store/techo5"
	baseBootedFile  = "/run/techo5/slot"
	baseReleaseFile = "/etc/techo5-release"
	baseSlotctl     = "/usr/local/sbin/slotctl"
	baseReboot      = rebootDevice
	baseKeys        = release.Trusted
)

// baseTarPath: the checked root filesystem tarball, waiting for Install.
func baseTarPath(dir string) string { return filepath.Join(dir, "update", "base-rootfs.tar.gz") }

// runningBase is the running base's release line and halo version ("" on
// techo5-dot's own base).
func runningBase() (line, ver string) {
	b, _ := os.ReadFile(baseReleaseFile)
	line = strings.TrimSpace(string(b))
	return line, baseupdate.Version(line)
}

// isBaseBundle: the uploaded file is a base update (a plain tar), not a
// clockd package (gzip).
func isBaseBundle(p string) bool {
	f, err := os.Open(p)
	if err != nil {
		return false
	}
	defer f.Close()
	head := make([]byte, 512)
	n, _ := io.ReadFull(f, head)
	return baseupdate.IsBundle(head[:n])
}

// baseCheck checks an uploaded bundle (the lock held). Not on the clock, and
// not on the Echo Dot 3 yet: a bundle doesn't say which board it is for, and
// one for the Echo Dot 2 would break its boot.
func (b *webBackend) baseCheck(upload string) (map[string]any, error) {
	defer os.Remove(upload) // the tarball is taken out; the bundle is not needed again
	switch b.d.board {
	case board.Donut:
		return nil, errors.New("base updates are not supported on the Echo Dot 3 yet; one for the Echo Dot 2 would break its boot")
	case board.Biscuit:
	default:
		return nil, errors.New("this is a base image for the Echo Dot 2, not a clockd package")
	}
	if err := baseupdate.ReadSlots(baseStore, baseBootedFile).Ready(); err != nil {
		return nil, err
	}
	f, err := os.Open(upload)
	if err != nil {
		return nil, err
	}
	_, cur := runningBase()
	plan, err := baseupdate.Check(f, baseKeys(), cur, baseTarPath(b.dir))
	f.Close()
	if err != nil {
		b.d.log.Warn("base update refused", "err", err)
		return nil, err
	}
	b.base = plan
	b.d.log.Info("base update checked", "version", plan.Manifest.Version, "release", plan.Release)
	return b.updateStatus(), nil
}

// baseStatus is System > Update's base part (the Echo Dot 2 only).
func (b *webBackend) baseStatus() map[string]any {
	line, ver := runningBase()
	s := baseupdate.ReadSlots(baseStore, baseBootedFile)
	m := map[string]any{"release": line, "version": ver, "store": s.Store}
	if s.Store {
		o := s.Other()
		m["slot"], m["state"] = s.Booted, s.State[s.Booted]
		m["other"] = map[string]any{"slot": o, "state": s.State[o], "release": s.Release[o]}
	}
	if r, ok := baseupdate.ReadRecord(b.dir); ok {
		m["last"] = map[string]any{"to": r.To, "from": r.From, "over": r.Over, "slot": r.Slot,
			"at": r.At.Format(time.RFC3339), "outcome": r.Outcome(s, ver)}
	}
	if b.baseBusy != "" {
		m["installing"] = b.baseBusy
	}
	if p := b.base; p != nil {
		m["pending"] = map[string]any{"version": p.Manifest.Version, "title": p.Manifest.Title, "notes": p.Manifest.Notes,
			"release": p.Release, "downgrade": p.Downgrade, "same": p.Same}
	}
	return m
}

// baseInstall writes the checked base into the other slot and reboots into
// it (the lock held). The write takes a minute or two: it runs on, and the
// page follows it in the status (installing).
func (b *webBackend) baseInstall(allowDowngrade bool) (map[string]any, error) {
	p := b.base
	if p.Same {
		return nil, fmt.Errorf("halo base %s is already running", p.Manifest.Version)
	}
	if p.Downgrade && !allowDowngrade {
		return nil, release.ErrDowngrade
	}
	s := baseupdate.ReadSlots(baseStore, baseBootedFile)
	if err := s.Ready(); err != nil {
		return nil, err
	}
	if b.baseBusy != "" {
		return nil, errors.New("a base update is being written already")
	}
	line, _ := runningBase()
	rec := baseupdate.Record{To: p.Manifest.Version, From: line, Slot: s.Other(), Over: s.Release[s.Other()], At: time.Now()}
	b.base, b.baseBusy = nil, p.Manifest.Version
	b.d.log.Warn("base update: writing into the other slot, then restarting the device",
		"version", p.Manifest.Version, "slot", rec.Slot, "replacing", rec.Over)
	go b.baseWrite(p, rec)
	m := b.updateStatus()
	m["base_installing"] = p.Manifest.Version
	return m, nil
}

func (b *webBackend) baseWrite(p *baseupdate.Plan, rec baseupdate.Record) {
	out, err := exec.Command(baseSlotctl, "install", p.Tarball).CombinedOutput()
	os.Remove(p.Tarball)
	if err == nil {
		s := baseupdate.ReadSlots(baseStore, baseBootedFile)
		if s.Active != rec.Slot || !strings.HasPrefix(s.State[rec.Slot], "trial") {
			err = fmt.Errorf("slotctl left slot %s %s, active %s", rec.Slot, s.State[rec.Slot], s.Active)
		}
	}
	if err == nil {
		err = baseupdate.WriteRecord(b.dir, rec)
	}
	b.updMu.Lock()
	b.baseBusy = ""
	b.updMu.Unlock()
	if err != nil {
		b.d.log.Error("base update failed; the running base stays", "err", err, "slotctl", strings.TrimSpace(string(out)))
		return
	}
	b.d.log.Warn("base update written; restarting the device into it", "slotctl", strings.TrimSpace(string(out)))
	time.Sleep(2 * time.Second) // the page sees the reboot coming
	baseReboot(b.d)
}

// logBaseOutcome says once per start what the last base update came to.
func (b *webBackend) logBaseOutcome() {
	r, ok := baseupdate.ReadRecord(b.dir)
	if !ok || time.Since(r.At) > 24*time.Hour {
		return
	}
	_, ver := runningBase()
	switch o := r.Outcome(baseupdate.ReadSlots(baseStore, baseBootedFile), ver); o {
	case "failed":
		b.d.log.Warn("base update did not come up: back on the previous slot", "tried", r.To, "running", ver)
	default:
		b.d.log.Info("base update", "version", r.To, "outcome", o)
	}
}

// checkBaseCLI is clockd -check-base: the check of System > Update from a
// shell (SSH, the console), the tarball taken out to /data and removed again.
func checkBaseCLI(file, dir string) error {
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	line, cur := runningBase()
	tmp := baseTarPath(dir) + ".check"
	defer os.Remove(tmp)
	p, err := baseupdate.Check(f, baseKeys(), cur, tmp)
	if err != nil {
		return err
	}
	s := baseupdate.ReadSlots(baseStore, baseBootedFile)
	fmt.Printf("ok: %s\nrunning: %s\n", p, line)
	switch {
	case p.Same:
		fmt.Println("the same version as the running base: nothing to install")
	case p.Downgrade:
		fmt.Println("older than the running base")
	}
	if err := s.Ready(); err != nil {
		fmt.Println("not installable now:", err)
	} else {
		fmt.Printf("would be written into slot %s (now: %s, %s); slot %s stays to fall back to\n",
			s.Other(), s.Release[s.Other()], s.State[s.Other()], s.Booted)
	}
	return nil
}

// rebootDevice restarts the Echo Dot 2: init's own reboot (the shutdown
// scripts run), or the kernel's when that fails.
func rebootDevice(d *daemon) {
	if err := exec.Command("/sbin/reboot").Run(); err == nil {
		return
	} else {
		d.log.Warn("reboot command failed; rebooting directly", "err", err)
	}
	syscall.Sync()
	if err := syscall.Reboot(syscall.LINUX_REBOOT_CMD_RESTART); err != nil {
		d.log.Error("reboot failed", "err", err)
	}
}
