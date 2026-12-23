package main

import (
	"errors"
	"fmt"
	"math"

	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/wake"
)

// Wake word sensitivity (voice.wake_sensitivity), like Voice PE's setting.
// The model manifests' cutoff (0.97 for okay_nabu and hey_jarvis) missed real
// attempts with a TV on (they peaked at 0.70 and 0.93), while noise never
// scored above 0.05. "slight" keeps the model's cutoff (a measured word in
// wakeWordThresholds has its own values).
var wakeSensitivity = map[string]float64{
	"slight":   1, // = the model's own cutoff
	"moderate": 0.90,
	"very":     0.80,
}

// wakeWordThresholds are the measured thresholds of the words Voice PE ships
// (home-assistant-voice.yaml, apply_wake_word_sensitivity), per model id.
// They are used as is, so they can be STRICTER than the manifest's cutoff:
// that is the point for Hey Mycroft, whose manifest says 0.95 while its own
// figure predicts ~0.3 false wakes an hour at 0.95 in a quiet bedroom
// (GitHub #7); Voice PE has 0.99 there. Every other model (okay_nabu,
// alexa, uploads, Home Assistant's custom words) keeps the generic rule in
// wakeThreshold, which is never stricter than the cutoff.
var wakeWordThresholds = map[string]map[string]float64{
	"hey_jarvis":  {"slight": 0.97, "moderate": 0.92, "very": 0.83},
	"hey_mycroft": {"slight": 0.99, "moderate": 0.95, "very": 0.93},
}

// wakeThresholdPlaying is one step easier than the sensitivity, for while the
// clock plays sound ("very" goes to 0.75). Measured 2026-10-31: at 50 % volume
// the speaker reaches the mics ~28 dB above the voice and the vendor AEC's
// suppressor dims the wake word too. A word of the table steps the same way:
// slight -> its moderate value, moderate -> its very value, very -> its very
// value minus 0.05.
func wakeThresholdPlaying(m wake.Model, sensitivity string) float64 {
	if t, ok := wakeWordThresholds[m.ID]; ok {
		switch sensitivity {
		case "moderate":
			return t["very"]
		case "very":
			return wakeFromSteps(wakeSteps(t["very"]) - wakePlayingSteps)
		}
		return t["moderate"]
	}
	switch sensitivity {
	case "very":
		return min(m.Cutoff, 0.75)
	case "moderate":
		return wakeThreshold(m, "very")
	}
	return wakeThreshold(m, "moderate")
}

// wakeThreshold is the built-in threshold of m at a sensitivity: a table
// word's own value (an unknown or empty sensitivity reads as "slight", its
// strictest), else min(the model's cutoff, the sensitivity's value).
func wakeThreshold(m wake.Model, sensitivity string) float64 {
	if t, ok := wakeWordThresholds[m.ID]; ok {
		if v, ok := t[sensitivity]; ok {
			return v
		}
		return t["slight"]
	}
	t, ok := wakeSensitivity[sensitivity]
	if !ok {
		t = 1
	}
	return min(m.Cutoff, t)
}

// Threshold arithmetic runs on the grid of a custom threshold (0.005; scores
// bunch near 1, Voice PE steps 1/255), in steps per 1.0 so it stays exact:
// 200 steps make 1.0, and dividing by 200 (not multiplying by 0.005) gives the
// float of the decimal literal.
const (
	wakeStepsPerUnit = 200
	wakePlayingSteps = 10   // 0.05: one step easier while the clock plays
	wakeFloorSteps   = 100  // 0.5: a playing threshold never goes below this
	wakeNoise        = 1e-6 // how far a saved value may sit off its grid point (float noise from the browser)
)

func wakeSteps(x float64) int { return int(math.Round(x * wakeStepsPerUnit)) }

func wakeFromSteps(n int) float64 { return float64(n) / wakeStepsPerUnit }

