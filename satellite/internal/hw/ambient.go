package hw

import (
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// AmbientLight is the device's ambient light sensor: the IIO device with a
// known name. Two kinds:
//
//   - The Lenovo clock's STK3311 (the stk3310 IIO driver). It sits behind
//     the tinted front window, so readings are heavily attenuated and
//     uncalibrated (no /factory/als_calibration.txt on this unit). Measured
//     at a 0.379 s integration time and scale 0.1: dark 0, cozy lamp light
//     6-7, all room lights on ~270, phone flashlight thousands. Its IR
//     channel is the proximity sensor (Proximity).
//   - The Echo Dot 2's tsl2584tsv (I²C 0x29) or tsl2540 (0x39) (techo5-dot
//     docs/hardware.md, MIT): its raw visible channel (ch0, visible+IR) is
//     the light level; the driver's lux (illuminance0_input) is the fallback
//     where the channel file is missing. Nothing is written to the sensor.
//     Why not the lux: Dot #1 (2026-12-05) read 213 lux in a lit room but 0 in
//     dim morning daylight (the driver's lux formula, ch0*a - ch1*b, clips
//     at 0 in low light), while ch0 read 185 (lit) and stays above 0 in dim
//     light. The scale (step, full below) is an estimate until the dark, dim
//     and lit readings are compared with the room.
//   - The Echo Dot 3's tsl2572 (IIO, read off its unit 2026-12-12): the same
//     kind of files (its lux in in_illuminance0_input, its raw visible
//     channel in in_intensity0_raw), read the same way and on the Dot 2's
//     scale: the channel first. Nothing is written to it either (its gain
//     and power state are the driver's).
type AmbientLight struct {
	dir  string  // the iio:deviceN directory
	file string  // the file Raw reads
	name string  // the IIO device's name
	full float64 // the raw value LightLevel takes for a fully lit room
	step float64 // the raw change that is one step of the log scale at the dark end
	prox bool    // has the proximity channel
}

// The IIO device names and files.
const (
	stkName = "stk3310" // the Lenovo clock's STK3311

	// IntegrationTime is long enough to separate "dark" from "dim lamp".
	IntegrationTime = "0.378880"
	stkScale        = "0.1" // most sensitive gain
)

// tslNames: the Echo Dots' light sensors, by IIO device name: the Dot 2's
// two and the Dot 3's tsl2572.
var tslNames = map[string]bool{"tsl2584tsv": true, "tsl2540": true, "tsl2572": true}

// tslFiles: the tsl sensors' illuminance file (the driver's lux), as the
// drivers name it (the Dot's staging tsl2x7x driver: iio:device0/
// illuminance0_input, seen on Dot #1), then the other IIO spellings.
var tslFiles = []string{"illuminance0_input", "in_illuminance0_input", "in_illuminance_input", "in_illuminance_raw"}

// tslRawFiles: the tsl sensors' raw visible channel (ch0: visible + IR), as
// Dot #1's driver names it (channel_1_raw; channel_2_raw is the IR channel),
// then the upstream IIO spellings of such a channel. in_intensity0_raw is
// how the Echo Dot 3's tsl2572 names it (after the Dot 2's names: a Dot 2
// sensor that offers both keeps its own).
var tslRawFiles = []string{"channel_1_raw", "intensity_channel_1_raw", "in_intensity_channel_1_raw", "in_intensity0_raw"}

// iioDevices is where the IIO devices are; a variable for the tests.
var iioDevices = "/sys/bus/iio/devices"

// OpenAmbientLight finds the sensor and, on the clock, sets its integration
// time and gain.
func OpenAmbientLight() (*AmbientLight, error) { return openAmbientLight(iioDevices) }

func openAmbientLight(root string) (*AmbientLight, error) {
	devs, _ := filepath.Glob(filepath.Join(root, "iio:device*"))
	for _, d := range devs {
		name, _ := os.ReadFile(filepath.Join(d, "name"))
		n := strings.TrimSpace(string(name))
		switch {
		case n == stkName:
			a := &AmbientLight{dir: d, name: n, file: "in_illuminance_raw", full: lightFull, step: 1, prox: true}
			// most sensitive gain, longer integration (ignore errors: keep defaults)
			os.WriteFile(filepath.Join(d, "in_illuminance_scale"), []byte(stkScale), 0)
			os.WriteFile(filepath.Join(d, "in_illuminance_integration_time"), []byte(IntegrationTime), 0)
			return a, nil
		case tslNames[n]:
			a := &AmbientLight{dir: d, name: n, full: lightFull, step: 1}
			for _, f := range tslRawFiles {
				if _, err := os.Stat(filepath.Join(d, f)); err == nil {
					a.file, a.step = f, tslStep
					return a, nil
				}
			}
			for _, f := range tslFiles {
				if _, err := os.Stat(filepath.Join(d, f)); err == nil {
					a.file = f // the driver's lux: the clock's scale, about a count per lux
					return a, nil
				}
			}
			return nil, fmt.Errorf("%s light sensor at %s has neither its visible channel (looked for %s) nor an illuminance file (%s)",
				n, d, strings.Join(tslRawFiles, ", "), strings.Join(tslFiles, ", "))
		}
	}
	return nil, errors.New("no light sensor found (stk3310, tsl2584tsv, tsl2540 or tsl2572)")
}

// Name is the IIO device's name ("stk3310", "tsl2584tsv", "tsl2540", "tsl2572").
func (a *AmbientLight) Name() string { return a.name }

// Describe names the sensor's device and file for the log: the Dot's; "" for
// the clock's, whose log never said which sensor it found.
func (a *AmbientLight) Describe() string {
	if a.name == stkName || a.name == "" {
		return ""
	}
	return a.name + " at " + a.dir + " (" + a.file + ")"
}

// Note says what the Dot's number means (the scale is uncalibrated): "" for
// the clock's sensor, which is not logged.
func (a *AmbientLight) Note() string {
	if a.name == stkName || a.name == "" {
		return ""
	}
	if a.step == tslStep {
		return fmt.Sprintf("uncalibrated: the visible channel's counts (ch0) on the clock's log scale, %v counts a step at the dark end and a fully lit room at %v: 1-5 read 1-5 %%, 185 (a lit room) %v %%",
			tslStep, lightFull, math.Round(a.LightLevel(185)*100))
	}
	return "uncalibrated: the driver's lux, read as the clock's STK3311 is, a fully lit room at " + strconv.Itoa(lightFull)
}

func (a *AmbientLight) readInt(f string) (int, error) {
	b, err := os.ReadFile(filepath.Join(a.dir, f))
	if err != nil {
		return 0, err
	}
	return strconv.Atoi(strings.TrimSpace(string(b)))
}

// Raw is the sensor's count: the illuminance count on the clock (0..65535),
// the visible channel's counts on the Dot (else its lux, the fallback file).
func (a *AmbientLight) Raw() (int, error) { return a.readInt(a.file) }

// Proximity is the IR proximity count (~5 nothing, ~300+ hand in front): the
// STK3311's. A sensor without the channel (the Dot's) answers an error, so
// nothing is taken for a reading.
func (a *AmbientLight) Proximity() (int, error) {
	if !a.prox {
		return 0, errors.New("no proximity channel on " + a.name)
	}
	return a.readInt("in_proximity_raw")
}

// lightFull: the raw value that counts as a fully lit room, at the end of
// LightLevel's log scale (the clock: the STK reads ~270 with all lights on;
// the Dot: ch0 read 185 in a lit room, so this is a brighter room than that).
const lightFull = 300

// tslStep: the Echo Dot 2's counts per step of the log scale at the dark
// end. The clock's STK reads 0 in the dark, so there every count is a step
// (1). The Dot's ch0 stays above 0 in dim light and its few counts should
// read as a few percent (darkness with hysteresis, night.go): with 50, ch0
// 1-5 reads 1-5 %, 20 reads 17 %, 185 (a lit room) 80 % and 300 and above
// 100 %. An estimate: the dark, dim and lit readings on Dot #1 decide.
const tslStep = 50

// LightLevel maps a raw count to 0..1 on a log scale: 0 dark, ~0.34 dim lamp,
// 1.0 at a fully lit room (~300) and above.
func LightLevel(raw float64) float64 { return lightLevel(raw, lightFull, 1) }

// LightLevel is the same on this sensor's scale (the clock's, or the Dot's).
func (a *AmbientLight) LightLevel(raw float64) float64 { return lightLevel(raw, a.full, a.step) }

// lightLevel: log(1 + raw/step) / log(1 + full/step). The step is the count
// change that is one unit of the log at the dark end; 1 is the clock's curve
// (log(1 + raw) / log(1 + full), as before), and what a sensor without one
// (the zero value) gets.
func lightLevel(raw, full, step float64) float64 {
	if raw <= 0 {
		return 0
	}
	if step <= 0 {
		step = 1
	}
	return min(1, math.Log1p(raw/step)/math.Log1p(full/step))
}
