package tui

import (
	"slices"
	"strings"
)

// What the clock is, as its status tells it: the board ("board", the device's
// nickname: luna, halo, iris) and the parts it lacks ("without", as clockd
// names them: usb, nightlight, proximity, soc_temp). The web page hides the
// controls and settings of a missing part (its data-needs); so does this.
//
// The Smart Clock with Alexa (iris) has no night light and no USB socket, and
// its five status LEDs sit behind one diffuser, where different colours side
// by side turn muddy: its clockd keeps the classic colour sets out of its
// settings (config.OneColourLEDs), and the colour picker here offers none.

// The parts a setting can need, by the status's name.
const (
	partUSB        = "usb"
	partNightLight = "nightlight"
)

// without reports whether the clock lacks a part: before the first status,
// or from an older server, nothing is lacking.
func (m *Model) without(part string) bool {
	return m.Status != nil && slices.Contains(m.Status.Without, part)
}

// oneColourLEDs: the clock's status LEDs show one colour at a time, the
// Smart Clock with Alexa's. The page goes by the board's nickname alone, as
// here (the Essential and the Echo Dots are "luna" and "halo").
func (m *Model) oneColourLEDs() bool {
	return m.Status != nil && strings.EqualFold(m.Status.Board, "iris")
}

// fieldNeeds: the settings that exist only on a device with a part (the
// page's data-needs on them): hidden here while the clock lacks it.
var fieldNeeds = map[string]string{
	"leds.speak_night_light":  partNightLight,
	"night.night_light":       partNightLight,
	"night.night_light_level": partNightLight,
	"dlna.server":             partUSB, // sharing the USB drive: there is no socket
}

// settingShown reports whether the setting's part is there (true of a setting
// that needs none).
func (m *Model) settingShown(f *settingsField) bool {
	need, ok := fieldNeeds[f.path]
	return !ok || !m.without(need)
}

// ledChoices is what the LED colour picker offers: the page's swatches,
// without the classic sets on a clock whose LEDs take one colour.
func (m *Model) ledChoices() [][2]string {
	if !m.oneColourLEDs() {
		return ledPresets
	}
	var out [][2]string
	for _, p := range ledPresets {
		if !strings.HasPrefix(p[0], "classic") {
			out = append(out, p)
		}
	}
	return out
}
