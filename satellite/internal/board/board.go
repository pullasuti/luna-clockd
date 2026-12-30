// Package board tells which device clockd runs on.
//
// Luna is the Lenovo Smart Clock Essential: a TM1652 clock face on two UARTs,
// four status LEDs and a night light. Biscuit is the Echo Dot 2 and Donut the
// Echo Dot 3 (2018): clockd on either is the "halo", with no display and no
// night light; the 12-segment LED ring is the lights. The two Dots share the
// platform (techo5/halo Linux, its Wi-Fi, SSH and state directory: Dot) but
// not the hardware behind it (audio, microphones, the mute), so code that
// drives hardware asks for the exact kind. Anything not recognised counts as
// the clock, so on an unknown box the face loop opens the display exactly as
// it always did; an Echo board that is neither Dot (the Echo Input, the Echo
// Dot 5) is Unsupported and clockd refuses to start there.
//
// Iris is the Lenovo Smart Clock with Alexa (CD-4N342Y): the Essential's
// kind of clock (a face, status LEDs, a night light, buttons, a speaker,
// microphones) on another board, with other chips behind them. It is a clock,
// not a Dot, but its parts are not driven the way the Essential's are, so
// code that drives hardware asks for the exact kind there too and, until it
// knows a part, leaves that part alone.
//
// Detection is read-only and names a Dot only on a positive sign of one: the
// SoC in the device tree's model (MT8163, the Dot 2), the device tree's
// compatible list (amzn,donut) or Amazon's device type in idme (the Dot 3:
// its SoC, MT8167, is the Echo Input's too), the bootloader's
// androidboot.hardware on the kernel command line, or techo5's release file.
// The Smart Clock with Alexa is named by Amlogic's board id in the device
// tree alone, an exact match: the Essential's id starts with the same words.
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
	// Donut: the Echo Dot 3 (2018, D9N29T; not the 2019 refresh).
	Donut
	// Unsupported: an Echo board that is neither Dot (the Echo Input, which
	// shares the Dot 3's SoC and techo5 image, the Echo Dot 5, another MT8167
	// box). clockd refuses to start on it.
	Unsupported
	// Iris: the Lenovo Smart Clock with Alexa (CD-4N342Y). A clock with a
	// face, but its face, lights, buttons, speaker and microphones are not the
	// Essential's: code that drives them asks for this kind (board.go's
	// package comment).
	Iris
)

// String is the device's nickname as the user knows it (luna, halo): for the
// log and the web UI, never for file or package names. Both Dots are the halo.
func (k Kind) String() string {
	switch k {
	case Biscuit, Donut:
		return "halo"
	case Unsupported:
		return "unsupported"
	case Iris:
		return "iris"
	}
	return "luna"
}

// Headless reports whether the device has no clock face to drive: the Echo
// Dots, and a board clockd refuses. The Smart Clock with Alexa has a face,
// like the Essential; whether clockd drives it is another matter (the face
// loop asks for the kind).
func (k Kind) Headless() bool {
	switch k {
	case Biscuit, Donut, Unsupported:
		return true
	}
	return false
}

// Dot reports whether the device is an Echo Dot running halo: the platform
// both Dots share (techo5/halo Linux, /data/halo, its wpa_supplicant and
// dropbear, the halo names). Their hardware differs: ask for the kind there.
func (k Kind) Dot() bool { return k == Biscuit || k == Donut }

// Product is the device's name for the log ("Echo Dot 3").
func (k Kind) Product() string {
	switch k {
	case Biscuit:
		return "Echo Dot 2"
	case Donut:
		return "Echo Dot 3"
	case Unsupported:
		return "unsupported Echo device"
	case Iris:
		return "Lenovo Smart Clock (Alexa)"
	}
	return "Lenovo Smart Clock"
}

