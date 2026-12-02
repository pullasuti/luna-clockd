// Package apidrift guards the calls where the terminal UI (internal/tui)
// sends back an object it read from clockd: the server's type on both
// ends, the real tui.Client and the real web.Server handlers in between,
// and every field of the server's value set. A field added to a server
// type that the TUI drops fails here with its path, before it reaches a
// clock (that was the alarm list: a TUI save wiped profile, speech and
// speech_every from every alarm).
//
// The inventory (internal/tui/client.go, internal/web/web.go):
//
//	POST /api/alarms  []tui.Alarm, the list of GET /api/alarms. The handler
//	                  hands the body to SetAlarms as json.RawMessage and
//	                  clockd decodes alarms.List: every key counts, a
//	                  dropped one is DATA LOSS. tui.Alarm keeps the keys it
//	                  doesn't know (api.go extra).
//	POST /api/config  the settings object of GET /api/config, flattened to
//	                  dotted keys (ConfigMap) and nested again (SaveConfig);
//	                  also the restore's plan (backup.go). The handler
//	                  decodes config.Config and ApplyConfig replaces the
//	                  whole config (*x = c): a dropped key is reset to its
//	                  zero value, DATA LOSS. The GET's top-level wake_words
//	                  (id, phrase) is not posted: harmless, the handler
//	                  ignores it (the active words are config.wake_words).
//	POST /api/radio/favs  {favs: [Hz...]} of GET /api/radio: a []int, kept.
//
// Every other body the TUI posts (skip, sleep, usb opts/play/mode, ssh,
// update, auth, wifi, text, action) is built from what the user chose,
// not from an answer: nothing to lose. The answers the TUI only reads
// (status, sounds, wake models, sessions, procs, update, sleep...) can
// lag behind the clock, never lose data.
package apidrift

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"

	"lenovo-satellite/internal/alarms"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/tui"
)

// The alarm list: GET as the TUI reads it, one alarm edited, the whole
// list posted back; the clock decodes what it sent, plus the edit.
func TestAlarmsRoundTrip(t *testing.T) {
	orig := filled(t, alarms.List{}, "alarms").(alarms.List)
	c := &clock{list: orig}
	cl, done := newClock(t, c)
	defer done()
	al, err := cl.Alarms(ctx)
	if err != nil || len(al.Alarms) != len(orig) {
		t.Fatalf("GET /api/alarms: %v %+v", err, al)
	}
	al.Alarms[0].Label = "Changed" // app.go actSaveAlarms: the rows, edited
	if _, err := cl.SaveAlarms(ctx, al.Alarms); err != nil {
		t.Fatalf("POST /api/alarms: %v", err)
	}
	want := append(alarms.List{}, orig...)
	want[0].Label = "Changed"
	checkEqual(t, "POST /api/alarms", want, c.keptAlarms())
}

// The same in JSON alone: tui.Alarm's marshal and unmarshal (the extra
// keys it keeps) lose nothing of alarms.Alarm.
func TestAlarmJSON(t *testing.T) {
	orig := filled(t, alarms.List{}, "alarms").(alarms.List)
	b, err := json.Marshal(orig)
	if err != nil {
		t.Fatal(err)
	}
	var ui []tui.Alarm
	if err := json.Unmarshal(b, &ui); err != nil {
		t.Fatal(err)
	}
	if b, err = json.Marshal(ui); err != nil {
		t.Fatal(err)
	}
	var back alarms.List
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	checkEqual(t, "tui.Alarm", orig, back)
}

// A field the server type gains later travels as an unknown key: the
// TUI edits around it and still sends it.
func TestAlarmUnknownKeyKept(t *testing.T) {
	orig := filled(t, alarms.Alarm{}, "alarm").(alarms.Alarm)
	b, _ := json.Marshal(orig)
	var m map[string]json.RawMessage
	json.Unmarshal(b, &m)
	m["volume"], m["later"] = json.RawMessage(`60`), json.RawMessage(`{"x":[1,2]}`)
	b, _ = json.Marshal(m)
	var a tui.Alarm
	if err := json.Unmarshal(b, &a); err != nil {
		t.Fatal(err)
	}
	a.On = !a.On
	b, _ = json.Marshal(a)
	var m2 map[string]json.RawMessage
	json.Unmarshal(b, &m2)
	if string(m2["volume"]) != "60" || string(m2["later"]) != `{"x":[1,2]}` {
		t.Errorf("unknown keys lost: %s", b)
	}
	var back alarms.Alarm
	json.Unmarshal(b, &back)
	if back.On == orig.On {
		t.Errorf("the edit did not take: %s", b)
	}
}

