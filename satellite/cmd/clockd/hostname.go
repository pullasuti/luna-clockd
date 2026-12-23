package main

import (
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/sys/unix"

	"lenovo-satellite/internal/board"
)

// The Echo Dot 2's host name. clockd is the only thing on the Dot that knows
// what the unit is called (state.json's device_name, names.go), so at its
// start it gives the kernel that name (what `hostname`, `uname -n` and an SSH
// prompt say) and writes it to /etc/hostname, which boot.sh applies at the
// next boot (`hostname -F /etc/hostname`, before techo5-net starts the DHCP
// client). The clock keeps its own: Android's init names it, and its udhcpc
// (device/bin/dhcp.sh) is given the device name at its start.
//
// The DHCP client is techo5's (techo5-net): `udhcpc -i wlan0 -B -s
// /run/techo5/udhcpc.sh -b -t 8 -p /run/udhcpc.pid`, without `-x hostname:`
// and without `-F`. busybox's udhcpc has no other source for a host name (the
// option comes from its -x list, read once at its start into client_data's
// options and added to every packet as is: dhcpc.c, add_client_options), so
// the Dot's DHCP requests carry no name at all and a router lists it by its
// address or not at all, whatever the kernel's name is. A renew (SIGUSR1)
// re-sends those same options: it cannot carry the new name, so none is sent
// (clockd's renew, wifiwatch.go dhcpClient, is for the clock's own udhcpc).
// Restarting udhcpc with the name would be clockd taking techo5's lease (its
// `restart` also restarts the supplicant: the association drops with it). The
// base's one line does it: techo5-net with `-x hostname:$(hostname)` sends
// the name from the second boot on (boot.sh applies /etc/hostname before
// techo5-net runs), and a rename reaches the router after the next boot, as
// on the clock.
//
// Flash: /etc/hostname is on the slot's root filesystem, so it is written
// only when its content differs (once after an install, once per rename).
//
// The same name goes to /data/halo/hostname (userdata, shared by both slots):
// a slot fresh from a base update holds the image's /etc/hostname, and its
// first boot sent "techo5" to the router before clockd could write it. halo
// base 0.1.2's boot.sh applies the userdata copy before techo5-net starts.

// The knobs the tests turn: the kernel call, the kernel's answer and the file.
var (
	setKernelHostName = func(name string) error { return unix.Sethostname([]byte(name)) }
	kernelHostName    = os.Hostname
	etcHostName       = "/etc/hostname"
	dataHostName      = "/data/halo/hostname"
)

// hostNameOf is a device name as a host name: what the kernel, DNS and
// udhcp's hostname option take (RFC 1123: letters, digits and hyphens, none
// at the ends, one label of at most 63 bytes). Anything else becomes a
// hyphen; nothing left is the board's own name.
func hostNameOf(name string) string {
	var b strings.Builder
	for _, c := range strings.ToLower(name) {
		switch {
		case c >= 'a' && c <= 'z', c >= '0' && c <= '9', c == '-':
			b.WriteRune(c)
		default:
			b.WriteByte('-')
		}
	}
	h := strings.Trim(b.String(), "-")
	if len(h) > 63 {
		h = strings.TrimRight(h[:63], "-")
	}
	if h == "" {
		return dotName
	}
	return h
}

// dotHostName gives the Dot its name: the kernel's and /etc/hostname (above).
// Nothing on the clock, and nothing on a PC rig (CLOCKD_BOARD names the
// device for the tests; a rig keeps its host's name). False: not done here.
func dotHostName(kind board.Kind, name string, log *slog.Logger) bool {
	if kind != board.Biscuit || os.Getenv("CLOCKD_BOARD") != "" {
		return false
	}
	if err := applyHostName(name, log); err != nil {
		log.Warn("host name not set", "err", err)
	}
	return true
}

// applyHostName sets the kernel's host name to hostNameOf(name) and makes
// /etc/hostname say the same, each only where it differs. One failing part
// does not stop the other; the errors are returned together.
func applyHostName(name string, log *slog.Logger) error {
	h := hostNameOf(name)
	var errs []error
	if cur, err := kernelHostName(); err == nil && cur != h {
		if err := setKernelHostName(h); err != nil {
			errs = append(errs, errors.New("kernel: "+err.Error()))
		} else {
			log.Info("host name set", "name", h, "was", cur)
		}
	}
	for _, p := range []string{etcHostName, dataHostName} {
		written, err := writeHostNameFile(p, h)
		switch {
		case err != nil:
			errs = append(errs, errors.New("hostname file "+p+": "+err.Error()))
		case written:
			log.Info("host name written to "+p, "name", h)
		}
	}
	return errors.Join(errs...)
}

// writeHostNameFile makes path hold name and a newline. False: it already
// did. A different file is written beside itself and renamed over it, so a
// power cut leaves the old one, never a half.
func writeHostNameFile(path, name string) (bool, error) {
	if b, err := os.ReadFile(path); err == nil && strings.TrimSpace(string(b)) == name {
		return false, nil
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".hostname-*")
	if err != nil {
		return false, err
	}
	defer os.Remove(tmp.Name()) // nothing left once renamed
	if _, err := tmp.WriteString(name + "\n"); err != nil {
		tmp.Close()
		return false, err
	}
	if err := tmp.Close(); err != nil {
		return false, err
	}
	if err := os.Chmod(tmp.Name(), 0o644); err != nil {
		return false, err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return false, err
	}
	return true, nil
}

// hostNameFollows gives the unit the daemon's name: at the Dot's start and
// again after a rename (the web UI changes d.name, then calls this: the
// kernel's name follows at once, the file and so the next boot too).
func (d *daemon) hostNameFollows() { dotHostName(d.board, d.name, d.log) }
