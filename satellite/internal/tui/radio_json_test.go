package tui

import (
	"encoding/json"
	"testing"
)

// The answer of /api/radio/{op} as clockd sends it (cmd/clockd/radio.go
// radioStatus): stick is the product name, last a bare Hz. Both once broke
// the Player tab ("cannot unmarshal number into ... Radio.last").
func TestRadioDecodesClockdAnswer(t *testing.T) {
	const answer = `{"stick":"RTL2838UHIDIR","found":true,"playing":0,"searching":false,
		"progress":0,"error":"","name":"","stereo":false,"speaker":false,"listeners":0,
		"band":[87500000,108000000],"stream":"/radio/abc.flac",
		"stations":[{"hz":89300000,"pilot_db":21.5,"name":"POOKI"}],"last":89300000,"favs":[]}`
	var r Radio
	if err := json.Unmarshal([]byte(answer), &r); err != nil {
		t.Fatal(err)
	}
	if r.Stick == "" || r.Last != 89300000 || r.startHz() != 89300000 || len(r.Stations) != 1 || r.Stations[0].Name != "POOKI" {
		t.Fatalf("%+v", r)
	}
}
