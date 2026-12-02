package tui

import (
	"encoding/json"
	"strings"
	"testing"
)

// Saving the whole alarm list from the TUI keeps what it doesn't edit: the
// profile, the spoken message and fields of a newer clockd.
func TestAlarmKeepsFields(t *testing.T) {
	in := `{"id":"a1","time":"07:00","on":true,"profile":"iogwkr","speech":"upload:0344b85ec50ca561","speech_every":120,"volume":60,"future":{"x":1}}`
	var a Alarm
	if err := json.Unmarshal([]byte(in), &a); err != nil {
		t.Fatal(err)
	}
	if a.Profile != "iogwkr" || a.SpeechEvery != 120 {
		t.Fatalf("decoded: %+v", a)
	}
	a.Label = "Work"
	out, err := json.Marshal([]Alarm{a})
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"profile":"iogwkr"`, `"speech":"upload:0344b85ec50ca561"`, `"speech_every":120`, `"volume":60`, `"future":{"x":1}`, `"label":"Work"`} {
		if !strings.Contains(string(out), want) {
			t.Errorf("lost %s: %s", want, out)
		}
	}
	// a field the TUI knows is not doubled by the kept ones
	if strings.Count(string(out), `"time"`) != 1 {
		t.Fatalf("doubled: %s", out)
	}
	var plain Alarm
	b, _ := json.Marshal(plain)
	if string(b) != `{"id":"","time":"","on":false,"label":""}` {
		t.Fatalf("a new alarm: %s", b)
	}
}
