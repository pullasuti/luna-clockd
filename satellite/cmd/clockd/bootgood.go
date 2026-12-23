package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"time"

	"lenovo-satellite/internal/output"
)

// halo's own safeguard, clockd's half (the Echo Dot 2; the supervisor is
// device/dot/halo-run.sh in the base). The supervisor counts the boots in
// /data/halo/boot/count, and a boot only counts as good once clockd says so
// here: up for bootGoodAfter with bootHealthy passing (the daemon's lock
// free, the web UI answering, the API listening or Home Assistant connected,
// the playback and the capture streams open). Then bootGoodFile is written
// (RAM: no flash write) and the supervisor resets its count, commits the
// slot (slotctl commit) and clears techo5's boot counter in MISC, as
// techo5's boot.sh does once its pidof echod check passes (boot.sh:501-515),
// so that check is never needed. In rescue mode the mark says "rescue": the
// slot boots and the unit is reachable (web UI, SSH), which is all techo5's
// counter is about; halo's own count is left to the supervisor.
//
// The heartbeat (bootAliveFile in RAM, rewritten every bootAliveEvery with
// /proc/uptime's first number) is for the supervisor's hardware watchdog
// option: a stale file while clockd's process is still there means clockd
// is wedged, and it stops feeding.
//
// Timings are variables for the tests.
const (
	bootGoodMark    = "ok"
	bootRescueMark  = "rescue"
	bootGoodTimeout = 2 * time.Second // one health check may take this long
)

var (
	bootGoodAfter  = 3 * time.Minute  // up this long before the mark
	bootGoodEvery  = 15 * time.Second // the health check's interval from then
	bootAliveEvery = 10 * time.Second // the heartbeat's

	bootGoodFile  = envDefault("CLOCKD_BOOT_GOOD", "/run/halo/boot-good")
	bootAliveFile = envDefault("CLOCKD_ALIVE", "/run/halo/alive")

	// playbackOpen is the output's Open (tests fake it: a session needs a device).
	playbackOpen = (*output.Output).Open
)

// envDefault is the environment variable's value, or def without it.
func envDefault(name, def string) string {
	if v := os.Getenv(name); v != "" {
		return v
	}
	return def
}

// bootHealthy is the Dot's boot health: the update trial's healthy() (the
// daemon's lock free, the face ticking where there is one, the web UI
// answering; the web UI is required here, it is the way back), the API
// listening on apiAddr (skipped while Home Assistant is connected, which
// proves it), and the audio path up: the playback stream open and the
// microphone source running without an error.
func (d *daemon) bootHealthy(webAddr, apiAddr string) error {
	if webAddr == "" {
		return errors.New("the web UI is off")
	}
	if err := d.healthy(webAddr); err != nil {
		return err
	}
	if !d.sat.Subscribed() {
		if err := apiListening(apiAddr); err != nil {
			return err
		}
	}
	if !playbackOpen(d.out) {
		return errors.New("the playback stream is not open")
	}
	if src, merr, _, _, _ := d.mic.status(); merr != "" {
		return fmt.Errorf("microphone (%s): %s", src, merr)
	} else if src == "" {
		return errors.New("the microphone source is not running")
	}
	return nil
}

// rescueHealthy is rescue mode's: the lock free and the web UI answering.
// No audio, no API: rescue mode has neither.
func (d *daemon) rescueHealthy(webAddr string) error {
	if webAddr == "" {
		return errors.New("the web UI is off")
	}
	return d.healthy(webAddr)
}

// apiListening dials the API port on the loopback: the server accepted the
// listener, and something answers a connection.
func apiListening(addr string) error {
	_, port, err := net.SplitHostPort(addr)
	if err != nil {
		return nil // no port to ask (an odd -addr): nothing to prove
	}
	c, err := net.DialTimeout("tcp", "127.0.0.1:"+port, bootGoodTimeout)
	if err != nil {
		return fmt.Errorf("the API port %s: %w", port, err)
	}
	c.Close()
	return nil
}

// bootGood touches the heartbeat until ctx ends and, once clockd has run
// bootGoodAfter with check passing, writes the mark (how: bootGoodMark or
// bootRescueMark) once. check runs every bootGoodEvery from then on; what
// it says is logged, since a boot that never gets its mark is what the
// supervisor's boot count is about.
func (d *daemon) bootGood(ctx context.Context, how string, check func() error) {
	t0 := time.Now()
	if err := os.MkdirAll(filepath.Dir(bootAliveFile), 0o755); err != nil {
		d.log.Warn("heartbeat: directory", "dir", filepath.Dir(bootAliveFile), "err", err)
	}
	alive := true
	// The heartbeat's content is /proc/uptime's first number (the supervisor
	// compares it with its own: monotonic, whatever the wall clock does).
	touch := func() {
		if !alive {
			return
		}
		up, err := os.ReadFile("/proc/uptime")
		if err == nil {
			if i := bytes.IndexByte(up, ' '); i > 0 {
				up = up[:i]
			}
			err = os.WriteFile(bootAliveFile, append(up, '\n'), 0o644)
		}
		if err != nil {
			alive = false // said once: a place that cannot be written is not tried again
			d.log.Warn("heartbeat: write", "file", bootAliveFile, "err", err)
		}
	}
	touch()
	good, beat := time.NewTicker(bootGoodEvery), time.NewTicker(bootAliveEvery)
	defer good.Stop()
	defer beat.Stop()
	marked := false
	for {
		select {
		case <-ctx.Done():
			return
		case <-beat.C:
			touch()
		case <-good.C:
			if marked || time.Since(t0) < bootGoodAfter {
				continue
			}
			err := check()
			if err != nil {
				d.log.Warn("boot not healthy yet", "up", time.Since(t0).Round(time.Second), "err", err)
				continue
			}
			if werr := writeFileAtomic(bootGoodFile, how+"\n"); werr != nil {
				d.log.Warn("boot good: write", "file", bootGoodFile, "err", werr)
				continue
			}
			marked = true
			d.log.Info("boot marked good", "how", how, "up", time.Since(t0).Round(time.Second), "file", bootGoodFile)
		}
	}
}

// writeFileAtomic writes a small file under its final name only once it is
// complete (the supervisor may read it at any moment).
func writeFileAtomic(p, content string) error {
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		return err
	}
	tmp := p + ".tmp"
	if err := os.WriteFile(tmp, []byte(content), 0o644); err != nil {
		return err
	}
	return os.Rename(tmp, p)
}
