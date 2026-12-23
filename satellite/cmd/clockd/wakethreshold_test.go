package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"reflect"
	"strings"
	"testing"

	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/wake"
)

var allSensitivities = []string{"slight", "moderate", "very", "", "bogus"}

// oldThreshold is the rule before the per-word table (wakesens.go as shipped
// in 1.8.0): min(the model's cutoff, the sensitivity's value), playing one
// step easier. Every model outside the table must keep giving exactly these
// numbers.
func oldThreshold(cutoff float64, sens string, playing bool) float64 {
	t := func(s string) float64 {
		var v float64 = 1
		switch s {
		case "moderate":
			v = 0.90
		case "very":
			v = 0.80
		}
		return min(cutoff, v)
	}
	switch {
	case !playing:
		return t(sens)
	case sens == "very":
		return min(cutoff, 0.75)
	case sens == "moderate":
		return t("very")
	default:
		return t("moderate")
	}
}

// builtin is today's rule through the new functions (no override).
func builtin(m wake.Model, sens string, playing bool) float64 {
	if playing {
		return wakeThresholdPlaying(m, sens)
	}
	return wakeThreshold(m, sens)
}

// TestWakeWordTable: the Voice PE values, per word and sensitivity, not
// playing and playing (one step easier), and used as is: the table is
// stricter than Hey Mycroft's manifest cutoff (0.95) and looser than a lower
// one, never min()'ed with it.
func TestWakeWordTable(t *testing.T) {
	want := map[string]map[string][2]float64{ // id -> sensitivity -> [not playing, playing]
		"hey_jarvis":  {"slight": {0.97, 0.92}, "moderate": {0.92, 0.83}, "very": {0.83, 0.78}, "": {0.97, 0.92}, "bogus": {0.97, 0.92}},
		"hey_mycroft": {"slight": {0.99, 0.95}, "moderate": {0.95, 0.93}, "very": {0.93, 0.88}, "": {0.99, 0.95}, "bogus": {0.99, 0.95}},
	}
	cutoffs := map[string]float64{"hey_jarvis": 0.97, "hey_mycroft": 0.95}
	for id, per := range want {
		m := wake.Model{ID: id, Cutoff: cutoffs[id]}
		for sens, w := range per {
			if got := wakeThreshold(m, sens); got != w[0] {
				t.Errorf("%s %q: %v, want %v", id, sens, got, w[0])
			}
			if got := wakeThresholdPlaying(m, sens); got != w[1] {
				t.Errorf("%s %q playing: %v, want %v", id, sens, got, w[1])
			}
			if wakeThresholdPlaying(m, sens) >= wakeThreshold(m, sens) {
				t.Errorf("%s %q: not easier while playing", id, sens)
			}
		}
		for _, sens := range allSensitivities {
			for _, playing := range []bool{false, true} {
				if got := wakeThresholdFor(m, config.Voice{WakeSensitivity: sens}, playing); got != want[id][sens][boolStep(playing)] {
					t.Errorf("wakeThresholdFor %s %q playing=%v: %v, want %v", id, sens, playing, got, want[id][sens][boolStep(playing)])
				}
			}
		}
	}
	// as is: stricter than the manifest (Mycroft's says 0.95) ...
	if got := wakeThreshold(wake.Model{ID: "hey_mycroft", Cutoff: 0.95}, "slight"); got != 0.99 {
		t.Errorf("mycroft slight: %v, want 0.99 (stricter than the cutoff)", got)
	}
	// ... and no min() with a lower cutoff either
	for _, sens := range allSensitivities {
		m := wake.Model{ID: "hey_jarvis", Cutoff: 0.5}
		if got := wakeThreshold(m, sens); got != want["hey_jarvis"][sens][0] {
			t.Errorf("a hey_jarvis with cutoff 0.5, %q: %v, want the table's %v", sens, got, want["hey_jarvis"][sens][0])
		}
		if got := wakeThresholdPlaying(m, sens); got != want["hey_jarvis"][sens][1] {
			t.Errorf("a hey_jarvis with cutoff 0.5, %q playing: %v, want %v", sens, got, want["hey_jarvis"][sens][1])
		}
	}
}

func boolStep(b bool) int {
	if b {
		return 1
	}
	return 0
}

