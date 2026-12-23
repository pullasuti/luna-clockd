package web

import "strings"

// Device is what the device is called in the UI's own words. index.html and
// setup.html hold placeholders for them ([[product]], [[noun]], ...), filled
// in when the page is served (page), so every text is right in the first
// byte: the title and the header show before /api/status says which device
// this is, and the login page has no status at all. The zero value is the
// Lenovo clock.
type Device struct {
	Product string // as its maker names it: "Lenovo Smart Clock", "Echo Dot"
	Model   string // for a sentence, and the model the network sees: "Lenovo Smart Clock Essential", "Echo Dot 2"
	Vendor  string // its maker, whose cloud clockd does not use: "Lenovo or Google", "Amazon"
	Noun    string // how a sentence names it: "clock", "speaker"
	Speaker string // its own output in the Player: "Clock speaker", "Speaker"
	Hotspot string // the setup network's name before its suffix: "LenovoClock", "EchoDot"
	Board   string // internal/board's nickname, for the page's per-device texts: "luna", "halo"
}

// clockDevice is the Lenovo clock, and what a Device with gaps gets.
var clockDevice = Device{Product: "Lenovo Smart Clock", Model: "Lenovo Smart Clock Essential", Vendor: "Lenovo or Google",
	Noun: "clock", Speaker: "Clock speaker", Hotspot: "LenovoClock", Board: "luna"}

// noun is how a sentence names the device (never "").
func (d Device) noun() string {
	if d.Noun != "" {
		return d.Noun
	}
	return clockDevice.Noun
}

// product is the device's name as its maker gives it (never ""): what the
// pages' [[product]] placeholder fills in.
func (d Device) product() string {
	if d.Product != "" {
		return d.Product
	}
	return clockDevice.Product
}

// page fills the placeholders of an HTML page with the device's words; a word
// left empty is the clock's.
func (d Device) page(b []byte) []byte {
	c := clockDevice
	if d.Product != "" {
		c.Product = d.Product
	}
	if d.Model != "" {
		c.Model = d.Model
	}
	if d.Vendor != "" {
		c.Vendor = d.Vendor
	}
	if d.Noun != "" {
		c.Noun = d.Noun
	}
	if d.Speaker != "" {
		c.Speaker = d.Speaker
	}
	if d.Hotspot != "" {
		c.Hotspot = d.Hotspot
	}
	if d.Board != "" {
		c.Board = d.Board
	}
	r := strings.NewReplacer(
		"[[board]]", c.Board,
		"[[product]]", c.Product,
		"[[model]]", c.Model,
		"[[vendor]]", c.Vendor,
		"[[noun]]", c.Noun,
		"[[Noun]]", strings.ToUpper(c.Noun[:1])+c.Noun[1:],
		"[[speaker]]", c.Speaker,
		"[[hotspot]]", c.Hotspot,
	)
	return []byte(r.Replace(string(b)))
}
