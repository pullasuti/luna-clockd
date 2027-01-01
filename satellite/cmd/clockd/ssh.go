package main

import (
	"bufio"
	"bytes"
	"crypto/rsa"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/crypto/ssh"

	"lenovo-satellite/internal/board"
)

// SSH keys (System > SSH): a key-only root login on port 22, managed from the
// web UI: list, add and remove keys, switch it off and on. Off is the flag
// file ssh/disabled in clockd's directory. clockd starts and stops the
// server itself so a change applies at once; open sessions stay.
//
// Which server, and where its files are, is the device's (sshPlaces):
//   - the Lenovo clock: our dropbear (bin/dropbearmulti, built with the keys'
//     directory as root's home), run as start.sh runs it; start.sh starts it
//     too when ssh/authorized_keys has a key.
//   - the Echo Dot 2: techo5's dropbear (Alpine's /usr/sbin/dropbear), with
//     the places its boot script makes on userdata (techo5-dot
//     tools/linux/rootfs/etc/techo5/boot.sh, "SSH belongs to the daemon"):
//     the keys in /data/misc/echolocal/ssh (linked as /root/.ssh), the host
//     keys (dropbear -R) in /data/techo5-linux/dropbear (linked as
//     /etc/dropbear). No script starts it there: clockd does, behind the
//     switch, as techo5's own daemon would. Port 22 is open in techo5's
//     firewall rules.

const (
	sshMaxKeys = 20
	sshPidFile = "/tmp/dropbear.pid" // the clock's (start.sh reads it too)
)

// sshPlaces is where a device's SSH server and its files are.
type sshPlaces struct {
	server  []string // the server's command line (the program first)
	keygen  []string // the command that prints the host key's fingerprint
	keysDir string   // holds authorized_keys
	// serveDir, when set, is where the server reads a copy of authorized_keys
	// (-D): dropbear refuses a key file under a directory that is group or
	// world writable, and on the Dot every place under /data is (Android's
	// /data and /data/misc), so the kept file is copied to a clean tmpfs one.
	serveDir string
	pidFile  string // the server's pid file (-P)
	exe      string // what /proc/<pid>/exe ends in
	packaged bool   // the program comes with clockd's packages: an update can replace it (outdated)
}

// clockSSH is our dropbear, as start.sh runs it: host keys made on first
// start (-R), root only by key, the ssh directory the one the keys are in.
func clockSSH(dir string) sshPlaces {
	bin, ssh := filepath.Join(dir, "bin", "dropbearmulti"), filepath.Join(dir, "ssh")
	return sshPlaces{
		server:  []string{bin, "dropbear", "-R", "-s", "-g", "-D", ssh, "-P", sshPidFile},
		keygen:  []string{bin, "dropbearkey", "-y", "-f", filepath.Join(ssh, "dropbear_ed25519_host_key")},
		keysDir: ssh,
		pidFile: sshPidFile,
		exe:     "dropbearmulti",

		packaged: true,
	}
}

// dotSSH is techo5's dropbear with techo5's flags: keys only (-s), host keys
// made on first connection (-R) where boot.sh links /etc/dropbear, -D the
// directory of authorized_keys, -E so its errors reach clockd's log instead
// of a syslog nobody runs, the pid file in /run (tmpfs there, like techo5's
// other pid files).
var dotSSH = sshPlaces{
	server:   []string{"/usr/sbin/dropbear", "-R", "-s", "-g", "-p", "22", "-E", "-D", dotSSHServeDir, "-P", "/run/dropbear.pid"},
	keygen:   []string{"/usr/bin/dropbearkey", "-y", "-f", "/data/techo5-linux/dropbear/dropbear_ed25519_host_key"},
	keysDir:  "/data/misc/echolocal/ssh",
	serveDir: dotSSHServeDir,
	pidFile:  "/run/dropbear.pid",
	exe:      "dropbear",
}

// dotSSHServeDir: the copy dropbear reads on the Dot ("/data/misc must be
// owned by user or root, and not writable by group or others", seen on Dot #1:
// /data is 1000:1000 0771 and /data/misc 1000:9998 1771 there).
const dotSSHServeDir = "/run/halo-ssh"

