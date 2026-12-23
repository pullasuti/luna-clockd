package config

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"lenovo-satellite/internal/alarms"
)

func TestValidColour(t *testing.T) {
	for _, s := range []string{"", "classic", "classic_dim", "#00ff7F"} {
		if !ValidColour(s) {
			t.Errorf("%q rejected", s)
		}
	}
	for _, s := range []string{"red", "#fff", "#gg0000", "google "} {
		if ValidColour(s) {
			t.Errorf("%q accepted", s)
		}
	}
}

func TestOldConfigGetsNewDefaults(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(p, []byte(`{"time_source":"homeassistant","leds":{"brightness":40,"listening":"nope","responding":"google_dim"}}`), 0o600)
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	c := s.Get()
	if !c.Voice.WakeSound || !c.Voice.NoSpeechBeep || !c.Voice.StopWord {
		t.Errorf("voice defaults lost: %+v", c.Voice)
	}
	if c.LEDs.Brightness != 40 || c.LEDs.Listening != "" || c.LEDs.Ringing != "#ffffff" ||
		c.LEDs.Responding != "classic_dim" || c.LEDs.Thinking != "#ffffff" || !c.LEDs.Animate || !c.LEDs.SpeakNightLight {
		t.Errorf("leds %+v", c.LEDs)
	}
}

