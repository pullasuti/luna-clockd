package tui

import (
	"reflect"
	"strings"
	"testing"
)

// A restore takes the backup's known settings in their own types, skips
// wake words not installed here and lists what changes.
func TestRestorePlan(t *testing.T) {
	cur := map[string]any{"display.eyes": true, "voice.snooze_minutes": 10.0, "weather_entity": "weather.home", "wake_words": []any{"okay_nabu"}, "sendspin.enabled": false}
	b := map[string]any{"display.eyes": false, "voice.snooze_minutes": "5", "weather_entity": "weather.home", "wake_words": []any{"hey_luna", "okay_nabu"}, "unknown.key": 1.0, "sendspin.enabled": true}
	r := restorePlan(cur, b, []WakeModel{{ID: "okay_nabu"}}, map[string]any{"saved": "2026-11-30T10:00:00Z", "version": "1.7.5"})
	got := strings.Join(r.Changed, "\n")
	if r.Next["display.eyes"] != false || r.Next["voice.snooze_minutes"] != 10.0 || r.Next["unknown.key"] != nil {
		t.Fatalf("next: %+v", r.Next)
	}
	if !strings.Contains(got, "display.eyes: true → false") || strings.Contains(got, "snooze") || strings.Contains(got, "wake_words") {
		t.Fatalf("changed:\n%s", got)
	}
	if len(r.Notes) != 2 || !strings.Contains(r.Notes[0]+r.Notes[1], "hey_luna") || r.From != "backup from 2026-11-30, clockd 1.7.5" {
		t.Fatalf("notes %v from %q", r.Notes, r.From)
	}
}

// voice.wake_thresholds (wake word model id -> threshold) is one map
// setting: restored as one value, like a list, so the backup's entry for a
// word this clock has no entry for comes too; the backup's map replaces the
// clock's, less the words not installed here, which are listed as skipped
// like the wake words.
func TestRestorePlanWakeThresholds(t *testing.T) {
	cur := map[string]any{"voice.wake_custom": false, "voice.wake_thresholds.okay_nabu": 0.8, "voice.wake_thresholds.computer": 0.95, "voice.snooze_minutes": 10.0}
	b := map[string]any{"voice.wake_custom": true, "voice.wake_thresholds.okay_nabu": 0.9, "voice.wake_thresholds.hey_jarvis": 0.7,
		"voice.wake_thresholds.hey_luna": 0.6, "voice.snooze_minutes": 10.0}
	r := restorePlan(cur, b, []WakeModel{{ID: "okay_nabu"}, {ID: "hey_jarvis"}, {ID: "computer"}}, nil)
	want := map[string]any{"okay_nabu": 0.9, "hey_jarvis": 0.7}
	if !reflect.DeepEqual(r.Next[thresholdsKey], want) {
		t.Fatalf("next thresholds %+v, want %+v", r.Next[thresholdsKey], want)
	}
	if _, has := r.Next[thresholdsKey+".okay_nabu"]; has {
		t.Error("a flattened threshold leaf survived next to the map")
	}
	if r.Next["voice.wake_custom"] != true {
		t.Errorf("wake_custom %+v, want true", r.Next["voice.wake_custom"])
	}
	if len(r.Notes) != 1 || !strings.Contains(r.Notes[0], "hey_luna") || strings.Contains(r.Notes[0], "computer") {
		t.Errorf("notes %v, want hey_luna skipped only", r.Notes)
	}
	got := strings.Join(r.Changed, "\n")
	if !strings.Contains(got, "voice.wake_thresholds: {") || !strings.Contains(got, "hey_jarvis: 0.7") || strings.Contains(got, "snooze") {
		t.Errorf("changed:\n%s", got)
	}
	if v, ok := nest(r.Next)["voice"].(map[string]any)["wake_thresholds"].(map[string]any); !ok || !reflect.DeepEqual(v, want) {
		t.Errorf("the posted config's map: %+v", nest(r.Next)["voice"])
	}
	// the clock's own entries stay when the backup has none for a word here
	// (or none at all), and when the model list could not be read
	cur2 := map[string]any{"voice.wake_thresholds.okay_nabu": 0.8}
	for _, tc := range []struct {
		b    map[string]any
		note bool
	}{
		{map[string]any{"voice.wake_thresholds.hey_luna": 0.6}, true}, // every word missing
		{map[string]any{"voice.snooze_minutes": 15.0}, false},         // nothing for the map
	} {
		r := restorePlan(cur2, tc.b, []WakeModel{{ID: "okay_nabu"}}, nil)
		if !reflect.DeepEqual(r.Next[thresholdsKey], map[string]any{"okay_nabu": 0.8}) {
			t.Errorf("backup %v: next thresholds %+v, want the clock's own", tc.b, r.Next[thresholdsKey])
		}
		if has := len(r.Notes) > 0; has != tc.note {
			t.Errorf("backup %v: notes %v", tc.b, r.Notes)
		}
		if len(r.Changed) != 0 {
			t.Errorf("backup %v: a change listed: %v", tc.b, r.Changed)
		}
	}
	r = restorePlan(cur2, map[string]any{"voice.wake_thresholds.hey_luna": 0.6}, nil, nil)
	if !reflect.DeepEqual(r.Next[thresholdsKey], map[string]any{"okay_nabu": 0.8}) || len(r.Notes) != 0 {
		t.Errorf("no model list: next thresholds %+v, notes %v; want the clock's own, silently", r.Next[thresholdsKey], r.Notes)
	}
	// a clock without thresholds, in the file as null
	r = restorePlan(map[string]any{"voice.wake_thresholds": nil}, map[string]any{"voice.wake_thresholds.okay_nabu": 0.9}, []WakeModel{{ID: "okay_nabu"}}, nil)
	if !reflect.DeepEqual(r.Next[thresholdsKey], map[string]any{"okay_nabu": 0.9}) {
		t.Errorf("from null: next thresholds %+v", r.Next[thresholdsKey])
	}
	if got := strings.Join(r.Changed, "\n"); !strings.Contains(got, "voice.wake_thresholds: (none) →") {
		t.Errorf("changed:\n%s", got)
	}
}