// publish copies the kept authorized_keys to where the server reads it, when
// that is another place (serveDir); a missing kept file empties the copy.
func (s *sshCtl) publish() error {
	p := s.places()
	if p.serveDir == "" {
		return nil
	}
	if err := os.MkdirAll(p.serveDir, 0o700); err != nil {
		return err
	}
	os.Chmod(p.serveDir, 0o700)
	b, err := os.ReadFile(s.keysPath())
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	dst := filepath.Join(p.serveDir, "authorized_keys")
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, b, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, dst)
}

type sshCtl struct {
	dir  string     // clockd's directory (the switch's flag file: dir/ssh/disabled)
	conn board.Kind // the device whose server this is (the clock's when unset)
}

// places are the server's on this device.
func (s *sshCtl) places() sshPlaces {
	if s.conn.Headless() {
		return dotSSH
	}
	return clockSSH(s.dir)
}

func (s *sshCtl) keysPath() string { return filepath.Join(s.places().keysDir, "authorized_keys") }
func (s *sshCtl) offPath() string  { return filepath.Join(s.dir, "ssh", "disabled") }
func (s *sshCtl) binary() string   { return s.places().server[0] }

type sshKey struct {
	Type        string `json:"type"`
	Fingerprint string `json:"fingerprint"` // SHA256:...
	Comment     string `json:"comment"`
	Options     bool   `json:"options,omitempty"` // a line with options (added by hand)
	line        string
}

// readKeys parses authorized_keys; lines that don't parse are kept as they are
// (bad lines are shown as "unreadable" and can be removed too).
func (s *sshCtl) readKeys() ([]sshKey, error) {
	b, err := os.ReadFile(s.keysPath())
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var keys []sshKey
	sc := bufio.NewScanner(bytes.NewReader(b))
	sc.Buffer(make([]byte, 64<<10), 64<<10)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		pk, comment, opts, _, err := ssh.ParseAuthorizedKey([]byte(line))
		if err != nil {
			keys = append(keys, sshKey{Type: "unreadable", Fingerprint: "line:" + shortHash(line), line: line})
			continue
		}
		keys = append(keys, sshKey{Type: pk.Type(), Fingerprint: ssh.FingerprintSHA256(pk), Comment: comment,
			Options: len(opts) > 0, line: line})
	}
	return keys, sc.Err()
}

func shortHash(s string) string {
	var h uint32 = 2166136261
	for i := 0; i < len(s); i++ {
		h = (h ^ uint32(s[i])) * 16777619
	}
	return fmt.Sprintf("%08x", h)
}

func (s *sshCtl) writeKeys(keys []sshKey) error {
	dir := filepath.Dir(s.keysPath())
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	var b strings.Builder
	for _, k := range keys {
		b.WriteString(k.line)
		b.WriteByte('\n')
	}
	tmp := s.keysPath() + ".tmp"
	if err := os.WriteFile(tmp, []byte(b.String()), 0o600); err != nil {
		return err
	}
	if f, err := os.Open(tmp); err == nil {
		f.Sync()
		f.Close()
	}
	if err := os.Rename(tmp, s.keysPath()); err != nil {
		return err
	}
	return s.publish()
}

