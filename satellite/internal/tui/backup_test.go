package tui

import (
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
