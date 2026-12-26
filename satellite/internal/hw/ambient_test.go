package hw

import (
	"maps"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// iio is a fake /sys/bus/iio/devices with the given devices (name -> files).
func iio(t *testing.T, devices map[string]map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, files := range devices {
		d := filepath.Join(root, "iio:device"+strings.TrimPrefix(name, "dev"))
		for f, content := range files {
			if f == "name" {
				content += "\n"
			}
			if err := os.MkdirAll(filepath.Dir(filepath.Join(d, f)), 0o755); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(d, f), []byte(content), 0o644); err != nil {
				t.Fatal(err)
			}
		}
	}
	return root
}

// The clock's STK3311: found by name, gain and integration time written, the
// raw count and the proximity channel read. As before the Dot existed.
func TestAmbientLightSTK(t *testing.T) {
	root := iio(t, map[string]map[string]string{
		"dev3": {"name": "something-else", "in_voltage0_raw": "1"},
		"dev0": {"name": "stk3310", "in_illuminance_raw": "270", "in_proximity_raw": "5\n",
			"in_illuminance_scale": "0.5", "in_illuminance_integration_time": "0.1"},
	})
	a, err := openAmbientLight(root)
	if err != nil {
		t.Fatal(err)
	}
	if a.Name() != "stk3310" || a.Describe() != "" {
		t.Errorf("the clock's sensor: name %q, describes itself as %q", a.Name(), a.Describe())
	}
	for f, want := range map[string]string{"in_illuminance_scale": "0.1", "in_illuminance_integration_time": IntegrationTime} {
		if b, _ := os.ReadFile(filepath.Join(root, "iio:device0", f)); string(b) != want {
			t.Errorf("%s = %q, want %q", f, b, want)
		}
	}
	if v, err := a.Raw(); err != nil || v != 270 {
		t.Errorf("raw %d, %v", v, err)
	}
	if p, err := a.Proximity(); err != nil || p != 5 {
		t.Errorf("proximity %d, %v", p, err)
	}
	if a.LightLevel(270) != LightLevel(270) || a.LightLevel(7) != LightLevel(7) {
		t.Error("the clock's scale is the package's")
	}
}