// parseNewKey checks one pasted public key: a single line, no options, a key
// type dropbear takes, RSA at least 2048 bits. It returns the line to store.
func parseNewKey(text string) (sshKey, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return sshKey{}, errors.New("paste a public key (the .pub file's line)")
	}
	if strings.ContainsAny(text, "\r\n") {
		return sshKey{}, errors.New("one key at a time (a single line)")
	}
	if len(text) > 16<<10 {
		return sshKey{}, errors.New("too long for a public key")
	}
	if strings.Contains(text, "PRIVATE KEY") {
		return sshKey{}, errors.New("that is a private key: paste the public one (the .pub file)")
	}
	pk, comment, opts, rest, err := ssh.ParseAuthorizedKey([]byte(text))
	if err != nil {
		return sshKey{}, errors.New("not an OpenSSH public key line (ssh-ed25519 AAAA... comment)")
	}
	if len(opts) > 0 {
		return sshKey{}, errors.New("key options (from=, command=...) are not taken here")
	}
	if len(bytes.TrimSpace(rest)) > 0 {
		return sshKey{}, errors.New("one key at a time")
	}
	for _, f := range strings.Fields(comment) {
		if strings.HasPrefix(f, "AAAA") && len(f) > 40 { // a second key pasted on the same line
			return sshKey{}, errors.New("one key at a time")
		}
	}
	switch pk.Type() {
	case ssh.KeyAlgoED25519, ssh.KeyAlgoECDSA256, ssh.KeyAlgoECDSA384, ssh.KeyAlgoECDSA521,
		ssh.KeyAlgoSKED25519, ssh.KeyAlgoSKECDSA256:
	case ssh.KeyAlgoRSA:
		if ck, ok := pk.(ssh.CryptoPublicKey); ok {
			if r, ok := ck.CryptoPublicKey().(*rsa.PublicKey); ok && r.N.BitLen() < 2048 {
				return sshKey{}, fmt.Errorf("an RSA key of %d bits is too weak (2048 or more)", r.N.BitLen())
			}
		}
	default:
		return sshKey{}, fmt.Errorf("key type %s is not supported (use ed25519)", pk.Type())
	}
	comment = strings.Map(func(r rune) rune {
		if r < 0x20 || r == 0x7f {
			return -1
		}
		return r
	}, comment)
	if len(comment) > 100 {
		comment = comment[:100]
	}
	line := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pk)))
	if comment != "" {
		line += " " + comment
	}
	return sshKey{Type: pk.Type(), Fingerprint: ssh.FingerprintSHA256(pk), Comment: comment, line: line}, nil
}

func (s *sshCtl) pid() int {
	b, err := os.ReadFile(s.places().pidFile)
	if err != nil {
		return 0
	}
	p, err := strconv.Atoi(strings.TrimSpace(string(b)))
	if err != nil || p <= 1 {
		return 0
	}
	if syscall.Kill(p, 0) != nil {
		return 0
	}
	// the pid file may be stale and the number reused: check the program
	if exe, err := os.Readlink(fmt.Sprintf("/proc/%d/exe", p)); err != nil || !isServer(exe, s.places().exe) {
		return 0
	}
	return p
}

// isServer tells whether a /proc/<pid>/exe link is the device's SSH server
// (dropbearmulti on the clock, dropbear on the Dot). An update replaces the
// program (copy, then rename) while the server keeps running from the old
// file: the link then ends in " (deleted)".
func isServer(exe, name string) bool {
	return filepath.Base(strings.TrimSuffix(exe, " (deleted)")) == name
}

func (s *sshCtl) running() bool { return s.pid() != 0 }

// outdated: the server still runs from a program that an update has replaced
// since. It would go on like that until the device restarts.
func (s *sshCtl) outdated() bool {
	p := s.pid()
	if p == 0 || !s.places().packaged {
		return false
	}
	runs, err := os.Stat(fmt.Sprintf("/proc/%d/exe", p)) // the file itself, also when it is deleted
	if err != nil {
		return false
	}
	have, err := os.Stat(s.binary())
	return err == nil && !os.SameFile(runs, have)
}