// TestWakeOtherModelsUnchanged: okay_nabu, the other shipped words, an
// unknown id and uploads keep today's numbers, exactly.
func TestWakeOtherModelsUnchanged(t *testing.T) {
	for _, m := range []wake.Model{
		{ID: "okay_nabu", Cutoff: 0.97}, {ID: "hey_home_assistant", Cutoff: 0.97}, {ID: "okay_computer", Cutoff: 0.97},
		{ID: "alexa", Cutoff: 0.9}, {ID: "uploaded_word", Cutoff: 0.6}, {ID: "x", Cutoff: 1}, {ID: "hey_jarvis_x", Cutoff: 0.97},
	} {
		for _, sens := range allSensitivities {
			for _, playing := range []bool{false, true} {
				want := oldThreshold(m.Cutoff, sens, playing)
				if got := builtin(m, sens, playing); got != want {
					t.Errorf("%s %q playing=%v: %v, want the old %v", m.ID, sens, playing, got, want)
				}
				if got := wakeThresholdFor(m, config.Voice{WakeSensitivity: sens}, playing); got != want {
					t.Errorf("wakeThresholdFor %s %q playing=%v: %v, want the old %v", m.ID, sens, playing, got, want)
				}
			}
		}
	}
}

// TestWakeCustom: the override, on and off.
func TestWakeCustom(t *testing.T) {
	jarvis := wake.Model{ID: "hey_jarvis", Cutoff: 0.97}
	nabu := wake.Model{ID: "okay_nabu", Cutoff: 0.97}

	// off: the values are kept but unused
	v := config.Voice{WakeSensitivity: "slight", WakeThresholds: map[string]float64{"hey_jarvis": 0.5, "okay_nabu": 0.99}}
	for _, sens := range allSensitivities {
		for _, playing := range []bool{false, true} {
			v.WakeSensitivity = sens
			for _, m := range []wake.Model{jarvis, nabu} {
				if want, got := builtin(m, sens, playing), wakeThresholdFor(m, v, playing); got != want {
					t.Errorf("off, %s %q playing=%v: %v, want the built-in %v", m.ID, sens, playing, got, want)
				}
			}
		}
	}

	// on: the value replaces the sensitivity's, whatever the sensitivity,
	// stricter than the cutoff and the table (0.99) ...
	v = config.Voice{WakeCustom: true, WakeThresholds: map[string]float64{"hey_jarvis": 0.99}}
	for _, sens := range []string{"slight", "moderate", "very"} {
		v.WakeSensitivity = sens
		if got := wakeThresholdFor(jarvis, v, false); got != 0.99 {
			t.Errorf("custom 0.99, %q: %v", sens, got)
		}
		if got := wakeThresholdFor(jarvis, v, true); got != 0.94 {
			t.Errorf("custom 0.99, %q playing: %v, want 0.94", sens, got)
		}
		// ... while a word without an entry keeps its built-in value
		if want, got := builtin(nabu, sens, false), wakeThresholdFor(nabu, v, false); got != want {
			t.Errorf("a word without an entry, %q: %v, want %v", sens, got, want)
		}
	}
	// ... or looser than the cutoff (0.6 < 0.97, which the old rule allowed only
	// down to the cutoff)
	v = config.Voice{WakeCustom: true, WakeSensitivity: "very", WakeThresholds: map[string]float64{"hey_jarvis": 0.6}}
	if got := wakeThresholdFor(jarvis, v, false); got != 0.6 {
		t.Errorf("custom 0.6: %v", got)
	}
	if got := wakeThresholdFor(jarvis, v, true); got != 0.55 {
		t.Errorf("custom 0.6 playing: %v, want 0.55", got)
	}
	// the ends of the range
	for _, tc := range []struct{ c, playing float64 }{
		{0.5, 0.5}, {0.52, 0.5}, {0.55, 0.5}, {0.56, 0.51}, {0.925, 0.875}, {0.995, 0.945}, {0.9, 0.85},
	} {
		v = config.Voice{WakeCustom: true, WakeThresholds: map[string]float64{"hey_jarvis": tc.c}}
		if got := wakeThresholdFor(jarvis, v, false); got != tc.c {
			t.Errorf("custom %v: %v", tc.c, got)
		}
		if got := wakeThresholdFor(jarvis, v, true); got != tc.playing {
			t.Errorf("custom %v playing: %v, want %v", tc.c, got, tc.playing)
		}
		if wakeThresholdFor(jarvis, v, true) > wakeThresholdFor(jarvis, v, false) {
			t.Errorf("custom %v: harder while playing", tc.c)
		}
	}

	// an entry for an id that is not installed is never consulted
	v = config.Voice{WakeCustom: true, WakeSensitivity: "moderate", WakeThresholds: map[string]float64{"not_installed": 0.5}}
	for _, m := range []wake.Model{jarvis, nabu} {
		if want, got := builtin(m, "moderate", false), wakeThresholdFor(m, v, false); got != want {
			t.Errorf("an entry for another id, %s: %v, want %v", m.ID, got, want)
		}
	}
	// a value outside the range (a hand-edited file) is ignored, not used
	for _, c := range []float64{0, 0.3, 0.499, 0.996, 1.0, -1} {
		v = config.Voice{WakeCustom: true, WakeSensitivity: "slight", WakeThresholds: map[string]float64{"hey_jarvis": c}}
		if got := wakeThresholdFor(jarvis, v, false); got != 0.97 {
			t.Errorf("out-of-range %v was used: %v", c, got)
		}
	}
	// no map at all
	v = config.Voice{WakeCustom: true, WakeSensitivity: "slight"}
	if got := wakeThresholdFor(jarvis, v, false); got != 0.97 {
		t.Errorf("no map: %v", got)
	}
}

