package localmic

import (
	"fmt"
	"log/slog"

	"lenovo-satellite/internal/alsactl"
)

// The Echo Dot 2's four TLV320ADC3101s come up with their microphone inputs
// not connected (the "Ip Select ... DIF1" switches off), the 6 dB input
// attenuation on and the PGA at 0 dB: the capture runs and every channel is
// the converters' own floor (Dot #1 on halo's base, 2026-12-07: -70 dBFS,
// wake word and speech never heard). techo5-dot's echod routed them on every
// open (techo5 echod internal/hardware/mic/gain.go, MIT); with echod gone
// from halo's base, clockd does it.
const (
	arrayCard = 0
	// arrayPGA is the converters' analog gain in half-dB steps: 40 = 20 dB,
	// the vendor's and techo5-dot's default.
	arrayPGA = 40
)

// arrayADCs are the four converters the seven microphones arrive on.
var arrayADCs = []string{"A", "B", "C", "D"}

// arrayRoute is every control and the value it needs: each ADC's two
// differential inputs connected, their input attenuation off, both channels
// unmuted, and the PGA.
func arrayRoute() [][2]any {
	var out [][2]any
	for _, a := range arrayADCs {
		out = append(out,
			[2]any{fmt.Sprintf("ADC_%s DIF1_L Input Gain", a), int64(0)},
			[2]any{fmt.Sprintf("ADC_%s DIF1_R Input Gain", a), int64(0)},
			[2]any{fmt.Sprintf("ADC_%[1]s Left Ip Select ADC_%[1]s DIF1_L switch", a), int64(1)},
			[2]any{fmt.Sprintf("ADC_%[1]s Right Ip Select ADC_%[1]s DIF1_R switch", a), int64(1)},
			[2]any{fmt.Sprintf("ADC_%s Left Mute", a), int64(0)},
			[2]any{fmt.Sprintf("ADC_%s Right Mute", a), int64(0)},
			[2]any{fmt.Sprintf("ADC_%s MICPGA Volume Ctrl", a), int64(arrayPGA)},
		)
	}
	return out
}

// intSetter is the part of *alsactl.Mixer routeArray needs (a test records).
type intSetter interface {
	SetInt(name string, v int64) error
}

// routeArray writes arrayRoute, each control the other way first: the
// driver keeps what it last wrote and skips a write that changes nothing, so
// a converter that went through a reset would otherwise stay where the reset
// left it (techo5-dot saw that on a unit). It returns the first error; the
// rest are still written.
func routeArray(m intSetter) error {
	var first error
	for _, c := range arrayRoute() {
		name, v := c[0].(string), c[1].(int64)
		other := 1 - v
		if v > 1 {
			other = v - 1
		}
		_ = m.SetInt(name, other)
		if err := m.SetInt(name, v); err != nil && first == nil {
			first = fmt.Errorf("%s: %w", name, err)
		}
	}
	return first
}

// RouteArray connects the Echo Dot 2's microphones to their converters (card
// 0's mixer). A failure is logged: the array then runs, deaf, and the log
// says why.
func RouteArray(log *slog.Logger) {
	m, err := alsactl.Open(arrayCard)
	if err != nil {
		log.Warn("microphone routing: the mixer", "err", err)
		return
	}
	defer m.Close()
	if err := routeArray(m); err != nil {
		log.Warn("microphone routing", "err", err)
		return
	}
	log.Info("microphones routed", "adcs", len(arrayADCs), "pga_db", arrayPGA/2)
}
