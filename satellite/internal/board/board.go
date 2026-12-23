// Package board tells which device clockd runs on.
//
// Two kinds. Luna is the Lenovo Smart Clock Essential: a TM1652 clock face on
// two UARTs, four status LEDs and a night light. Biscuit is the Echo Dot 2
// (clockd on it is the "halo"): no display and no night light; its 12-segment
// LED ring is its lights. Anything else counts as the clock, so on an unknown
// box the face loop opens the display exactly as it always did.
//
// Detection is read-only and says "Echo Dot 2" only on a positive sign of one:
// the SoC in the device tree (MT8163), the bootloader's androidboot.hardware
// on the kernel command line, or techo5's release file naming its Dot 2 image.
// Nothing here opens a device node.
package board

import (
	"os"
	"strings"
	"sync"
)

// Kind of device clockd runs on.
type Kind int

const (
	// Luna: the Lenovo Smart Clock Essential, also for anything not recognised.
	Luna Kind = iota
	// Biscuit: the Echo Dot 2.
	Biscuit
)

// String is the device's nickname as the user knows it (luna, halo): for the
// log and the web UI, never for file or package names.
func (k Kind) String() string {
	if k == Biscuit {
		return "halo"
	}
	return "luna"
}

// Headless reports whether the device has no clock face to drive.
func (k Kind) Headless() bool { return k == Biscuit }

// The files the detection reads.
const (
	modelFile   = "/proc/device-tree/model" // the device tree's model ("MT8163" on the Dot 2)
	cmdlineFile = "/proc/cmdline"           // the bootloader's androidboot.* arguments
	releaseFile = "/etc/techo5-release"     // techo5-dot's image: "techo5-dot <version> (<commit>)"
)

var current = sync.OnceValue(Detect)

// Current is the device clockd runs on, read once.
func Current() Kind { return current() }

// boardEnv names the device for the PC test rigs (CLOCKD_BOARD=halo|luna),
// which have none of the signs below: the Dot's rescue mode and its boot
// health are run there without a Dot. Never set on a device.
const boardEnv = "CLOCKD_BOARD"

// Detect reads the device tree, the kernel command line and techo5's release
// file and says which device this is.
func Detect() Kind {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(boardEnv))) {
	case "halo":
		return Biscuit
	case "luna":
		return Luna
	}
	return detect(read(modelFile), read(cmdlineFile), read(releaseFile))
}

// detect is Detect for the three file contents ("" = none). The Echo Dot 2
// shows in any one of them.
func detect(model, cmdline, release string) Kind {
	// the device tree names the SoC (the file ends with a NUL)
	if strings.Contains(strings.ToLower(model), "mt8163") {
		return Biscuit
	}
	// the bootloader's hardware name on the kernel command line
	for _, f := range strings.Fields(cmdline) {
		if strings.EqualFold(f, "androidboot.hardware=mt8163") {
			return Biscuit
		}
	}
	// techo5's image name: techo5-dot is the Echo Dot 2 (techo5-donut is the
	// Echo 2nd gen, techo5-cannoli another Dot: not ours)
	if f := strings.Fields(release); len(f) > 0 && f[0] == "techo5-dot" {
		return Biscuit
	}
	return Luna
}

// read is a file's content ("" without it).
func read(p string) string {
	b, err := os.ReadFile(p)
	if err != nil {
		return ""
	}
	return string(b)
}
