package main

import (
	"strings"
	"testing"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/config"
)

func TestChooseNames(t *testing.T) {
	const mac = "10:2C:6B:00:1A:2B"
	for _, c := range []struct {
		why            string
		kind           board.Kind
		st             config.State
		existing       bool
		name, friendly string
		changed        bool
	}{
		// the clock, as before
		{"new clock", board.Luna, config.State{}, false, "lenovo-clock-1a2b", "Lenovo Smart Clock 1A2B", true},
		{"set up before unique names", board.Luna, config.State{}, true, "lenovo-clock", "Lenovo Smart Clock", true},
		{"stored", board.Luna, config.State{DeviceName: "kitchen-clock", FriendlyName: "Kitchen"}, false, "kitchen-clock", "Kitchen", false},
		{"stored without friendly", board.Luna, config.State{DeviceName: "lenovo-clock"}, true, "lenovo-clock", "Lenovo Smart Clock", false},
		{"unknown board is the clock", board.Kind(9), config.State{}, false, "lenovo-clock-1a2b", "Lenovo Smart Clock 1A2B", true},
		// the Echo Dot 2: its own names, and a chosen name never changes
		{"new Dot", board.Biscuit, config.State{}, false, "halo-1a2b", "Echo Dot 1A2B", true},
		{"Dot with a key and no name", board.Biscuit, config.State{}, true, "halo-1a2b", "Echo Dot 1A2B", true},
		{"Dot keeping a clock name", board.Biscuit, config.State{DeviceName: "lenovo-clock-5e6f", FriendlyName: "Lenovo Smart Clock 5E6F"}, false, "lenovo-clock-5e6f", "Lenovo Smart Clock 5E6F", false},
		{"Dot keeping its name", board.Biscuit, config.State{DeviceName: "halo-1a2b"}, true, "halo-1a2b", "Echo Dot 1A2B", false},
		{"Dot renamed by hand", board.Biscuit, config.State{DeviceName: "kitchen-dot", FriendlyName: "Kitchen Dot"}, true, "kitchen-dot", "Kitchen Dot", false},
		// the Echo Dot 3 is a Dot: the same names as the Dot 2
		{"new Dot 3", board.Donut, config.State{}, false, "halo-1a2b", "Echo Dot 1A2B", true},
		{"Dot 3 with a key and no name", board.Donut, config.State{}, true, "halo-1a2b", "Echo Dot 1A2B", true},
		{"Dot 3 renamed by hand", board.Donut, config.State{DeviceName: "kitchen-dot-3", FriendlyName: "Kitchen Dot 3"}, true, "kitchen-dot-3", "Kitchen Dot 3", false},
		{"a Dot name on a clock", board.Luna, config.State{DeviceName: "halo-1a2b"}, false, "halo-1a2b", "Echo Dot 1A2B", false},
		{"not the usual form", board.Luna, config.State{DeviceName: "halo-kitchen"}, false, "halo-kitchen", "Lenovo Smart Clock", false},
	} {
		n, f, ch := chooseNames(c.st, c.existing, mac, c.kind)
		if n != c.name || f != c.friendly || ch != c.changed {
			t.Errorf("%s: got %q %q %v", c.why, n, f, ch)
		}
	}
}

// The names beyond the device name, per board: the setup network, the model
// DLNA and Music Assistant see, the ESPHome project name, and the web UI's
// words. Anything not recognised is the clock.
func TestDeviceProduct(t *testing.T) {
	const mac = "10:2C:6B:00:1A:2B"
	for _, c := range []struct {
		kind                                                           board.Kind
		hotspot, product, model, project, vendor, noun, speaker, board string
	}{
		{board.Luna, "LenovoClock-1A2B", "Lenovo Smart Clock", "Lenovo Smart Clock Essential", "lenovo.smart_clock", "Lenovo or Google", "clock", "Clock speaker", "luna"},
		{board.Kind(9), "LenovoClock-1A2B", "Lenovo Smart Clock", "Lenovo Smart Clock Essential", "lenovo.smart_clock", "Lenovo or Google", "clock", "Clock speaker", "luna"},
		{board.Biscuit, "EchoDot-1A2B", "Echo Dot", "Echo Dot 2", "amazon.echo_dot_2", "Amazon", "speaker", "Speaker", "halo"},
		// the Dot 3: the Dot 2's, but its own model and project name
		{board.Donut, "EchoDot-1A2B", "Echo Dot", "Echo Dot 3", "amazon.echo_dot_3", "Amazon", "speaker", "Speaker", "halo"},
	} {
		p := productOf(c.kind)
		if h := hotspotName(mac, c.kind); h != c.hotspot {
			t.Errorf("%v: hotspot %q, want %q", c.kind, h, c.hotspot)
		}
		if p.product != c.product || p.model != c.model || p.project != c.project || p.vendor != c.vendor || p.noun != c.noun || p.speaker != c.speaker {
			t.Errorf("%v: product %+v", c.kind, p)
		}
		if w := webDevice(c.kind); w.Product != c.product || w.Model != c.model || w.Vendor != c.vendor || w.Noun != c.noun || w.Speaker != c.speaker || w.Hotspot+"-1A2B" != c.hotspot || w.Board != c.board {
			t.Errorf("%v: web device %+v", c.kind, w)
		}
	}
	// nothing of Lenovo or the clock on a Dot, and every project name keeps
	// the form Home Assistant splits
	for _, k := range []board.Kind{board.Biscuit, board.Donut} {
		d := productOf(k)
		for _, s := range []string{d.hotspot, d.product, d.model, d.project, d.vendor, d.noun, d.speaker} {
			if strings.Contains(strings.ToLower(s), "lenovo") || strings.Contains(strings.ToLower(s), "clock") {
				t.Errorf("%v still says %q", k, s)
			}
		}
	}
	for _, k := range []board.Kind{board.Luna, board.Biscuit, board.Donut} {
		if m, model, ok := strings.Cut(productOf(k).project, "."); !ok || m == "" || model == "" || strings.Contains(model, ".") {
			t.Errorf("%v: project name %q is not <maker>.<model>", k, productOf(k).project)
		}
	}
}

func TestDeviceMaker(t *testing.T) {
	for _, c := range []struct {
		kind                board.Kind
		manufacturer, model string
	}{{board.Luna, "Lenovo", "Smart Clock (clockd)"}, {board.Biscuit, "Amazon", "Echo Dot 2 (clockd)"}, {board.Donut, "Amazon", "Echo Dot 3 (clockd)"}, {board.Kind(9), "Lenovo", "Smart Clock (clockd)"}} {
		if m, x := deviceMaker(c.kind); m != c.manufacturer || x != c.model {
			t.Errorf("%v: %q %q, want %q %q", c.kind, m, x, c.manufacturer, c.model)
		}
	}
}