// The Echo Dot 2's sensors, by the names techo5 documents: the raw visible
// channel as Dot #1's driver names it (or another IIO spelling) is the light
// level, on its own step of the log scale (a lit room ~80 %, a few counts a
// few %); the driver's lux only where the channel file is missing (then the
// clock's scale, as before); nothing written to the device (the STK's gain
// and integration time do not exist there), and no proximity reading taken
// for real.
func TestAmbientLightDot(t *testing.T) {
	for name, channel := range map[string]string{"tsl2584tsv": "channel_1_raw", "tsl2540": "intensity_channel_1_raw",
		"tsl2540 ": "in_intensity_channel_1_raw"} {
		files := map[string]string{"name": name, channel: "185\n", "channel_2_raw": "25\n",
			"illuminance0_input": "213\n", "illuminance0_calibscale": "111"}
		root := iio(t, map[string]map[string]string{"dev2": files})
		a, err := openAmbientLight(root)
		if err != nil {
			t.Fatalf("%q: %v", name, err)
		}
		if a.Name() != strings.TrimSpace(name) || !strings.Contains(a.Describe(), a.Name()+" at ") || !strings.HasSuffix(a.Describe(), "("+channel+")") {
			t.Errorf("%q: name %q, description %q", name, a.Name(), a.Describe())
		}
		if v, err := a.Raw(); err != nil || v != 185 { // the channel, not the driver's 213 lux
			t.Errorf("%q: raw %d, %v, want 185", name, v, err)
		}
		pct := func(raw int) int { return int(math.Round(a.LightLevel(float64(raw)) * 100)) }
		if lit := pct(185); lit < 75 || lit > 85 {
			t.Errorf("%q: a lit room (185) reads %d %%", name, lit)
		}
		for raw, want := range map[int][2]int{1: {1, 2}, 5: {4, 6}, 20: {16, 18}} {
			if got := pct(raw); got < want[0] || got > want[1] {
				t.Errorf("%q: %d counts read %d %%, want %d-%d", name, raw, got, want[0], want[1])
			}
		}
		if pct(0) != 0 || pct(300) != 100 || pct(5000) != 100 || !(pct(5) < pct(50) && pct(50) < pct(185)) {
			t.Errorf("%q: the scale: 0 -> %d, 300 -> %d, 5000 -> %d, 50 -> %d", name, pct(0), pct(300), pct(5000), pct(50))
		}
		if n := a.Note(); !strings.Contains(n, "visible channel") || !strings.Contains(n, "80 %") {
			t.Errorf("%q: note %q", name, n)
		}
		if _, err := a.Proximity(); err == nil || !strings.Contains(err.Error(), "no proximity channel") {
			t.Errorf("%q: proximity %v, want the error of a sensor without the channel", name, err)
		}
		if b, err := os.ReadFile(filepath.Join(root, "iio:device2", "illuminance0_calibscale")); err != nil || string(b) != "111" {
			t.Errorf("%q: the sensor's gain was touched (%q, %v)", name, b, err)
		}
		ents, _ := os.ReadDir(filepath.Join(root, "iio:device2"))
		if len(ents) != len(files) {
			t.Errorf("%q: %d files in the device's directory, want the %d it came with", name, len(ents), len(files))
		}
	}
	for name, file := range map[string]string{"tsl2584tsv": "illuminance0_input", "tsl2540": "in_illuminance0_input",
		"tsl2540 ": "in_illuminance_input", "tsl2584tsv  ": "in_illuminance_raw"} {
		root := iio(t, map[string]map[string]string{
			"dev2": {"name": strings.TrimSpace(name), file: "361\n", "in_illuminance0_calibscale": "1"},
		})
		a, err := openAmbientLight(root)
		if err != nil {
			t.Fatalf("%q without its channel file: %v", name, err)
		}
		if !strings.HasSuffix(a.Describe(), "("+file+")") {
			t.Errorf("%q: fell back to %q", name, a.Describe())
		}
		if v, err := a.Raw(); err != nil || v != 361 {
			t.Errorf("%q: raw %d, %v", name, v, err)
		}
		if a.LightLevel(361) != 1 || a.LightLevel(0) != 0 || a.LightLevel(7) != LightLevel(7) || a.LightLevel(185) != LightLevel(185) {
			t.Errorf("%q: the lux fallback must use the clock's scale", name)
		}
		if n := a.Note(); !strings.Contains(n, "lux") {
			t.Errorf("%q: note %q", name, n)
		}
		if b, err := os.ReadFile(filepath.Join(root, "iio:device2", "in_illuminance0_calibscale")); err != nil || string(b) != "1" {
			t.Errorf("%q: the sensor's gain was touched (%q, %v)", name, b, err)
		}
	}
}