// wakeThresholdFor is the threshold the detector and the web UI go by for m:
// the word's custom threshold while Voice.WakeCustom is on and it has one
// (whatever the sensitivity: stricter or looser than the built-in value),
// else the built-in value for the sensitivity. Playing: one step easier; a
// custom one minus 0.05, never below 0.5. One function for main.go and the
// API, so the page's "needs" figure and the detector cannot disagree.
func wakeThresholdFor(m wake.Model, v config.Voice, playing bool) float64 {
	if v.WakeCustom {
		// a value outside the range comes from a hand-edited file (saves are
		// checked by wakeThresholdSettings); ignored, since 0 would wake on
		// every sound
		if c, ok := v.WakeThresholds[m.ID]; ok && c >= config.MinWakeThreshold && c <= config.MaxWakeThreshold {
			if !playing {
				return c
			}
			return wakeFromSteps(max(wakeFloorSteps, wakeSteps(c)-wakePlayingSteps))
		}
	}
	if playing {
		return wakeThresholdPlaying(m, v.WakeSensitivity)
	}
	return wakeThreshold(m, v.WakeSensitivity)
}

// wakeThresholdSettings checks the custom thresholds of a config being saved
// (like the stop word's StopCutoff): keys the model upload would take
// (modelID), values in MinWakeThreshold..MaxWakeThreshold on the 0.005 grid,
// at most MaxWakeThresholds of them. Float noise from the browser
// (0.9950000000000001) is rounded onto the grid and stored rounded; a value
// off the grid (0.907) is refused, so a typed number is never silently
// changed. The accepted values go into a new map: v may be the store's own
// Voice (a config posted back from Get()), which is never edited in place.
func wakeThresholdSettings(v *config.Voice) error {
	if len(v.WakeThresholds) > config.MaxWakeThresholds {
		return fmt.Errorf("at most %d custom wake word thresholds", config.MaxWakeThresholds)
	}
	clean := make(map[string]float64, len(v.WakeThresholds))
	for id, c := range v.WakeThresholds {
		switch {
		case id == "stop":
			return errors.New(`"stop" is the stop word's model; its threshold is the stop word setting`)
		case !modelID.MatchString(id):
			return fmt.Errorf("custom wake word threshold for %q: not a wake word model's name (a-z, 0-9 and _)", id)
		}
		n := wakeSteps(c)
		switch {
		case !(c >= config.MinWakeThreshold-wakeNoise && c <= config.MaxWakeThreshold+wakeNoise):
			return fmt.Errorf("custom wake word threshold for %q must be %g-%g", id, config.MinWakeThreshold, config.MaxWakeThreshold)
		case math.Abs(c-wakeFromSteps(n)) > wakeNoise:
			return fmt.Errorf("custom wake word threshold for %q must be a multiple of %g, like 0.90 (got %v)", id, config.WakeThresholdStep, c)
		}
		clean[id] = wakeFromSteps(n)
	}
	if len(clean) > 0 {
		v.WakeThresholds = clean
	}
	return nil
}

// nearMiss remembers how close a word came, so a missed "Okay Nabu" leaves a
// trace: a score that rose above the floor and fell back (below 40 % of the
// floor) without reaching the threshold. It also keeps the loudest mic level
// seen during the attempt.
type nearMiss struct {
	peak    float64
	levelDB float64
	active  bool
	levels  *wakeLevels // at the highest score of the attempt (note, wakelevels.go)
}

// wakeNearMissFloor: wake word scores above this count as an attempt.
const wakeNearMissFloor = 0.5

// stopNearMissFloor is relative to the stop threshold (default 0.3).
func stopNearMissFloor(threshold float64) float64 { return threshold / 2 }

// track updates the state with the latest score and mic level. It returns
// ok=true with the peak score and loudest level when a near miss has ended.
func (n *nearMiss) track(score, floor, levelDB float64) (peak, level float64, ok bool) {
	if score >= floor*0.4 {
		if !n.active {
			n.active, n.peak, n.levelDB = true, 0, -100
		}
		n.peak = max(n.peak, score)
		n.levelDB = max(n.levelDB, levelDB)
		return 0, 0, false
	}
	if n.active {
		n.active = false
		if n.peak >= floor {
			return n.peak, n.levelDB, true
		}
	}
	return 0, 0, false
}

// level is the loudest mic level of the current attempt (for detections).
func (n *nearMiss) level(now float64) float64 {
	if n.active {
		return max(n.levelDB, now)
	}
	return now
}

func (n *nearMiss) reset() { n.active, n.peak = false, 0 }

func round2(x float64) float64 { return float64(int(x*100+0.5)) / 100 }