// TestWakeThresholdSettings: what a config save refuses and accepts.
func TestWakeThresholdSettings(t *testing.T) {
	many := map[string]float64{}
	for i := 0; i < config.MaxWakeThresholds+1; i++ {
		many[fmt.Sprintf("word_%02d", i)] = 0.9
	}
	for _, tc := range []struct {
		name    string
		m       map[string]float64
		wantErr string
	}{
		{"0.49", map[string]float64{"okay_nabu": 0.49}, `custom wake word threshold for "okay_nabu" must be 0.5-0.995`},
		{"0.996", map[string]float64{"okay_nabu": 0.996}, "must be 0.5-0.995"},
		{"off the grid", map[string]float64{"okay_nabu": 0.907}, "must be a multiple of 0.005"},
		{"bad id", map[string]float64{"Bad Name": 0.9}, "not a wake word model's name"},
		{"uppercase id", map[string]float64{"Hey_Jarvis": 0.9}, "not a wake word model's name"},
		{"path id", map[string]float64{"../x": 0.9}, "not a wake word model's name"},
		{"empty id", map[string]float64{"": 0.9}, "not a wake word model's name"},
		{"stop", map[string]float64{"stop": 0.9}, "stop word"},
		{"33 entries", many, "at most 32 custom wake word thresholds"},
		{"zero", map[string]float64{"okay_nabu": 0}, "must be 0.5-0.995"},
		{"negative", map[string]float64{"okay_nabu": -0.9}, "must be 0.5-0.995"},
		{"nan", map[string]float64{"okay_nabu": math.NaN()}, "must be 0.5-0.995"},
	} {
		v := config.Voice{WakeCustom: true, WakeThresholds: tc.m}
		err := wakeThresholdSettings(&v)
		if err == nil || !strings.Contains(err.Error(), tc.wantErr) {
			t.Errorf("%s: %v, want %q", tc.name, err, tc.wantErr)
		}
	}

	// accepted: 0.9, both ends of the range, float noise rounded onto the grid,
	// and the most entries; stored rounded
	for _, tc := range []struct{ in, want float64 }{
		{0.9, 0.9}, {0.5, 0.5}, {0.995, 0.995}, {0.9950000000000001, 0.995}, {0.9000000001, 0.9},
		{0.4999999999, 0.5}, {0.55500000000001, 0.555}, {0.505, 0.505},
	} {
		v := config.Voice{WakeThresholds: map[string]float64{"okay_nabu": tc.in}}
		if err := wakeThresholdSettings(&v); err != nil {
			t.Errorf("%v: %v", tc.in, err)
			continue
		}
		if got := v.WakeThresholds["okay_nabu"]; got != tc.want {
			t.Errorf("%v stored as %v, want %v", tc.in, got, tc.want)
		}
	}
	exactly := map[string]float64{}
	for i := 0; i < config.MaxWakeThresholds; i++ {
		exactly[fmt.Sprintf("word_%02d", i)] = 0.9
	}
	v := config.Voice{WakeThresholds: exactly}
	if err := wakeThresholdSettings(&v); err != nil {
		t.Errorf("32 entries: %v", err)
	}
	if len(v.WakeThresholds) != config.MaxWakeThresholds {
		t.Errorf("%d entries kept", len(v.WakeThresholds))
	}

	// the given map is never edited (it may be the store's own, from a config
	// posted back after Get()); the values land in a new one
	in := map[string]float64{"okay_nabu": 0.9000000001}
	v = config.Voice{WakeThresholds: in}
	if err := wakeThresholdSettings(&v); err != nil {
		t.Fatal(err)
	}
	if in["okay_nabu"] != 0.9000000001 {
		t.Errorf("the input map was edited: %v", in)
	}
	if len(v.WakeThresholds) != 1 || v.WakeThresholds["okay_nabu"] != 0.9 {
		t.Errorf("stored %v", v.WakeThresholds)
	}
	// nothing set stays nothing (nil stays nil, an empty map stays empty)
	v = config.Voice{}
	if err := wakeThresholdSettings(&v); err != nil || v.WakeThresholds != nil {
		t.Errorf("nil: %v %v", v.WakeThresholds, err)
	}
	v = config.Voice{WakeThresholds: map[string]float64{}}
	if err := wakeThresholdSettings(&v); err != nil || v.WakeThresholds == nil || len(v.WakeThresholds) != 0 {
		t.Errorf("empty: %v %v", v.WakeThresholds, err)
	}
	// the settings are checked while the switch is off too (they are kept for
	// when it goes on)
	v = config.Voice{WakeCustom: false, WakeThresholds: map[string]float64{"okay_nabu": 0.49}}
	if err := wakeThresholdSettings(&v); err == nil {
		t.Error("0.49 accepted while the switch is off")
	}
}