// stop ends the server. Who is logged in stays: each login is a process of its own.
func (s *sshCtl) stop() error {
	if p := s.pid(); p != 0 {
		syscall.Kill(p, syscall.SIGTERM)
	}
	for range 20 {
		if !s.running() {
			os.Remove(s.places().pidFile)
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("dropbear did not stop")
}

func (s *sshCtl) enabled() bool {
	_, err := os.Stat(s.offPath())
	return err != nil
}

func (s *sshCtl) available() bool {
	_, err := os.Stat(s.binary())
	return err == nil
}

// sync starts or stops dropbear to match the setting and the keys, and
// restarts one that an update has replaced.
func (s *sshCtl) sync() error {
	keys, _ := s.readKeys()
	want := s.enabled() && len(keys) > 0 && s.available()
	if want && s.outdated() {
		if err := s.stop(); err != nil {
			return err
		}
	}
	switch {
	case want && !s.running():
		// as start.sh: host keys made on first start, root only by key
		// (on the Dot: as techo5's scripts run it, dotSSH)
		if err := s.publish(); err != nil {
			return fmt.Errorf("ssh keys: %v", err)
		}
		p := s.places()
		cmd := exec.Command(p.server[0], p.server[1:]...)
		// it forks into the background: its output goes to clockd's log, no pipe to wait on
		cmd.Stdout, cmd.Stderr = os.Stderr, os.Stderr
		if err := cmd.Run(); err != nil {
			return fmt.Errorf("dropbear: %v", err)
		}
		for range 20 {
			if s.running() {
				return nil
			}
			time.Sleep(100 * time.Millisecond)
		}
		return errors.New("dropbear did not start")
	case !want && s.running():
		return s.stop()
	}
	return nil
}

func (s *sshCtl) hostKey() string {
	// dropbear's own key format: dropbearkey -y prints the fingerprint
	p := s.places()
	out, err := exec.Command(p.keygen[0], p.keygen[1:]...).Output()
	if err != nil {
		return ""
	}
	for _, l := range strings.Split(string(out), "\n") {
		if strings.HasPrefix(l, "Fingerprint: ") {
			f := strings.TrimPrefix(l, "Fingerprint: ")
			if i := strings.Index(f, "SHA256:"); i >= 0 {
				f = f[i:]
			}
			return strings.TrimSpace(f)
		}
	}
	return ""
}

// ---- web.SSHer ----

func (b *webBackend) SSHStatus() map[string]any {
	s := b.d.ssh
	keys, err := s.readKeys()
	m := map[string]any{"available": s.available(), "enabled": s.enabled(), "running": s.running(),
		"keys": keys, "max": sshMaxKeys}
	if keys == nil {
		m["keys"] = []sshKey{}
	}
	if err != nil {
		m["error"] = err.Error()
	}
	if s.running() {
		m["host_key"] = s.hostKey()
	}
	return m
}

func (b *webBackend) SSHAddKey(text string) (map[string]any, error) {
	s := b.d.ssh
	if !s.available() {
		if s.conn.Headless() {
			return nil, errors.New("ssh is not installed on this device (the techo5 image's dropbear is missing)")
		}
		return nil, errors.New("ssh is not installed on this clock (install-clock.sh puts dropbear on it)")
	}
	k, err := parseNewKey(text)
	if err != nil {
		return nil, err
	}
	b.sshMu.Lock()
	defer b.sshMu.Unlock()
	keys, err := s.readKeys()
	if err != nil {
		return nil, err
	}
	for _, o := range keys {
		if o.Fingerprint == k.Fingerprint {
			return nil, errors.New("that key is already there")
		}
	}
	if len(keys) >= sshMaxKeys {
		return nil, fmt.Errorf("at most %d keys", sshMaxKeys)
	}
	if err := s.writeKeys(append(keys, k)); err != nil {
		return nil, err
	}
	b.d.log.Info("ssh key added", "type", k.Type, "fingerprint", k.Fingerprint, "comment", k.Comment)
	if err := s.sync(); err != nil {
		b.d.log.Warn("ssh", "err", err)
		return nil, err
	}
	return b.SSHStatus(), nil
}

func (b *webBackend) SSHRemoveKey(fp string) (map[string]any, error) {
	s := b.d.ssh
	b.sshMu.Lock()
	defer b.sshMu.Unlock()
	keys, err := s.readKeys()
	if err != nil {
		return nil, err
	}
	kept := keys[:0:0]
	for _, k := range keys {
		if k.Fingerprint != fp {
			kept = append(kept, k)
		}
	}
	if len(kept) == len(keys) {
		return nil, errors.New("no such key")
	}
	if err := s.writeKeys(kept); err != nil {
		return nil, err
	}
	b.d.log.Info("ssh key removed", "fingerprint", fp, "left", len(kept))
	if err := s.sync(); err != nil {
		b.d.log.Warn("ssh", "err", err)
	}
	return b.SSHStatus(), nil
}

func (b *webBackend) SSHEnable(on bool) (map[string]any, error) {
	s := b.d.ssh
	b.sshMu.Lock()
	defer b.sshMu.Unlock()
	if on {
		if err := os.Remove(s.offPath()); err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, err
		}
	} else {
		if err := os.MkdirAll(filepath.Dir(s.offPath()), 0o700); err != nil {
			return nil, err
		}
		if err := os.WriteFile(s.offPath(), nil, 0o600); err != nil {
			return nil, err
		}
	}
	b.d.log.Info("ssh", "enabled", on)
	if err := s.sync(); err != nil {
		return nil, err
	}
	return b.SSHStatus(), nil
}
