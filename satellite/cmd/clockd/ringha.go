package main

import (
	esphome "github.com/ygelfand/go-esphome-device"

	"lenovo-satellite/internal/config"
)

// The Echo Dot 2's ring in Home Assistant: the "LED speaking style" dropdown
// for leds.speak_style, the ring's four ways of showing the speaking state
// (ring.go). A device without a ring (the Lenovo clock) has no such entity.
// The web UI's "Light ring" card (Lights tab) sets the same setting; each
// side shows what is saved, so they never disagree:
//   - a choice in Home Assistant saves the style at once (a user action;
//     config.json is not rewritten for the choice that is already saved) and
//     syncSpeakStyle shows it in the dropdown;
//   - a save from the web page goes through syncSettings, which shows the
//     saved style in the dropdown (as the LED brightness).

// speakStyles are the dropdown's options by name and the config values they
// stand for (config.SpeakStyle*).
var speakStyles = [...]struct{ name, value string }{
	{"Steps", config.SpeakStyleSteps},
	{"Dots", config.SpeakStyleDots},
	{"Voicebox", config.SpeakStyleVoicebox},
	{"Column", config.SpeakStyleColumn},
}

// speakStyleName is the dropdown's name of a saved style; a file that says
// nothing (or a style this clockd does not know: Load makes it steps) is the
// default's name.
func speakStyleName(value string) string {
	for _, s := range speakStyles {
		if s.value == value {
			return s.name
		}
	}
	return speakStyles[0].name
}

// speakStyleValue is the config value of a dropdown option; ok is false for
// anything that is not one.
func speakStyleValue(name string) (value string, ok bool) {
	for _, s := range speakStyles {
		if s.name == name {
			return s.value, true
		}
	}
	return "", false
}

// speakStyleOptions lists the dropdown's options.
func speakStyleOptions() []string {
	opts := make([]string, len(speakStyles))
	for i, s := range speakStyles {
		opts[i] = s.name
	}
	return opts
}

// ledSpeakStyleEntity is the "LED speaking style" dropdown: nil without a
// ring (the clock, a Dot whose ring was not found).
func (d *daemon) ledSpeakStyleEntity() *esphome.Select {
	if !d.ledRing.present() {
		return nil
	}
	sel := &esphome.Select{
		Base:    esphome.Base{ObjectID: "led_speaking_style", Name: "LED speaking style", Category: esphome.CategoryConfig, Icon: "mdi:waveform"},
		Options: speakStyleOptions(),
	}
	sel.OnCommand = func(name string) {
		style, ok := speakStyleValue(name)
		if !ok {
			d.log.Warn("LED speaking style from Home Assistant: no such style", "style", name)
			d.syncSpeakStyle() // the dropdown back on what is saved
			return
		}
		if err := d.cfg.Update(func(c *config.Config) { c.LEDs.SpeakStyle = style }); err != nil {
			d.log.Warn("LED speaking style: not saved", "err", err)
		}
		d.log.Info("LED speaking style set from Home Assistant", "style", style)
		d.syncSpeakStyle()
	}
	d.speakStyle = sel
	d.syncSpeakStyle()
	return sel
}

// syncSpeakStyle shows the saved speaking style in the dropdown.
func (d *daemon) syncSpeakStyle() {
	if d.speakStyle != nil {
		d.speakStyle.Set(speakStyleName(d.cfg.Get().LEDs.SpeakStyle))
	}
}