// TestWakeThresholdJSON: the config file and API carry the two fields under
// their names.
func TestWakeThresholdJSON(t *testing.T) {
	b, err := json.Marshal(config.Voice{WakeCustom: true, WakeThresholds: map[string]float64{"okay_nabu": 0.9}})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"wake_custom":true`, `"wake_thresholds":{"okay_nabu":0.9}`, `"wake_sensitivity":""`} {
		if !strings.Contains(string(b), want) {
			t.Errorf("json %s lacks %s", b, want)
		}
	}
	var back config.Voice
	if err := json.Unmarshal(b, &back); err != nil || !back.WakeCustom || back.WakeThresholds["okay_nabu"] != 0.9 {
		t.Errorf("round trip: %+v %v", back, err)
	}
	// unset: off, and no map (null in the file)
	b, _ = json.Marshal(config.Voice{})
	if string(b) == "" || !strings.Contains(string(b), `"wake_custom":false`) || !strings.Contains(string(b), `"wake_thresholds":null`) {
		t.Errorf("defaults: %s", b)
	}
}

// TestWakeThresholdsApplyConfig: the save path refuses and keeps out a bad
// value, stores a good one rounded, and the stored config saves again.
func TestWakeThresholdsApplyConfig(t *testing.T) {
	r := newProfileRig(t)
	c := r.d.cfg.Get()
	c.Voice.WakeCustom = true
	c.Voice.WakeThresholds = map[string]float64{"okay_nabu": 0.49}
	err := r.b.ApplyConfig(c)
	if err == nil || !strings.Contains(err.Error(), "custom wake word threshold") {
		t.Fatalf("0.49: %v", err)
	}
	if got := r.d.cfg.Get().Voice; got.WakeCustom || got.WakeThresholds != nil {
		t.Fatalf("a refused save changed the config: custom=%v %v", got.WakeCustom, got.WakeThresholds)
	}
	c.Voice.WakeThresholds = map[string]float64{"okay_nabu": 0.9000000001, "hey_jarvis": 0.99}
	if err := r.b.ApplyConfig(c); err != nil {
		t.Fatal(err)
	}
	got := r.d.cfg.Get().Voice
	if !got.WakeCustom || len(got.WakeThresholds) != 2 || got.WakeThresholds["okay_nabu"] != 0.9 || got.WakeThresholds["hey_jarvis"] != 0.99 {
		t.Fatalf("saved: custom=%v %v", got.WakeCustom, got.WakeThresholds)
	}
	data, err := os.ReadFile(r.d.cfg.Path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(data, []byte(`"wake_custom": true`)) || !bytes.Contains(data, []byte(`"wake_thresholds"`)) || !bytes.Contains(data, []byte(`"okay_nabu": 0.9`)) {
		t.Errorf("file:\n%s", data)
	}
	// the saved config passes the next save (a posted-back Get(): the store's
	// own map), unchanged
	before := string(data)
	if err := r.b.ApplyConfig(r.d.cfg.Get()); err != nil {
		t.Fatalf("the accepted config is refused on the next save: %v", err)
	}
	if after, _ := os.ReadFile(r.d.cfg.Path); string(after) != before {
		t.Errorf("the second save changed the file:\n%s\n%s", before, after)
	}
}

// TestWakeThresholdsAPI: the fields the web UI builds against.
func TestWakeThresholdsAPI(t *testing.T) {
	r := newProfileRig(t)
	// the table words next to the rig's okay_nabu (the listing needs no files)
	r.d.modelsMu.Lock()
	r.d.allModels = append(r.d.allModels,
		wake.Model{ID: "hey_jarvis", Phrase: "Hey Jarvis", Cutoff: 0.97},
		wake.Model{ID: "hey_mycroft", Phrase: "Hey Mycroft", Cutoff: 0.95})
	r.d.modelsMu.Unlock()
	builtinPerSens := map[string]map[string]float64{
		"Okay Nabu":   {"slight": 0.97, "moderate": 0.90, "very": 0.80},
		"Hey Jarvis":  {"slight": 0.97, "moderate": 0.92, "very": 0.83},
		"Hey Mycroft": {"slight": 0.99, "moderate": 0.95, "very": 0.93},
	}

	h := r.b.WakeHistory()
	if th, ok := h["thresholds"].(map[string]map[string]float64); !ok || !reflect.DeepEqual(th, builtinPerSens) {
		t.Errorf("thresholds: %v", h["thresholds"])
	}
	if h["custom"] != false {
		t.Errorf("custom: %v", h["custom"])
	}
	if eff, ok := h["effective"].(map[string]float64); !ok || !reflect.DeepEqual(eff, map[string]float64{"Okay Nabu": 0.97, "Hey Jarvis": 0.97, "Hey Mycroft": 0.99}) {
		t.Errorf("effective: %v", h["effective"])
	}
	if _, ok := h["stop_threshold"]; !ok {
		t.Error("stop_threshold gone")
	}
	models := r.b.WakeModels()
	byID := map[string]map[string]any{}
	for _, m := range models["models"].([]map[string]any) {
		byID[m["id"].(string)] = m
	}
	for id, want := range map[string][2]float64{"okay_nabu": {0.97, 0.97}, "hey_jarvis": {0.97, 0.97}, "hey_mycroft": {0.99, 0.99}} {
		m := byID[id]
		if m == nil || m["threshold"] != want[0] || m["default_threshold"] != want[1] || m["cutoff"] == nil {
			t.Errorf("%s: %+v, want threshold %v default %v", id, m, want[0], want[1])
		}
	}

	// custom on: Mycroft 0.5 (looser), Nabu 0.995 (stricter than its cutoff),
	// Jarvis without one, an entry for a word that is not installed
	c := r.d.cfg.Get()
	c.Voice.WakeCustom = true
	c.Voice.WakeThresholds = map[string]float64{"hey_mycroft": 0.5, "okay_nabu": 0.995, "not_installed": 0.6}
	if err := r.b.ApplyConfig(c); err != nil {
		t.Fatal(err)
	}
	h = r.b.WakeHistory()
	if th, ok := h["thresholds"].(map[string]map[string]float64); !ok || !reflect.DeepEqual(th, builtinPerSens) {
		t.Errorf("thresholds with the override on (the built-in ones): %v", h["thresholds"])
	}
	if h["custom"] != true {
		t.Errorf("custom: %v", h["custom"])
	}
	if eff, ok := h["effective"].(map[string]float64); !ok || !reflect.DeepEqual(eff, map[string]float64{"Okay Nabu": 0.995, "Hey Jarvis": 0.97, "Hey Mycroft": 0.5}) {
		t.Errorf("effective: %v", h["effective"])
	}
	byID = map[string]map[string]any{}
	for _, m := range r.b.WakeModels()["models"].([]map[string]any) {
		byID[m["id"].(string)] = m
	}
	for id, want := range map[string][2]float64{"okay_nabu": {0.995, 0.97}, "hey_jarvis": {0.97, 0.97}, "hey_mycroft": {0.5, 0.99}} {
		m := byID[id]
		if m == nil || m["threshold"] != want[0] || m["default_threshold"] != want[1] {
			t.Errorf("%s: threshold %v default %v, want %v %v", id, m["threshold"], m["default_threshold"], want[0], want[1])
		}
	}
	if len(byID) != 3 {
		t.Errorf("%d models listed: an entry must not add a word", len(byID))
	}
}