// The Echo Dot 3's tsl2572, with the files read off its unit: found by name,
// its raw visible channel (in_intensity0_raw) is the light level, ahead of
// its lux file, on the Dot 2's scale; nothing in its directory is written
// (its gain and power state are the driver's). Without the channel it falls
// back to its lux like any tsl. The Dot 2's sensors keep their own names
// first: one that also offers in_intensity0_raw still reads its own channel.
func TestAmbientLightDonut(t *testing.T) {
	files := map[string]string{"name": "tsl2572", "in_illuminance0_input": "0.000000\n", "in_intensity0_raw": "185\n",
		"ch0_data": "185\n", "ch1_data": "25\n", "als_auto_gain_enable": "1\n", "power_state": "on\n"}
	root := iio(t, map[string]map[string]string{"dev0": files})
	dir := filepath.Join(root, "iio:device0")
	before := dirFiles(t, dir)
	a, err := openAmbientLight(root)
	if err != nil {
		t.Fatal(err)
	}
	if a.Name() != "tsl2572" || !strings.Contains(a.Describe(), "tsl2572 at ") || !strings.HasSuffix(a.Describe(), "(in_intensity0_raw)") {
		t.Errorf("name %q, description %q", a.Name(), a.Describe())
	}
	if v, err := a.Raw(); err != nil || v != 185 { // the channel, not the driver's lux
		t.Errorf("raw %d, %v, want 185", v, err)
	}
	pct := func(raw int) int { return int(math.Round(a.LightLevel(float64(raw)) * 100)) }
	if lit := pct(185); lit < 75 || lit > 85 {
		t.Errorf("a lit room (185) reads %d %%, want the Dot 2's 80", lit)
	}
	if pct(0) != 0 || pct(300) != 100 || pct(5000) != 100 {
		t.Errorf("the scale: 0 -> %d %%, 300 -> %d %%, 5000 -> %d %%", pct(0), pct(300), pct(5000))
	}
	if n := a.Note(); !strings.Contains(n, "visible channel") {
		t.Errorf("note %q", n)
	}
	if _, err := a.Proximity(); err == nil {
		t.Error("the tsl2572 answered a proximity reading: it has no such channel")
	}
	if after := dirFiles(t, dir); !maps.Equal(before, after) {
		t.Errorf("the sensor's files were touched: before %v, after %v", before, after)
	}

	// without its channel file: the lux, on the clock's scale
	root = iio(t, map[string]map[string]string{"dev0": {"name": "tsl2572", "in_illuminance0_input": "213\n"}})
	a, err = openAmbientLight(root)
	if err != nil {
		t.Fatalf("tsl2572 without its channel file: %v", err)
	}
	if !strings.HasSuffix(a.Describe(), "(in_illuminance0_input)") {
		t.Errorf("tsl2572 fell back to %q", a.Describe())
	}
	if v, err := a.Raw(); err != nil || v != 213 || a.LightLevel(213) != LightLevel(213) {
		t.Errorf("the lux fallback: raw %d, %v, 213 -> %v", v, err, a.LightLevel(213))
	}

	// the Dot 2's sensors: their own channel's name comes first
	for name, own := range map[string]string{"tsl2584tsv": "channel_1_raw", "tsl2540": "intensity_channel_1_raw", "tsl2540 ": "in_intensity_channel_1_raw"} {
		root := iio(t, map[string]map[string]string{"dev0": {"name": name, own: "100\n", "in_intensity0_raw": "999\n"}})
		a, err := openAmbientLight(root)
		if err != nil {
			t.Fatalf("%q: %v", name, err)
		}
		if v, err := a.Raw(); err != nil || v != 100 || !strings.HasSuffix(a.Describe(), "("+own+")") {
			t.Errorf("%q: reads %d (%v) from %q, want 100 from its own %s", name, v, err, a.Describe(), own)
		}
	}
}

// dirFiles is a directory's files and their contents.
func dirFiles(t *testing.T, dir string) map[string]string {
	t.Helper()
	out := map[string]string{}
	ents, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		b, err := os.ReadFile(filepath.Join(dir, e.Name()))
		if err != nil {
			t.Fatal(err)
		}
		out[e.Name()] = string(b)
	}
	return out
}

// Without a sensor of either device, or with one that has no file to read:
// an error naming what was looked for.
func TestAmbientLightNone(t *testing.T) {
	for name, devices := range map[string]map[string]map[string]string{
		"no IIO device":          {},
		"another sensor":         {"dev0": {"name": "bmp280", "in_pressure_input": "1000"}},
		"a tsl without its file": {"dev0": {"name": "tsl2540", "in_intensity_both_raw": "3"}},
	} {
		root := iio(t, devices)
		if a, err := openAmbientLight(root); err == nil || a != nil {
			t.Errorf("%s: %v, %v", name, a, err)
		} else if name == "a tsl without its file" && !strings.Contains(err.Error(), "in_illuminance0_input") {
			t.Errorf("%s: %v", name, err)
		}
	}
}