// The files the detection reads.
const (
	modelFile      = "/proc/device-tree/model"         // the device tree's model ("MT8163" on the Dot 2, "MT8167B" on the Dot 3)
	compatibleFile = "/proc/device-tree/compatible"    // NUL-separated: "amzn,donut-pvt", "amzn,donut" on the Dot 3
	deviceTypeFile = "/proc/idme/device_type_id"       // Amazon's device type: A32DOYMUN6DTXA the Dot 3, A1JJ0KFC4ZPNJ3 the Echo Input
	cmdlineFile    = "/proc/cmdline"                   // the bootloader's androidboot.* arguments
	releaseFile    = "/etc/techo5-release"             // techo5's image: "techo5-dot <version> (<commit>)"
	dtIDFile       = "/proc/device-tree/amlogic-dt-id" // Amlogic's board id: "axg_s420_v03" on the Smart Clock with Alexa, "axg_s420_v03gva" on the Essential (NUL-terminated)
)

// Amazon's device type of the Echo Dot 3 (2018), as techo5's installer and
// boot scripts go by it (techo5-dot docs/hardware-donut.md).
const donutDeviceType = "A32DOYMUN6DTXA"

// irisDTID is the Smart Clock with Alexa's board id in the device tree
// (amlogic-dt-id), matched as a whole: the Essential's is this id with "gva"
// on the end.
const irisDTID = "axg_s420_v03"

var current = sync.OnceValue(Detect)

// Current is the device clockd runs on, read once.
func Current() Kind { return current() }

// boardEnv names the device for the PC test rigs (CLOCKD_BOARD=halo|donut|luna|iris),
// which have none of the signs below: the Dot's rescue mode and its boot
// health are run there without a Dot. halo is the Echo Dot 2. Never set on a
// device.
const boardEnv = "CLOCKD_BOARD"

// Detect reads the device tree, idme, the kernel command line and techo5's
// release file and says which device this is.
func Detect() Kind {
	switch strings.ToLower(strings.TrimSpace(os.Getenv(boardEnv))) {
	case "halo":
		return Biscuit
	case "donut":
		return Donut
	case "iris":
		return Iris
	case "luna":
		return Luna
	}
	return detect(signs{
		model:      read(modelFile),
		compatible: read(compatibleFile),
		deviceType: read(deviceTypeFile),
		cmdline:    read(cmdlineFile),
		release:    read(releaseFile),
		dtID:       read(dtIDFile),
	})
}

// signs are the detection's file contents ("" = none).
type signs struct {
	model, compatible, deviceType, cmdline, release, dtID string
}

// detect is Detect for the files' contents. The Smart Clock with Alexa shows
// in its board id alone. The Echo Dot 2 shows in any one of its signs; the
// Dot 3 only in its own identity (the device tree's compatible list or idme),
// since its SoC and techo5 image are the Echo Input's too.
func detect(s signs) Kind {
	model := strings.ToLower(s.model)
	hardware := ""
	for _, f := range strings.Fields(s.cmdline) {
		if k, v, ok := strings.Cut(f, "="); ok && strings.EqualFold(k, "androidboot.hardware") {
			hardware = strings.ToLower(v)
		}
	}
	image := ""
	if f := strings.Fields(s.release); len(f) > 0 {
		image = f[0]
	}
	// the Smart Clock with Alexa: Amlogic's board id, the whole of it (the
	// file ends with a NUL; the Essential's id has the same start)
	if strings.TrimSpace(strings.Trim(s.dtID, "\x00")) == irisDTID {
		return Iris
	}
	// the Echo Dot 2: the SoC in the device tree (the file ends with a NUL),
	// the bootloader's hardware name, or techo5's Dot 2 image
	if strings.Contains(model, "mt8163") || hardware == "mt8163" || image == "techo5-dot" {
		return Biscuit
	}
	// the Echo Dot 3: its own name in the device tree, or its device type
	for _, c := range strings.Split(s.compatible, "\x00") {
		if c = strings.ToLower(strings.TrimSpace(c)); c == "amzn,donut" || strings.HasPrefix(c, "amzn,donut-") {
			return Donut
		}
	}
	if strings.TrimSpace(strings.TrimRight(s.deviceType, "\x00")) == donutDeviceType {
		return Donut
	}
	// another Echo board: the Dot 3's SoC without its identity (the Echo
	// Input), or a techo5 image of another device (techo5-cannoli)
	if strings.Contains(model, "mt8167") || strings.Contains(model, "mt8516") || hardware == "mt8167" ||
		strings.HasPrefix(image, "techo5-") {
		return Unsupported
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