// The settings: GET flattened, one key edited, the whole object posted;
// the clock decodes what it sent, plus the edit. The answer, flattened
// and posted again unchanged, decodes the same.
func TestConfigRoundTrip(t *testing.T) {
	orig := filled(t, config.Config{}, "config").(config.Config)
	c := &clock{cfg: orig}
	cl, done := newClock(t, c)
	defer done()
	fresh, words, err := cl.ConfigMap(ctx)
	if err != nil {
		t.Fatalf("GET /api/config: %v", err)
	}
	if len(words) != 1 || words[0]["id"] != orig.WakeWords[0] || words[0]["phrase"] == "" {
		t.Errorf("wake_words: %v", words)
	}
	fresh["display.brightness"] = 9.0 // app.go saveConfig: the changed keys on top
	kept, err := cl.SaveConfig(ctx, fresh)
	if err != nil {
		t.Fatalf("POST /api/config: %v", err)
	}
	want := orig
	want.Display.Brightness = 9
	checkEqual(t, "POST /api/config", want, c.keptConfig())
	if kept["display.brightness"] != 9.0 || kept["time_source"] != orig.TimeSource {
		t.Errorf("the answer flattened: %v / %v", kept["display.brightness"], kept["time_source"])
	}
	if _, err := cl.SaveConfig(ctx, kept); err != nil { // the answer, unchanged
		t.Fatalf("POST /api/config again: %v", err)
	}
	checkEqual(t, "POST /api/config (the answer again)", want, c.keptConfig())
}

// The restore posts the same flat map (backup.go Restore.Next).
func TestConfigRestorePath(t *testing.T) {
	orig := filled(t, config.Config{}, "config").(config.Config)
	c := &clock{cfg: orig}
	cl, done := newClock(t, c)
	defer done()
	fresh, _, err := cl.ConfigMap(ctx)
	if err != nil {
		t.Fatal(err)
	}
	// restorePlan starts from the clock's current settings and puts the
	// backup's known keys on top: here one, of the backup's own type
	fresh["voice.mic_gain_db"] = -6.0
	if _, err := cl.SaveConfig(ctx, fresh); err != nil {
		t.Fatal(err)
	}
	want := orig
	want.Voice.MicGainDB = -6
	checkEqual(t, "POST /api/config (restore)", want, c.keptConfig())
}

// The radio favourites: the list of GET /api/radio, edited, posted.
func TestRadioFavsRoundTrip(t *testing.T) {
	favs := []int{91200000, 93500000, 87900000}
	c := &clock{radio: map[string]any{
		"stick": "RTL2838UHIDIR", "found": true, "playing": 0, "searching": false, "progress": 0,
		"error": "", "name": "", "stereo": false, "speaker": false, "listeners": 0,
		"band": []int{87500000, 108000000}, "stations": []config.RadioStation{{Hz: 91200000, PilotDB: 21.5, Name: "POOKI"}},
		"last": 91300000, "favs": favs, "stream": "/radio/abc.flac",
	}}
	cl, done := newClock(t, c)
	defer done()
	r, err := cl.Radio(ctx)
	if err != nil || !reflect.DeepEqual(r.Favs, favs) {
		t.Fatalf("GET /api/radio: %+v %v", r, err)
	}
	edited := []int{r.Favs[2], r.Favs[0]} // reordered, one dropped
	if _, err := cl.RadioOp(ctx, "favs", map[string][]int{"favs": edited}); err != nil {
		t.Fatalf("POST /api/radio/favs: %v", err)
	}
	checkEqual(t, "POST /api/radio/favs", edited, c.keptFavs())
}

// The check itself is not vacuous: a type that knows less than the clock
// sends (tui.Config, the display section only) is caught, leaf by leaf.
func TestCheckCatchesLoss(t *testing.T) {
	orig := filled(t, config.Config{}, "config").(config.Config)
	b, _ := json.Marshal(orig)
	var narrow tui.Config
	if err := json.Unmarshal(b, &narrow); err != nil {
		t.Fatal(err)
	}
	b, _ = json.Marshal(narrow)
	var back config.Config
	if err := json.Unmarshal(b, &back); err != nil {
		t.Fatal(err)
	}
	l := diff(orig, back)
	if len(l) < 50 { // most of the config's leaves
		t.Fatalf("the narrow type's losses not seen:\n%s", strings.Join(l, "\n"))
	}
	for _, want := range []string{"LOST .TimeSource = ", "LOST .Voice.AlarmProfiles", "LOST .Voice.MicGainDB = ", "LOST .HA.URL = ", "LOST .Display.Brightness = "} {
		if !hasLineWith(l, want) {
			t.Errorf("missing a line starting %q in the diff:\n%s", want, strings.Join(l, "\n"))
		}
	}
}

// hasLineWith: a line of lines starts with prefix.
func hasLineWith(lines []string, prefix string) bool {
	for _, l := range lines {
		if strings.HasPrefix(l, prefix) {
			return true
		}
	}
	return false
}