// display.timer_on_face is on by default, so a config.json from before the
// setting loads with it; a saved off stays off through Load.
func TestTimerOnFaceRoundTrip(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(p, []byte(`{"display":{"eyes":true}}`), 0o600)
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if !s.Get().Display.TimerOnFace || !s.Get().Display.Eyes {
		t.Errorf("defaults: timer_on_face %+v", s.Get().Display)
	}
	if err := s.Update(func(c *Config) { c.Display.TimerOnFace = false }); err != nil {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(p); !strings.Contains(string(b), `"timer_on_face": false`) {
		t.Errorf("the file does not tell the setting off: %s", b)
	}
	s2, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if s2.Get().Display.TimerOnFace {
		t.Error("the saved off came back on")
	}
}

func TestUpdateStateKeepsFields(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	UpdateState(p, func(s *State) { s.Timezone = "Europe/Helsinki" })
	UpdateState(p, func(s *State) { s.MicMuted = true })
	if st := LoadState(p); st.Timezone != "Europe/Helsinki" || !st.MicMuted {
		t.Fatalf("%+v", st)
	}
}

// alarm_repeats: an old file without it gets the default (2), 0 (ring once)
// stays, and a value out of range loads as the default
func TestAlarmRepeatsNormalised(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(p, []byte(`{"voice":{"snooze_minutes":5}}`), 0o600)
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if r := s.Get().Voice.AlarmRepeats; r != 2 || r != Defaults().Voice.AlarmRepeats {
		t.Errorf("missing alarm_repeats: %d, want the default 2", r)
	}
	if s.Get().Voice.SnoozeMinutes != 5 {
		t.Error("the snooze setting was lost")
	}
	for in, want := range map[int]int{0: 0, 3: 3, -1: 2, MaxAlarmRepeats + 1: 2} {
		os.WriteFile(p, []byte(fmt.Sprintf(`{"voice":{"alarm_repeats":%d}}`, in)), 0o600)
		s, err := Load(p)
		if err != nil {
			t.Fatal(err)
		}
		if got := s.Get().Voice.AlarmRepeats; got != want {
			t.Errorf("alarm_repeats %d loaded as %d, want %d", in, got, want)
		}
	}
}

// wake_min_level_db: an old file has no floor (0); a value in range stays,
// one out of range (hand-edited) loads as no floor, as a save would refuse it.
func TestWakeMinLevelNormalised(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	for in, want := range map[string]float64{`{"voice":{"wake_sensitivity":"moderate"}}`: 0,
		`{"voice":{"wake_min_level_db":-45}}`: -45, `{"voice":{"wake_min_level_db":-80}}`: -80,
		`{"voice":{"wake_min_level_db":-81}}`: 0, `{"voice":{"wake_min_level_db":3}}`: 0} {
		os.WriteFile(p, []byte(in), 0o600)
		s, err := Load(p)
		if err != nil {
			t.Fatal(err)
		}
		if got := s.Get().Voice.WakeMinLevelDB; got != want {
			t.Errorf("%s loaded as %v, want %v", in, got, want)
		}
	}
}

// alarm_speech / alarm_speech_every: an old file without them gets none and
// the default interval (60); the interval stays when in range and loads as
// the default otherwise; only an uploaded sound can be the default speech
func TestAlarmSpeechNormalised(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(p, []byte(`{"voice":{"snooze_minutes":5}}`), 0o600)
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	v := s.Get().Voice
	if v.AlarmSpeech != "" || v.AlarmSpeechEvery != DefaultAlarmSpeechEvery || v.AlarmSpeechEvery != Defaults().Voice.AlarmSpeechEvery {
		t.Errorf("missing alarm speech fields: %q %d, want none and %d", v.AlarmSpeech, v.AlarmSpeechEvery, DefaultAlarmSpeechEvery)
	}
	if v.SnoozeMinutes != 5 {
		t.Error("the snooze setting was lost")
	}
	for in, want := range map[int]int{0: DefaultAlarmSpeechEvery, 20: 20, 90: 90, 600: 600, 19: DefaultAlarmSpeechEvery, 601: DefaultAlarmSpeechEvery, -1: DefaultAlarmSpeechEvery} {
		os.WriteFile(p, []byte(fmt.Sprintf(`{"voice":{"alarm_speech_every":%d}}`, in)), 0o600)
		s, err := Load(p)
		if err != nil {
			t.Fatal(err)
		}
		if got := s.Get().Voice.AlarmSpeechEvery; got != want {
			t.Errorf("alarm_speech_every %d loaded as %d, want %d", in, got, want)
		}
	}
	for in, want := range map[string]string{"upload:0123456789abcdef": "upload:0123456789abcdef", "bell": "", "off": "", "upload:nothex": "", "upload:0123456789ABCDEF": ""} {
		os.WriteFile(p, []byte(fmt.Sprintf(`{"voice":{"alarm_speech":%q}}`, in)), 0o600)
		s, err := Load(p)
		if err != nil {
			t.Fatal(err)
		}
		if got := s.Get().Voice.AlarmSpeech; got != want {
			t.Errorf("alarm_speech %q loaded as %q, want %q", in, got, want)
		}
	}
}

// alarm_profiles / alarm_profile: an old file without them gets none; a
// hand-edited file keeps its good profiles (ids given) and drops the wrong
// ones (logged); a default naming a missing profile is none; the file gets
// an empty list, not null
func TestAlarmProfilesNormalised(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	os.WriteFile(p, []byte(`{"voice":{"snooze_minutes":5}}`), 0o600)
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if v := s.Get().Voice; v.AlarmProfiles == nil || len(v.AlarmProfiles) != 0 || v.AlarmProfile != "" {
		t.Errorf("missing profile fields: %#v %q", v.AlarmProfiles, v.AlarmProfile)
	}
	if s.Get().Voice.SnoozeMinutes != 5 {
		t.Error("the snooze setting was lost")
	}
	os.WriteFile(p, []byte(`{"voice":{"alarm_profiles":[{"id":"abc123","name":"Morning","sound":"classic","fade":1,"volume":40},
		{"name":"Radio","sound":"fm:91"},{"name":"","sound":"gentle"},{"name":"Bad","fade":9},{"id":"ABC","name":"Short id"},
		{"name":"morning"},{"name":"Dup","id":"abc123"}],"alarm_profile":"abc123"}}`), 0o600)
	s, err = Load(p)
	if err != nil {
		t.Fatal(err)
	}
	v := s.Get().Voice
	if len(v.AlarmProfiles) != 2 || v.AlarmProfiles[0].ID != "abc123" || v.AlarmProfiles[0].Volume != 40 || v.AlarmProfiles[1].Name != "Radio" ||
		v.AlarmProfiles[1].Sound != "fm:91.0" || !alarms.ProfileID(v.AlarmProfiles[1].ID) || v.AlarmProfile != "abc123" {
		t.Errorf("loaded %+v default %q", v.AlarmProfiles, v.AlarmProfile)
	}
	// the file now shows them, and an empty list as []
	if data, _ := os.ReadFile(p); !bytes.Contains(data, []byte(`"alarm_profiles": [`)) || !bytes.Contains(data, []byte(`"alarm_profile": "abc123"`)) {
		t.Errorf("the file: %s", data)
	}
	// a default naming a missing profile is none
	os.WriteFile(p, []byte(`{"voice":{"alarm_profiles":[{"id":"abc123","name":"Morning"}],"alarm_profile":"zzzzzz"}}`), 0o600)
	s, err = Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if v := s.Get().Voice; v.AlarmProfile != "" || len(v.AlarmProfiles) != 1 {
		t.Errorf("a missing default: %q %+v", v.AlarmProfile, v.AlarmProfiles)
	}
	// a volume 0 is 100, and nothing else is changed
	os.WriteFile(p, []byte(`{"voice":{"alarm_profiles":[{"id":"abc123","name":"Morning","speech_every":30}]}}`), 0o600)
	s, _ = Load(p)
	if v := s.Get().Voice.AlarmProfiles[0]; v.Volume != 100 || v.SpeechEvery != 30 || v.Fade != 0 {
		t.Errorf("normalised %+v", v)
	}
}

// CleanProfiles: a profile is checked like an alarm's settings (shapes,
// ranges, unique names any case, unique clock-made ids) and the first wrong
// one is the error; an empty list is empty, not null; new ids have the
// clock's shape and never repeat within a list.
func TestCleanProfiles(t *testing.T) {
	many := make([]AlarmProfile, MaxAlarmProfiles)
	for i := range many {
		many[i].Name = fmt.Sprintf("p%d", i)
	}
	if out, err := CleanProfiles(many, nil); err != nil || len(out) != MaxAlarmProfiles {
		t.Errorf("eight: %d %v", len(out), err)
	}
	if out, err := CleanProfiles(nil, nil); err != nil || out == nil || len(out) != 0 {
		t.Errorf("none: %#v %v", out, err)
	}
	if _, err := CleanProfiles(append(many, AlarmProfile{Name: "nine"}), nil); err == nil || !strings.Contains(err.Error(), "at most 8") {
		t.Errorf("nine: %v", err)
	}
	seen := map[string]bool{}
	for range 200 {
		id := newProfileID(seen)
		if !alarms.ProfileID(id) || seen[id] {
			t.Fatalf("id %q", id)
		}
		seen[id] = true
	}
	for _, p := range []AlarmProfile{
		{Name: "A", Sound: "usb:/Music/a.mp3"}, {Name: "A", Sound: "upload:0123456789abcdef"}, {Name: "A", Sound: "classic"},
		{Name: "A", Speech: "upload:0123456789abcdef", SpeechEvery: 20}, {Name: "A", Volume: 100}, {Name: "A", Volume: 10},
	} {
		if _, err := CleanProfiles([]AlarmProfile{p}, map[string]bool{"classic": true}); err != nil {
			t.Errorf("%+v: %v", p, err)
		}
	}
	if p, _ := CleanProfiles([]AlarmProfile{{Name: "A", Sound: "classic"}}, nil); len(p) != 1 {
		t.Error("sounds nil: a timer sound by name is not checked, as for an alarm")
	}
}

// "all alarms off" lives in state.json: it survives a reload and setting the
// same value again writes nothing
func TestStateAlarmsOff(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	UpdateState(p, func(s *State) { s.AlarmsOff = true })
	if !LoadState(p).AlarmsOff {
		t.Fatal("alarms_off not kept")
	}
	old := time.Unix(1_000_000_000, 0)
	os.Chtimes(p, old, old)
	UpdateState(p, func(s *State) { s.AlarmsOff = true })
	if fi, _ := os.Stat(p); !fi.ModTime().Equal(old) {
		t.Errorf("unchanged state rewritten (mtime %v)", fi.ModTime())
	}
	UpdateState(p, func(s *State) { s.AlarmsOff = false })
	if LoadState(p).AlarmsOff {
		t.Error("still off")
	}
	if data, _ := os.ReadFile(p); bytes.Contains(data, []byte("alarms_off")) {
		t.Errorf("off written as a field: %s", data)
	}
}

// Loading a current config and updates that change nothing must not rewrite
// config.json (flash writes); a real change and an old file still do.
func TestConfigUnchangedSkipsWrite(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	s, err := Load(p) // creates it
	if err != nil {
		t.Fatal(err)
	}
	old := time.Unix(1_000_000_000, 0)
	os.Chtimes(p, old, old)
	if _, err := Load(p); err != nil {
		t.Fatal(err)
	}
	s.Update(func(c *Config) { c.LEDs.Brightness = Defaults().LEDs.Brightness })
	if fi, _ := os.Stat(p); !fi.ModTime().Equal(old) {
		t.Errorf("unchanged config rewritten (mtime %v)", fi.ModTime())
	}
	s.Update(func(c *Config) { c.LEDs.Brightness = 33 })
	if fi, _ := os.Stat(p); fi.ModTime().Equal(old) {
		t.Errorf("a real change was not written")
	}
	if s2, _ := Load(p); s2.Get().LEDs.Brightness != 33 {
		t.Errorf("brightness %d after reload", s2.Get().LEDs.Brightness)
	}
	// an old file missing fields gets them written once
	os.WriteFile(p, []byte(`{"time_source":"homeassistant"}`), 0o600)
	os.Chtimes(p, old, old)
	Load(p)
	if fi, _ := os.Stat(p); fi.ModTime().Equal(old) {
		t.Errorf("old config not brought up to date")
	}
}

// Apply changes the config in memory only (a stream of values from Home
// Assistant takes effect at once); Save writes it once, nothing when it is
// unchanged since the last write, and an Update meanwhile writes the pending
// change too.
func TestConfigApplyThenSave(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	s, err := Load(p) // creates it
	if err != nil {
		t.Fatal(err)
	}
	old := time.Unix(1_000_000_000, 0)
	os.Chtimes(p, old, old)
	s.Apply(func(c *Config) { c.LEDs.Brightness = 33 })
	s.Apply(func(c *Config) { c.LEDs.Brightness = 44 })
	if s.Get().LEDs.Brightness != 44 {
		t.Errorf("not applied at once: %d", s.Get().LEDs.Brightness)
	}
	if fi, _ := os.Stat(p); !fi.ModTime().Equal(old) {
		t.Errorf("Apply wrote the file (mtime %v)", fi.ModTime())
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	if s2, _ := Load(p); s2.Get().LEDs.Brightness != 44 {
		t.Errorf("Save did not write 44: %d", s2.Get().LEDs.Brightness)
	}
	os.Chtimes(p, old, old)
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(p); !fi.ModTime().Equal(old) {
		t.Errorf("an unchanged Save rewrote the file (mtime %v)", fi.ModTime())
	}
	s.Apply(func(c *Config) { c.LEDs.Brightness = 55 })
	s.Apply(func(c *Config) { c.LEDs.Brightness = 44 }) // a stream that ends on the saved value
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(p); !fi.ModTime().Equal(old) {
		t.Errorf("Save rewrote the file for a value back to the saved one (mtime %v)", fi.ModTime())
	}
	s.Apply(func(c *Config) { c.LEDs.Brightness = 55 })
	if err := s.Update(func(c *Config) { c.Voice.WakeSound = false }); err != nil {
		t.Fatal(err)
	}
	os.Chtimes(p, old, old)
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(p); !fi.ModTime().Equal(old) {
		t.Errorf("Save after an Update rewrote the file (mtime %v)", fi.ModTime())
	}
	if s2, _ := Load(p); s2.Get().LEDs.Brightness != 55 || s2.Get().Voice.WakeSound {
		t.Errorf("pending change lost: brightness %d wake sound %v", s2.Get().LEDs.Brightness, s2.Get().Voice.WakeSound)
	}
}

// An update that changes nothing must not rewrite the file (flash writes).
func TestUpdateStateUnchangedSkipsWrite(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	if err := UpdateState(p, func(s *State) {}); err != nil { // no file yet: written
		t.Fatal(err)
	}
	if _, err := os.Stat(p); err != nil {
		t.Fatalf("first update wrote nothing: %v", err)
	}
	UpdateState(p, func(s *State) { s.NightLight = 7 })
	old := time.Unix(1_000_000_000, 0)
	os.Chtimes(p, old, old)
	UpdateState(p, func(s *State) { s.NightLight = 7 })
	if fi, _ := os.Stat(p); !fi.ModTime().Equal(old) {
		t.Errorf("unchanged state rewritten (mtime %v)", fi.ModTime())
	}
	UpdateState(p, func(s *State) { s.NightLight = 8 })
	if fi, _ := os.Stat(p); fi.ModTime().Equal(old) || LoadState(p).NightLight != 8 {
		t.Errorf("a real change was not written")
	}
}

func TestStateVolumeAndNightLight(t *testing.T) {
	p := filepath.Join(t.TempDir(), "state.json")
	if st := LoadState(p); st.Volume != nil || st.NightLight != 0 {
		t.Fatalf("empty state: %+v", st)
	}
	v := float32(0.35)
	if err := UpdateState(p, func(s *State) { s.Volume = &v; s.NightLight = 13 }); err != nil {
		t.Fatal(err)
	}
	if err := UpdateState(p, func(s *State) { s.MicMuted = true }); err != nil { // other fields keep their values
		t.Fatal(err)
	}
	st := LoadState(p)
	if st.Volume == nil || *st.Volume != 0.35 || st.NightLight != 13 || !st.MicMuted {
		t.Fatalf("got %+v", st)
	}
}
