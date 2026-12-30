package main

import (
	"strings"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/web"
)

// Device names. Two devices must not share a name (Home Assistant and mDNS
// tell them apart by it), so a new install takes the end of its MAC address:
// the Lenovo clock becomes "lenovo-clock-1a2b" / "Lenovo Smart Clock 1A2B"
// (the Smart Clock with Alexa too), either Echo Dot "halo-1a2b" / "Echo Dot
// 1A2B". A clock that was set up before names were unique keeps
// "lenovo-clock", so Home Assistant doesn't lose it. The choice is stored in
// state.json and never changes by itself, on either device; -name and
// -friendly on the command line still win.

const (
	legacyName     = "lenovo-clock"
	legacyFriendly = "Lenovo Smart Clock"
	dotName        = "halo"
	dotFriendly    = "Echo Dot"
)

// macSuffix is the last two bytes of the MAC as 4 lowercase hex digits.
func macSuffix(mac string) string {
	h := strings.ToLower(strings.ReplaceAll(mac, ":", ""))
	if len(h) < 4 {
		return "0000"
	}
	return h[len(h)-4:]
}

// chooseNames returns the device name and friendly name of a device of kind
// kind. existing: it was already set up (has an API key) before this logic
// existed. A name in state stays as it is; a new one names the device it is
// chosen on, so a Dot never becomes a "Lenovo Smart Clock".
func chooseNames(st config.State, existing bool, mac string, kind board.Kind) (name, friendly string, changed bool) {
	if st.DeviceName != "" {
		return st.DeviceName, friendlyFor(st), false
	}
	if existing && !kind.Dot() {
		return legacyName, legacyFriendly, true
	}
	sfx := macSuffix(mac)
	if kind.Dot() {
		return dotName + "-" + sfx, dotFriendly + " " + strings.ToUpper(sfx), true
	}
	return legacyName + "-" + sfx, legacyFriendly + " " + strings.ToUpper(sfx), true
}

// friendlyFor is the friendly name of a stored device name: the one in the
// state, else the one that goes with the device name when it has the usual
// form, else the clock's.
func friendlyFor(st config.State) string {
	if st.FriendlyName != "" {
		return st.FriendlyName
	}
	if rest, ok := strings.CutPrefix(st.DeviceName, dotName+"-"); ok && len(rest) == 4 {
		return dotFriendly + " " + strings.ToUpper(rest)
	}
	return legacyFriendly
}

// hotspotName is the setup network's name: "LenovoClock-1A2B" on the clock,
// "EchoDot-1A2B" on the Dot.
func hotspotName(mac string, kind board.Kind) string {
	return productOf(kind).hotspot + "-" + strings.ToUpper(macSuffix(mac))
}

// deviceMaker is what the ESPHome API reports as the device's maker and model:
// a Dot is an Amazon Echo Dot (the 2 or the 3), whatever name the user gave
// it, and the Smart Clock with Alexa is Lenovo's by its model number (the
// Essential is "Smart Clock (clockd)" there). (Home Assistant's device page
// shows the project name's two halves instead, see deviceProduct.project.)
func deviceMaker(kind board.Kind) (manufacturer, model string) {
	switch kind {
	case board.Biscuit:
		return "Amazon", "Echo Dot 2 (clockd)"
	case board.Donut:
		return "Amazon", "Echo Dot 3 (clockd)"
	case board.Iris:
		return "Lenovo", "CD-4N342Y"
	}
	return "Lenovo", "Smart Clock (clockd)"
}

// deviceProduct is what the device is called where its board is named, beyond
// the device name: on the network (the setup hotspot, DLNA, Sendspin, Home
// Assistant's device page) and in the web UI's own texts (webDevice). A name
// the user gave it (state.json) never comes from here.
type deviceProduct struct {
	product string // as its maker names it, without the device name's suffix: "Lenovo Smart Clock", "Echo Dot"
	hotspot string // the setup network's name before its suffix: "LenovoClock", "EchoDot"
	model   string // what DLNA apps and Music Assistant see: "Lenovo Smart Clock Essential", "Echo Dot 2", "Echo Dot 3"
	// project is the ESPHome project name. Home Assistant splits it at its dot
	// into the maker and the model of its device page (it shows those, not
	// deviceMaker's); the device's name, its MAC and every entity id come
	// from elsewhere, so changing it only changes that line there.
	project string // "lenovo.smart_clock", "amazon.echo_dot_2", "amazon.echo_dot_3"
	vendor  string // its maker, whose cloud clockd does not use: "Lenovo or Google", "Amazon"
	noun    string // how the web UI's sentences name it: "clock", "speaker"
	speaker string // its own output in the Player: "Clock speaker", "Speaker"
}

// dotProduct is the Echo Dot's deviceProduct: both generations are "the Echo
// Dot" to their users; only the model, and the project with it, names which.
var dotProduct = deviceProduct{product: dotFriendly, hotspot: "EchoDot", vendor: "Amazon", noun: "speaker", speaker: "Speaker"}

// irisProduct is the Smart Clock with Alexa's: a clock to its user, as the
// Essential is, under its own name; its cloud is Amazon's.
var irisProduct = deviceProduct{product: legacyFriendly, hotspot: "LenovoClock", model: "Lenovo Smart Clock (Alexa)",
	project: "lenovo.smart_clock_alexa", vendor: "Lenovo or Amazon", noun: "clock", speaker: "Clock speaker"}

// productOf is the deviceProduct of a device; anything not recognised is the
// clock.
func productOf(kind board.Kind) deviceProduct {
	switch kind {
	case board.Biscuit:
		dot := dotProduct
		dot.model, dot.project = "Echo Dot 2", "amazon.echo_dot_2"
		return dot
	case board.Donut:
		dot := dotProduct
		dot.model, dot.project = "Echo Dot 3", "amazon.echo_dot_3"
		return dot
	case board.Iris:
		return irisProduct
	}
	return deviceProduct{product: legacyFriendly, hotspot: "LenovoClock", model: "Lenovo Smart Clock Essential",
		project: "lenovo.smart_clock", vendor: "Lenovo or Google", noun: "clock", speaker: "Clock speaker"}
}

// webDevice is the device's words for the web UI's own texts (web.Device):
// the page's title, header, footer, login and setup pages.
func webDevice(kind board.Kind) web.Device {
	p := productOf(kind)
	return web.Device{Product: p.product, Model: p.model, Vendor: p.vendor, Noun: p.noun, Speaker: p.speaker,
		Hotspot: p.hotspot, Board: kind.String()}
}
