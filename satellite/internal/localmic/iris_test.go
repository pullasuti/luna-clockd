package localmic

import (
	"errors"
	"io"
	"log/slog"
	"path/filepath"
	"strings"
	"testing"

	"github.com/yobert/alsa"
)

// The PDM pair's device is the Essential's (hw:0,3) unless the Mic names
// another (the Smart Clock with Alexa's hw:0,1), and the open's errors name
// it: the vendor hint is the Essential's only, and the cards' own failure
// passes as is.
func TestCaptureDevice(t *testing.T) {
	if (&Mic{}).device() != 3 || (&Mic{Device: 1}).device() != 1 {
		t.Error("the PDM pair's device is not the clock's unless the Mic names one")
	}

	old := openCards
	t.Cleanup(func() { openCards = old })
	// card 0 as a test lists it: its devices cannot be read here, so the pair is not found
	openCards = func() ([]*alsa.Card, error) { return []*alsa.Card{{Number: 0}}, nil }
	_, _, err := (&Mic{Device: 1}).openCapture()
	if err == nil || err.Error() != "hw:0,1 capture not found" {
		t.Errorf("the Smart Clock with Alexa's pair: %v", err)
	}
	_, _, err = (&Mic{}).openCapture()
	if err == nil || err.Error() != "hw:0,3 capture not found" {
		t.Errorf("the clock's pair: %v", err)
	}
	openCards = func() ([]*alsa.Card, error) { return nil, errors.New("no /dev/snd here") }
	if _, _, err = (&Mic{Device: 1}).openCapture(); err == nil || err.Error() != "no /dev/snd here" {
		t.Errorf("the cards' failure: %v", err)
	}

	// a device that is found but does not open (no such node here): the
	// text names it; the vendor's hint goes with the clock's device only
	none := &alsa.Device{Number: 1, Path: filepath.Join(t.TempDir(), "pcmC0D1c"), Record: true}
	_, _, err = (&Mic{Device: 1}).commitCapture(none, []*alsa.Card{{Number: 0}}, "hw:0,1")
	if err == nil || !strings.HasPrefix(err.Error(), "open hw:0,1: ") || strings.Contains(err.Error(), "iot_audio_capture") {
		t.Errorf("the Smart Clock with Alexa's pair: %v", err)
	}
	none.Number = 3
	_, _, err = (&Mic{}).commitCapture(none, nil, "hw:0,3")
	if err == nil || !strings.HasPrefix(err.Error(), "open hw:0,3 (is iot_audio_capture still running?): ") {
		t.Errorf("the clock's pair: %v", err)
	}
}

// Run on the Smart Clock with Alexa's pair is the Essential's chain on its
// device: the speaker mix hooked as the echo canceller's reference once the
// capture is open (never without one), and without a helper (allowed there:
// apmd not installed yet) plain blocks and the open still asked for the
// Essential's parameters. The clock's own sources refuse to run without a
// helper, and ask nothing of any device.
func TestPDMRunWithoutHelper(t *testing.T) {
	old := openCards
	t.Cleanup(func() { openCards = old })
	opens := 0
	openCards = func() ([]*alsa.Card, error) { opens++; return nil, errors.New("no card here") }

	var hooked int
	hook := func(func([]float32)) { hooked++ }
	quiet := slog.New(slog.NewTextHandler(io.Discard, nil))
	m := &Mic{Device: 1, HelperOptional: true, PreGainDB: 40, SetReference: hook, Log: quiet}
	if err := m.Run(t.Context(), func([]int16) {}); err == nil || err.Error() != "no card here" {
		t.Errorf("Run: %v, want the device's error", err)
	}
	if hooked != 0 {
		t.Errorf("the speaker mix hooked %d times for a capture that never opened", hooked)
	}
	if m.hop != plainHop {
		t.Errorf("blocks of %d samples without a helper, want %d", m.hop, plainHop)
	}
	if opens != 1 {
		t.Errorf("the cards asked %d times, want once", opens)
	}

	hooked, opens = 0, 0
	m = &Mic{PreGainDB: 40, SetReference: hook, Log: quiet}
	if err := m.Run(t.Context(), func([]int16) {}); err == nil || err.Error() != "localmic: no canceller helper" {
		t.Errorf("the clock's source without a helper: %v", err)
	}
	if hooked != 0 || opens != 0 {
		t.Errorf("the clock's source without a helper: hooked %d, cards asked %d", hooked, opens)
	}
}
