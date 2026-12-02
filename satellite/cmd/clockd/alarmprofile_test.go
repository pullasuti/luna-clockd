package main

import (
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"lenovo-satellite/internal/alarms"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/output"
	"lenovo-satellite/internal/wake"
)

// The resolution table (resolveAlarmAudio): what an alarm rings with given
// its own settings, the profile it chose (else the default one) and the
// clock's defaults. The alarm's explicit values win, then the profile's,
// then what every alarm rang with before profiles.
func TestResolveAlarmAudio(t *testing.T) {
	base := config.Defaults().Voice
	base.AlarmSound, base.AlarmSpeech, base.AlarmSpeechEvery = "chime", "upload:aaaaaaaaaaaaaaaa", 90
	music := config.AlarmProfile{ID: "aaaaaa", Name: "Music", Sound: "upload:bbbbbbbbbbbbbbbb", Fade: 2, Speech: "upload:cccccccccccccccc", SpeechEvery: 30, Volume: 40}
	quiet := config.AlarmProfile{ID: "bbbbbb", Name: "Quiet", Volume: 25}
	radio := config.AlarmProfile{ID: "cccccc", Name: "Only the radio", Sound: "fm:91.2"}
	withDefault := base
	withDefault.AlarmProfiles = []config.AlarmProfile{music, quiet, radio}
	withDefault.AlarmProfile = "aaaaaa"
	noDefault := withDefault
	noDefault.AlarmProfile = ""
	goneDefault := withDefault
	goneDefault.AlarmProfile = "zzzzzz"
	for _, tc := range []struct {
		name string
		a    alarms.Alarm
		v    config.Voice
		want alarmAudio
	}{
		{"no profiles, nothing chosen", alarms.Alarm{Time: "07:00"}, base,
			alarmAudio{sound: "chime", speech: "upload:aaaaaaaaaaaaaaaa", speechEvery: 90, volume: 100}},
		{"profiles, no default: the clock's defaults", alarms.Alarm{Time: "07:00"}, noDefault,
			alarmAudio{sound: "chime", speech: "upload:aaaaaaaaaaaaaaaa", speechEvery: 90, volume: 100}},
		{"the default profile", alarms.Alarm{Time: "07:00"}, withDefault,
			alarmAudio{sound: "upload:bbbbbbbbbbbbbbbb", fade: 2, speech: "upload:cccccccccccccccc", speechEvery: 30, volume: 40, profile: "Music"}},
		{"the alarm's own values win over the profile's", alarms.Alarm{Time: "07:00", Sound: "gentle", Fade: 1, Speech: alarms.SpeechOff, SpeechEvery: 45}, withDefault,
			alarmAudio{sound: "gentle", fade: 1, speech: "off", speechEvery: 45, volume: 40, profile: "Music"}},
		{"a profile chosen by the alarm, not the default", alarms.Alarm{Time: "07:00", Profile: "bbbbbb"}, withDefault,
			alarmAudio{sound: "chime", speech: "", speechEvery: 90, volume: 25, profile: "Quiet"}},
		{"a profile's empty speech is nothing, not the clock's default", alarms.Alarm{Time: "07:00", Profile: "cccccc"}, withDefault,
			alarmAudio{sound: "fm:91.2", speech: "", speechEvery: 90, volume: 100, profile: "Only the radio"}},
		{`"none": no profile, whatever the default`, alarms.Alarm{Time: "07:00", Profile: alarms.ProfileNone}, withDefault,
			alarmAudio{sound: "chime", speech: "upload:aaaaaaaaaaaaaaaa", speechEvery: 90, volume: 100}},
		{"the alarm's chosen profile is gone: no profile, its own values stand", alarms.Alarm{Time: "07:00", Profile: "zzzzzz", Sound: "classic"}, withDefault,
			alarmAudio{sound: "classic", speech: "upload:aaaaaaaaaaaaaaaa", speechEvery: 90, volume: 100, gone: true}},
		{"the default names a profile that is gone: the defaults, not gone", alarms.Alarm{Time: "07:00"}, goneDefault,
			alarmAudio{sound: "chime", speech: "upload:aaaaaaaaaaaaaaaa", speechEvery: 90, volume: 100}},
	} {
		if got := resolveAlarmAudio(tc.a, tc.v); got != tc.want {
			t.Errorf("%s: got %+v, want %+v", tc.name, got, tc.want)
		}
	}
}

// The profile list as the web UI's save checks it (alarmProfileSettings):
// ids are given, the volume filled, and the first wrong profile is the
// error; an upload must exist, the default must be one of them, and no
// alarm may name one that is gone.
func TestAlarmProfileSettings(t *testing.T) {
	there := func(id string) bool { return id == "bbbbbbbbbbbbbbbb" || id == "cccccccccccccccc" }
	sounds := alarmSoundNames()
	v := config.Voice{}
	v.AlarmProfiles = []config.AlarmProfile{{Name: " Morning "}, {Name: "Radio", Sound: "fm:91", Volume: 0}}
	if err := alarmProfileSettings(&v, sounds, there, nil); err != nil {
		t.Fatalf("a good list: %v", err)
	}
	if len(v.AlarmProfiles) != 2 || v.AlarmProfiles[0].Name != "Morning" || !alarms.ProfileID(v.AlarmProfiles[0].ID) || v.AlarmProfiles[0].Volume != 100 ||
		v.AlarmProfiles[1].Sound != "fm:91.0" || v.AlarmProfiles[1].ID == v.AlarmProfiles[0].ID {
		t.Errorf("normalised: %+v", v.AlarmProfiles)
	}
	v = config.Voice{AlarmProfiles: []config.AlarmProfile{{ID: "abc123", Name: "A", Sound: "gentle", Fade: 3, Speech: "upload:bbbbbbbbbbbbbbbb", SpeechEvery: 600, Volume: 10},
		{Name: "B", SpeechEvery: 20, Volume: 100}, {Name: "C", Sound: "upload:cccccccccccccccc"}}, AlarmProfile: "abc123"}
	if err := alarmProfileSettings(&v, sounds, there, alarms.List{{Time: "07:00", Profile: "abc123"}}); err != nil {
		t.Errorf("every value in range: %v", err)
	}
	v = config.Voice{AlarmProfiles: []config.AlarmProfile{{ID: "abc123", Name: "A", Sound: "upload:bbbbbbbbbbbbbbbb"}, {Name: "B", Speech: "upload:cccccccccccccccc"}}, AlarmProfile: "abc123"}
	if err := alarmProfileSettings(&v, sounds, nil, nil); err != nil { // no upload check without a list
		t.Errorf("unchecked: %v", err)
	}
	v = config.Voice{}
	if err := alarmProfileSettings(&v, sounds, there, nil); err != nil || v.AlarmProfiles == nil || len(v.AlarmProfiles) != 0 {
		t.Errorf("no profiles: %+v %v (an empty list, not null, in the file)", v.AlarmProfiles, err)
	}
	for _, tc := range []struct {
		v    config.Voice
		l    alarms.List
		want string
	}{
		{config.Voice{AlarmProfiles: []config.AlarmProfile{{Name: ""}}}, nil, "profile 1: name"},
		{config.Voice{AlarmProfiles: []config.AlarmProfile{{Name: strings.Repeat("x", 31)}}}, nil, "profile 1: name"},
		{config.Voice{AlarmProfiles: []config.AlarmProfile{{Name: "a\nb"}}}, nil, "profile 1: name"},
		{config.Voice{AlarmProfiles: []config.AlarmProfile{{Name: "NONE"}}}, nil, "profile 1: name \"NONE\" is reserved"},
		{config.Voice{AlarmProfiles: []config.AlarmProfile{{Name: "A"}, {Name: " a "}}}, nil, "profile 2: the name \"a\" is taken"},
		{config.Voice{AlarmProfiles: []config.AlarmProfile{{ID: "abc12", Name: "A"}}}, nil, "profile 1: id \"abc12\""},
		{config.Voice{AlarmProfiles: []config.AlarmProfile{{ID: "ABC123", Name: "A"}}}, nil, "profile 1: id \"ABC123\""},
		{config.Voice{AlarmProfiles: []config.AlarmProfile{{ID: "abc123", Name: "A"}, {ID: "abc123", Name: "B"}}}, nil, "profile 2: id abc123 twice"},
		{config.Voice{AlarmProfiles: []config.AlarmProfile{{Name: "A", Sound: "siren"}}}, nil, "profile 1: unknown sound \"siren\""},
		{config.Voice{AlarmProfiles: []config.AlarmProfile{{Name: "A", Sound: "fm:200"}}}, nil, "profile 1: sound \"fm:200\""},
		{config.Voice{AlarmProfiles: []config.AlarmProfile{{Name: "A", Sound: "usb:music/a.mp3"}}}, nil, "profile 1: sound \"usb:music/a.mp3\""},
		{config.Voice{AlarmProfiles: []config.AlarmProfile{{Name: "A", Sound: "upload:nothex"}}}, nil, "profile 1: sound \"upload:nothex\""},
		{config.Voice{AlarmProfiles: []config.AlarmProfile{{Name: "A", Fade: 4}}}, nil, "profile 1: fade-in 4"},
		{config.Voice{AlarmProfiles: []config.AlarmProfile{{Name: "A", Speech: "off"}}}, nil, "profile 1: speech \"off\""},
		{config.Voice{AlarmProfiles: []config.AlarmProfile{{Name: "A", SpeechEvery: 19}}}, nil, "profile 1: speech interval 19"},
		{config.Voice{AlarmProfiles: []config.AlarmProfile{{Name: "A", SpeechEvery: 601}}}, nil, "profile 1: speech interval 601"},
		{config.Voice{AlarmProfiles: []config.AlarmProfile{{Name: "A", Volume: 5}}}, nil, "profile 1: volume 5"},
		{config.Voice{AlarmProfiles: []config.AlarmProfile{{Name: "A", Volume: 101}}}, nil, "profile 1: volume 101"},
		{config.Voice{AlarmProfiles: make([]config.AlarmProfile, config.MaxAlarmProfiles+1)}, nil, "at most 8 profiles"},
		{config.Voice{AlarmProfiles: []config.AlarmProfile{{Name: "A", Sound: "upload:0123456789abcdef"}}}, nil, "profile \"A\": sound \"upload:0123456789abcdef\": no such upload"},
		{config.Voice{AlarmProfiles: []config.AlarmProfile{{Name: "A", Speech: "upload:0123456789abcdef"}}}, nil, "profile \"A\": speech \"upload:0123456789abcdef\": no such upload"},
		{config.Voice{AlarmProfiles: []config.AlarmProfile{{Name: "A"}}, AlarmProfile: "abc123"}, nil, "default profile \"abc123\": no such profile"},
		{config.Voice{AlarmProfiles: []config.AlarmProfile{{Name: "A"}}, AlarmProfile: "none"}, nil, "default profile \"none\": no such profile"},
		{config.Voice{}, alarms.List{{Time: "07:00", Profile: "abc123"}, {Time: "08:30"}, {Time: "09:00", Profile: alarms.ProfileNone}}, "the alarms at 07:00 use a profile that is gone"},
	} {
		err := alarmProfileSettings(&tc.v, sounds, there, tc.l)
		if err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%+v: %v, want %q", tc.v, err, tc.want)
		}
	}
}

// profileRig is a daemon with everything ApplyConfig touches (a wake word
// model, the Home Assistant entities, the weather dropdown, the time
// keeper, DLNA) around an alarm list and the uploaded sounds, as the
// profiles reach the ring, the dropdown and the sounds list.
type profileRig struct {
	t *testing.T
	d *daemon
	b *webBackend
	c *alarmCtl
}

func newProfileRig(t *testing.T) *profileRig {
	t.Helper()
	dir := t.TempDir()
	cfg, err := config.Load(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	d := &daemon{log: log, cfg: cfg, face: &face{}, out: output.New(log), fw: &firmware{}, statePath: filepath.Join(dir, "state.json"),
		modelsDir: t.TempDir(), ents: esphome.NewEntities()}
	// the wake word model the saved config names (every save goes through
	// setActiveWakeWords)
	if man, err1 := os.ReadFile("../../models/okay_nabu.json"); err1 == nil {
		if tfl, err2 := os.ReadFile("../../models/okay_nabu.tflite"); err2 == nil {
			os.WriteFile(filepath.Join(d.modelsDir, "okay_nabu.json"), man, 0o600)
			os.WriteFile(filepath.Join(d.modelsDir, "okay_nabu.tflite"), tfl, 0o600)
			d.allModels, _ = wake.LoadDir(d.modelsDir)
		}
	}
	if len(d.allModels) == 0 {
		t.Skip("no wake word model in ../../models")
	}
	if err := d.setActiveWakeWords([]string{"okay_nabu"}); err != nil {
		t.Fatal(err)
	}
	d.alarms = newAlarmCtl(d, filepath.Join(dir, "alarms.json"))
	t.Cleanup(d.alarms.copies.Close)
	d.sat = &esphome.VoiceSatellite{}
	wx := &weather{log: log, cfg: cfg}
	d.wx = wx
	tk := newTimeKeeper(log, cfg, d.statePath)
	d.dlna = &dlnaCtl{d: d}
	if err := d.ents.Add(append(d.buildPeripherals(), d.chimeEntity(), d.alarmProfileEntity(), wx.entitySelect())...); err != nil {
		t.Fatal(err)
	}
	if err := d.alarms.Set(alarms.List{{ID: "a", Time: "07:00", Days: []int{0, 1, 2, 3, 4, 5, 6}, On: true, Label: "Work"}}); err != nil {
		t.Fatal(err)
	}
	r := &profileRig{t: t, d: d, b: &webBackend{d: d, tk: tk}, c: d.alarms}
	t.Cleanup(func() { d.stopRinging() })
	return r
}

// upload stores data as an uploaded sound and gives its id.
func (r *profileRig) upload(name string, data []byte) string {
	r.t.Helper()
	return entryID(mustUpload(r.t, r.c.copies, name, data))
}

// setProfiles saves the config with these profiles (no default).
func (r *profileRig) setProfiles(ps ...config.AlarmProfile) {
	r.t.Helper()
	c := r.d.cfg.Get()
	c.Voice.AlarmProfiles, c.Voice.AlarmProfile = ps, ""
	if err := r.b.ApplyConfig(c); err != nil {
		r.t.Fatal(err)
	}
}

// The web UI's save (POST /api/config) with profiles: stored with their ids,
// shown in the Home Assistant dropdown; a wrong list is refused and changes
// nothing; a profile an alarm uses can't go.
func TestApplyConfigProfiles(t *testing.T) {
	r := newProfileRig(t)
	mp3 := mustRead(filepath.Join("..", "..", "internal", "output", "testdata", "tone44s2.mp3"))
	sound := r.upload("wake.mp3", mp3)
	r.setProfiles(config.AlarmProfile{Name: "Music", Sound: "upload:" + sound, Volume: 40}, config.AlarmProfile{Name: "Quiet"})
	v := r.d.cfg.Get().Voice
	if len(v.AlarmProfiles) != 2 || !alarms.ProfileID(v.AlarmProfiles[0].ID) || v.AlarmProfiles[0].Volume != 40 || v.AlarmProfile != "" {
		t.Fatalf("stored %+v", v)
	}
	sel := r.d.profiles.sel
	if sel == nil || sel.ObjectID != "alarm_profile" || sel.Category != esphome.CategoryConfig ||
		strings.Join(sel.Options, "|") != "None|Music|Quiet" || sel.Get() != "None" {
		t.Fatalf("dropdown: %+v %v %q", sel, sel.Options, sel.Get())
	}
	// the default, chosen in the dropdown: saved at once, shown
	sel.OnCommand("music")
	if id := r.d.cfg.Get().Voice.AlarmProfile; id != v.AlarmProfiles[0].ID || sel.Get() != "Music" {
		t.Errorf("default %q after the command, dropdown %q", id, sel.Get())
	}
	// a renamed profile: the options follow, the state shows the new name
	renamed := append([]config.AlarmProfile(nil), v.AlarmProfiles...)
	renamed[0].Name = "Soft music"
	r.setProfiles(renamed[1:]...)
	r.d.cfg.Update(func(x *config.Config) { // the default names the renamed one: the save keeps it
		x.Voice.AlarmProfiles, x.Voice.AlarmProfile = renamed, renamed[0].ID
	})
	c := r.d.cfg.Get()
	if err := r.b.ApplyConfig(c); err != nil {
		t.Fatal(err)
	}
	if strings.Join(sel.Options, "|") != "None|Soft music|Quiet" || sel.Get() != "Soft music" {
		t.Errorf("after a rename: %v %q", sel.Options, sel.Get())
	}
	// the default removed: the dropdown shows None (the default cleared first:
	// a save that drops the default names it, and is refused)
	sel.OnCommand("None")
	r.setProfiles(renamed[1])
	if sel.Get() != "None" || r.d.cfg.Get().Voice.AlarmProfile != "" {
		t.Errorf("after the default went: %q %q", sel.Get(), r.d.cfg.Get().Voice.AlarmProfile)
	}

	// a wrong list is refused and changes nothing
	c = r.d.cfg.Get()
	c.Voice.AlarmProfiles = []config.AlarmProfile{{Name: "A"}, {Name: "a"}}
	if err := r.b.ApplyConfig(c); err == nil || !strings.Contains(err.Error(), "the name \"a\" is taken") {
		t.Errorf("a duplicate name: %v", err)
	}
	c.Voice.AlarmProfiles = []config.AlarmProfile{{Name: "A", Sound: "upload:0123456789abcdef"}}
	if err := r.b.ApplyConfig(c); err == nil || !strings.Contains(err.Error(), "no such upload") {
		t.Errorf("a missing upload: %v", err)
	}
	c.Voice.AlarmProfiles, c.Voice.AlarmProfile = nil, "abc123"
	if err := r.b.ApplyConfig(c); err == nil || !strings.Contains(err.Error(), "default profile \"abc123\"") {
		t.Errorf("a default naming nothing: %v", err)
	}
	if got := r.d.cfg.Get(); len(got.Voice.AlarmProfiles) != 1 || got.Voice.AlarmProfiles[0].Name != "Quiet" {
		t.Errorf("a refused save changed the profiles: %+v", got.Voice.AlarmProfiles)
	}

	// a profile an alarm uses can't go: the alarm's time says which
	r.setProfiles(config.AlarmProfile{Name: "Quiet"}, config.AlarmProfile{Name: "Music", Sound: "upload:" + sound, Volume: 40})
	v = r.d.cfg.Get().Voice
	if err := r.c.Set(alarms.List{{ID: "a", Time: "07:00", Days: []int{0, 1, 2, 3, 4, 5, 6}, On: true, Label: "Work", Profile: v.AlarmProfiles[1].ID}}); err != nil {
		t.Fatal(err)
	}
	c = r.d.cfg.Get()
	c.Voice.AlarmProfiles = c.Voice.AlarmProfiles[:1]
	if err := r.b.ApplyConfig(c); err == nil || !strings.Contains(err.Error(), "the alarms at 07:00") {
		t.Errorf("deleting a used profile: %v", err)
	}
	if got := r.d.cfg.Get(); len(got.Voice.AlarmProfiles) != 2 {
		t.Errorf("the profile went anyway: %+v", got.Voice.AlarmProfiles)
	}
	// the alarm off it: the profile goes
	if err := r.c.Set(alarms.List{{ID: "a", Time: "07:00", Days: []int{0, 1, 2, 3, 4, 5, 6}, On: true, Label: "Work"}}); err != nil {
		t.Fatal(err)
	}
	r.setProfiles(config.AlarmProfile{Name: "Quiet"})

	// GET /api/config carries them (a copy: the caller may edit its list);
	// GET /api/alarms the alarm's field
	c = r.b.Config()
	if len(c.Voice.AlarmProfiles) != 1 || c.Voice.AlarmProfiles[0].Name != "Quiet" {
		t.Errorf("Config(): %+v", c.Voice)
	}
	c.Voice.AlarmProfiles[0].Name = "edited"
	if r.b.Config().Voice.AlarmProfiles[0].Name != "Quiet" {
		t.Error("Config() shares its profile list with the store")
	}
	if l := r.c.List(); l[0].Profile != "" {
		t.Errorf("the alarm's profile field: %+v", l[0])
	}
}

// Saving alarms: the profile an alarm names must exist; "none" and ""
// are fine. A voice-set alarm (set_alarm) keeps its profile like its sound.
func TestAlarmSetProfile(t *testing.T) {
	c := testAlarmCtl(t, nil)
	c.d.cfg.Update(func(x *config.Config) { x.Voice.AlarmProfiles = []config.AlarmProfile{{ID: "abc123", Name: "Morning"}} })
	mk := func(p string) alarms.List {
		return alarms.List{{ID: "a", Time: "07:00", On: true, Profile: p}}
	}
	for _, p := range []string{"abc123", alarms.ProfileNone, ""} {
		if err := c.Set(mk(p)); err != nil {
			t.Errorf("profile %q: %v", p, err)
		}
	}
	if err := c.Set(mk("abc124")); err == nil || !strings.Contains(err.Error(), `alarm 1: profile "abc124": no such profile`) {
		t.Errorf("a missing profile: %v", err)
	}
	if err := c.Set(mk("nope")); err == nil || !strings.Contains(err.Error(), `profile "nope"`) {
		t.Errorf("a bad shape: %v", err)
	}
	l, err := setAlarm(c.List(), "07:00", "daily", "work")
	if err != nil || l[0].Profile != "" {
		t.Errorf("setAlarm kept the profile: %+v %v", l, err)
	}
	l, _ = setAlarm(c.List(), "08:00", "daily", "")
	if l[1].Profile != "" {
		t.Errorf("a new alarm starts on the default profile: %+v", l[1])
	}
}

// waitSilent: the ring has ended.
func (d *daemon) waitSilent() {
	for deadline := time.Now().Add(2 * time.Second); d.ringingAlarm() != "" && time.Now().Before(deadline); {
		time.Sleep(5 * time.Millisecond)
	}
}

// The ring uses the resolved sound, fade and volume: the ramp's target is
// the profile's volume (its start scaled with it), the tune is the profile's,
// and the speech layer says the profile's clip at its interval. Without a
// profile it is the ring as it was.
func TestRingUsesProfile(t *testing.T) {
	quickSpeech(t, time.Hour, 100*time.Millisecond) // no clip in this test (the delay): the ring is read, not heard
	c := testAlarmCtl(t, alarms.List{{ID: "a", Time: "07:00", Days: []int{0, 1, 2, 3, 4, 5, 6}, On: true}})
	c.copies = newAlarmCopies(filepath.Join(filepath.Dir(c.path), alarmCopyDir), c.d.log, nil)
	d := c.d
	var logs syncBuffer
	d.log = slog.New(slog.NewTextHandler(&logs, nil))
	d.out, d.face = output.New(d.log), &face{}
	clip := entryID(mustUpload(t, c.copies, "good morning.wav", wavTone(48000, 660, 0.2, 0.5)))
	day := 24 * time.Hour
	ramp := func() *rampSource {
		t.Helper()
		d.mu.Lock()
		stage := d.alarmStage
		d.mu.Unlock()
		if stage == nil {
			t.Fatal("nothing rings")
		}
		return stage.src.(*rampSource)
	}
	// ringAt: what the tick does at that time (the second before arms the clock)
	ringAt := func(at time.Time) {
		t.Helper()
		c.due(at.Add(-time.Second))
		logs.reset()
		c.tick(at)
		ramp()
	}
	stop := func() {
		d.stopRinging()
		d.waitSilent()
	}

	// no profile: the clock's sound, the quick ramp to full
	ringAt(alarmAt(7, 0))
	if r := ramp(); r.to != 1 || r.total != int64(30*output.Rate*output.Channels) {
		t.Errorf("the quick ramp: to %v total %d", r.to, r.total)
	}
	if line := logs.last("alarm: built-in sound"); !strings.Contains(line, "sound=gentle") || strings.Contains(logs.last("alarm ringing"), "profile=") {
		t.Errorf("no profile: %q / %q", line, logs.last("alarm ringing"))
	}
	if id, every := d.speechFor("a"); id != "" || every != 0 {
		t.Errorf("speech without a profile and a default: %q every %v", id, every)
	}
	stop()

	// a default profile with everything set
	d.cfg.Update(func(x *config.Config) {
		x.Voice.AlarmProfiles = []config.AlarmProfile{{ID: "abc123", Name: "Morning", Sound: "classic", Fade: 1, Speech: "upload:" + clip, SpeechEvery: 45, Volume: 40}}
		x.Voice.AlarmProfile = "abc123"
	})
	ringAt(alarmAt(7, 0).Add(day))
	r := ramp()
	if r.to != 0.4 || r.total != int64(60*output.Rate*output.Channels) {
		t.Errorf("the profile's fade and volume: to %v total %d", r.to, r.total)
	}
	if line := logs.last("alarm: built-in sound"); !strings.Contains(line, "sound=classic") {
		t.Errorf("the profile's sound: %q", line)
	}
	if line := logs.last("alarm ringing"); !strings.Contains(line, "profile=Morning") {
		t.Errorf("the ring's log names the profile: %q", line)
	}
	if id, every := d.speechFor("a"); id != clip || every != 45*time.Second {
		t.Errorf("the profile's speech: %q every %v", id, every)
	}
	// the ramp (a fade-in: from 2 % squared) starts and ends at the profile's
	// share of the clock's volume
	if start, end := r.gain(0)*r.to, r.gain(r.total-1)*r.to; start > 0.0081 || end < 0.3999 {
		t.Errorf("ramp %v .. %v (to %v)", start, end, r.to)
	}
	stop()

	// the alarm's own sound and "off" beat the profile; its volume stays
	c.mu.Lock()
	c.list[0].Sound, c.list[0].Speech = "urgent", alarms.SpeechOff
	c.mu.Unlock()
	ringAt(alarmAt(7, 0).Add(2 * day))
	if line := logs.last("alarm: built-in sound"); !strings.Contains(line, "sound=urgent") {
		t.Errorf("the alarm's own sound: %q", line)
	}
	if ramp().to != 0.4 {
		t.Error("the volume changed with the alarm's own sound")
	}
	if id, _ := d.speechFor("a"); id != "" {
		t.Errorf(`"off" on the alarm beats the profile's speech: %q`, id)
	}
	stop()

	// the alarm's chosen profile is gone: it rings without one, said once
	c.mu.Lock()
	c.list[0].Sound, c.list[0].Speech, c.list[0].Profile = "", "", "zzzzzz"
	c.mu.Unlock()
	ringAt(alarmAt(7, 0).Add(3 * day))
	if line := logs.last("alarm: built-in sound"); !strings.Contains(line, "sound=gentle") || ramp().to != 1 {
		t.Errorf("a gone profile: %q to %v", line, ramp().to)
	}
	if n := strings.Count(logs.b.String(), "profile is gone"); n != 1 || !strings.Contains(logs.last("profile is gone"), "zzzzzz") {
		t.Errorf("the gone profile is logged %d times: %q", n, logs.last("profile is gone"))
	}
	if id, _ := d.speechFor("a"); id != "" {
		t.Errorf("speech with a gone profile: %q", id)
	}
	stop()
}

// Volume 100 is the ramp as it was, sample for sample: the gain is the old
// formula and after the ramp the samples are untouched (a multiply by 1).
func TestRampVolumeFullUnchanged(t *testing.T) {
	r := newRamp(constSource{}, 0, 100)
	buf := make([]float32, r.total+100)
	r.Read(buf)
	for _, i := range []int64{0, 1, r.total / 3, r.total / 2, r.total - 1, r.total, r.total + 99} {
		want := float32(1)
		if i < r.total {
			want = 0.25 + 0.75*(float32(i)/float32(r.total))
		}
		if buf[i] != want {
			t.Errorf("sample %d: %v, want %v (bit for bit)", i, buf[i], want)
		}
	}
	// 0 means the full volume too; past 100 as well
	for _, vol := range []int{0, 100, 150} {
		if r := newRamp(constSource{}, 1, vol); r.to != 1 || r.volume() != 1 {
			t.Errorf("volume %d: to %v", vol, r.to)
		}
	}
	if r := newRamp(constSource{}, 1, 25); r.to != 0.25 || r.volume() != 0.25 {
		t.Errorf("volume 25: to %v", r.to)
	}
	// a profile's volume: the same ramp scaled, and the target held after it
	r = newRamp(constSource{}, 0, 40)
	buf = make([]float32, r.total+100)
	r.Read(buf)
	for _, i := range []int64{0, r.total / 2, r.total - 1} {
		if want := r.gain(i) * r.to; buf[i] != want {
			t.Errorf("volume 40, sample %d: %v, want %v", i, buf[i], want)
		}
	}
	if buf[r.total] != 0.4 || buf[r.total+99] != 0.4 {
		t.Errorf("volume 40 after the ramp: %v %v, want 0.4", buf[r.total], buf[r.total+99])
	}
}

// Deleting an upload an audio profile uses (as its sound or speech) is
// refused with the profile's name, and the sounds list names the profile;
// once the profile lets it go, it goes.
func TestSoundDeleteProfileInUse(t *testing.T) {
	r := newProfileRig(t)
	mp3 := mustRead(filepath.Join("..", "..", "internal", "output", "testdata", "tone44s2.mp3"))
	sound := r.upload("wake.mp3", mp3)
	clip := r.upload("good morning.wav", wavTone(48000, 660, 0.2, 0.5))
	r.setProfiles(config.AlarmProfile{Name: "Music", Sound: "upload:" + sound, Speech: "upload:" + clip})
	c := r.c.copies
	if err := c.delete(sound); !errors.Is(err, errSoundInUse) || !strings.Contains(err.Error(), "the profile Music") {
		t.Errorf("delete a profile's sound: %v", err)
	}
	if err := r.c.deleteSound(clip); !errors.Is(err, errSoundInUse) || !strings.Contains(err.Error(), "the profile Music") {
		t.Errorf("delete a profile's speech: %v", err)
	}
	if _, ok := c.uploadFile(sound); !ok {
		t.Error("a refused delete removed the file")
	}
	// the sounds list says so, beside the alarms' times
	if err := r.c.Set(alarms.List{{ID: "a", Time: "07:00", On: true, Speech: "upload:" + clip}}); err != nil {
		t.Fatal(err)
	}
	by := map[string]map[string]any{}
	for _, e := range c.sounds()["sounds"].([]map[string]any) {
		by[e["name"].(string)] = e
	}
	if e := by["wake.mp3"]; strings.Join(e["used_by"].([]string), ",") != "" || strings.Join(e["used_by_profiles"].([]string), ",") != "Music" {
		t.Errorf("wake.mp3: used_by %v, used_by_profiles %v", e["used_by"], e["used_by_profiles"])
	}
	if e := by["good morning.wav"]; strings.Join(e["used_by"].([]string), ",") != "07:00" || strings.Join(e["used_by_profiles"].([]string), ",") != "Music" {
		t.Errorf("good morning.wav: used_by %v, used_by_profiles %v", e["used_by"], e["used_by_profiles"])
	}
	if err := c.delete(clip); !errors.Is(err, errSoundInUse) || !strings.Contains(err.Error(), "07:00 and the profile Music") {
		t.Errorf("used both ways: %v", err)
	}
	// the profile changes its mind: the sound goes (the clip stays: the alarm speaks it)
	r.setProfiles(config.AlarmProfile{Name: "Music", Speech: "upload:" + clip})
	if err := c.delete(sound); err != nil {
		t.Fatalf("delete after the profile changed: %v", err)
	}
	if err := c.delete(clip); !errors.Is(err, errSoundInUse) || !strings.Contains(err.Error(), "07:00") {
		t.Errorf("still spoken by an alarm: %v", err)
	}
	r.setProfiles()
	r.d.cfg.Update(func(x *config.Config) { x.Voice.AlarmSpeech = "upload:" + clip })
	if err := r.c.deleteSound(clip); !errors.Is(err, errSoundInUse) || !strings.Contains(err.Error(), "default") {
		t.Errorf("the default speech: %v", err)
	}
}

// A profile's usb: sound gets its music copy like an alarm's: wanted after
// the save, gone when the profile goes.
func TestCopiesFollowProfiles(t *testing.T) {
	c := newTestCopies(t, newFakeDrive(t))
	c.sync(alarms.List{})
	if len(c.wanted) != 0 {
		t.Fatalf("wanted %v without alarms", c.wanted)
	}
	// the callback the daemon wires (newAlarmCtl)
	cfg, err := config.Load(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	c.profileList = func() []config.AlarmProfile { return cfg.Get().Voice.AlarmProfiles }
	cfg.Update(func(x *config.Config) {
		x.Voice.AlarmProfiles = []config.AlarmProfile{{ID: "abc123", Name: "A", Sound: "usb:/a.mp3"}}
	})
	c.sync(alarms.List{})
	if _, ok := c.wanted["usb:/a.mp3"]; !ok {
		t.Error("the profile's usb: sound is not wanted")
	}
	waitState(t, c, "usb:/a.mp3", copyReady)
	cfg.Update(func(x *config.Config) { x.Voice.AlarmProfiles = nil })
	c.sync(alarms.List{})
	if _, ok := c.wanted["usb:/a.mp3"]; ok || c.tracks["usb:/a.mp3"] != nil {
		t.Error("the copy is still wanted after the profile went")
	}
}

// The "Alarm profile" dropdown in Home Assistant: None and the names, the
// default as its state, a command saves the default; the options follow the
// saved list. set_alarm_profile picks an alarm's profile by label or time;
// list_alarms names each alarm's profile.
func TestHAAlarmProfile(t *testing.T) {
	r := newProfileRig(t)
	d := r.d
	action := func(name string) *esphome.Action {
		t.Helper()
		for _, a := range d.alarmActions() {
			if a.Name == name {
				return a
			}
		}
		t.Fatalf("no action %q", name)
		return nil
	}
	run := func(a *esphome.Action, args map[string]any) (any, error) {
		t.Helper()
		call, err := esphome.NewCall(args)
		if err != nil {
			t.Fatal(err)
		}
		return a.Run(call)
	}
	// the action is declared with the alarm actions: alarm (label or time)
	// and profile, both text
	set := action("set_alarm_profile")
	if len(set.Args) != 2 || set.Args[0].Name != "alarm" || set.Args[1].Name != "profile" || set.Args[1].Type != esphome.ArgString {
		t.Errorf("set_alarm_profile's arguments: %+v", set.Args)
	}
	mp3 := mustRead(filepath.Join("..", "..", "internal", "output", "testdata", "tone44s2.mp3"))
	r.setProfiles(config.AlarmProfile{Name: "Morning", Sound: "upload:" + r.upload("wake.mp3", mp3), Volume: 40}, config.AlarmProfile{Name: "Quiet"})
	v := d.cfg.Get().Voice
	morning, quiet := v.AlarmProfiles[0].ID, v.AlarmProfiles[1].ID
	for _, tc := range []struct {
		alarm, profile, want string
	}{
		{"work", "morning", morning}, // the label, the name: any case
		{"07:00", " Quiet ", quiet},  // the time, the name trimmed
		{"Work", "None", alarms.ProfileNone},
		{"Work", "", ""}, // the default
	} {
		if _, err := run(set, map[string]any{"alarm": tc.alarm, "profile": tc.profile}); err != nil {
			t.Fatalf("set_alarm_profile %q %q: %v", tc.alarm, tc.profile, err)
		}
		if l := r.c.List(); l[0].Profile != tc.want || l[0].Label != "Work" || l[0].Sound != "" || len(l[0].Days) != 7 {
			t.Errorf("%q %q: the alarm is %+v, want profile %q and the rest as it was", tc.alarm, tc.profile, l[0], tc.want)
		}
	}
	for _, tc := range []struct{ alarm, profile, want string }{
		{"08:00", "morning", `no alarm "08:00"`},
		{"work", "evening", `no profile "evening"`},
	} {
		if _, err := run(set, map[string]any{"alarm": tc.alarm, "profile": tc.profile}); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%q %q: %v, want %q", tc.alarm, tc.profile, err, tc.want)
		}
	}
	if l := r.c.List(); l[0].Profile != "" {
		t.Errorf("a refused call changed the alarm: %+v", l[0])
	}
	// list_alarms: the profile's name beside each alarm's, and the default's
	if _, err := run(set, map[string]any{"alarm": "work", "profile": "morning"}); err != nil {
		t.Fatal(err)
	}
	d.cfg.Update(func(x *config.Config) { x.Voice.AlarmProfile = quiet })
	d.alarmProfileSync()
	m, err := run(action("list_alarms"), nil)
	if err != nil {
		t.Fatal(err)
	}
	out := m.(map[string]any)
	if out["default_profile"] != "Quiet" {
		t.Errorf("default_profile %v", out["default_profile"])
	}
	if a := out["alarms"].([]map[string]any)[0]; a["profile"] != morning || a["profile_name"] != "Morning" || a["time"] != "07:00" || a["label"] != "Work" {
		t.Errorf("list_alarms: %v", a)
	}

	// the dropdown: None and the names, the default as its state
	sel := d.profiles.sel
	if sel.Get() != "Quiet" || strings.Join(sel.Options, "|") != "None|Morning|Quiet" {
		t.Errorf("dropdown: %q %v", sel.Get(), sel.Options)
	}
	sel.OnCommand("None")
	if d.cfg.Get().Voice.AlarmProfile != "" || sel.Get() != "None" {
		t.Errorf("None: default %q, dropdown %q", d.cfg.Get().Voice.AlarmProfile, sel.Get())
	}
	sel.OnCommand("MORNING")
	if d.cfg.Get().Voice.AlarmProfile != morning || sel.Get() != "Morning" {
		t.Errorf("MORNING: default %q, dropdown %q", d.cfg.Get().Voice.AlarmProfile, sel.Get())
	}
	sel.OnCommand("no such profile")
	if d.cfg.Get().Voice.AlarmProfile != morning || sel.Get() != "Morning" {
		t.Errorf("an unknown option changed the default: %q", sel.Get())
	}
	// the same choice again writes nothing (config.json's mtime)
	p := d.cfg.Path
	old := time.Unix(1_000_000_000, 0)
	os.Chtimes(p, old, old)
	sel.OnCommand("Morning")
	if fi, _ := os.Stat(p); !fi.ModTime().Equal(old) {
		t.Error("the same default was written again")
	}
	// the config saved with a new profile (the kept ones by their ids: the
	// alarm still names Morning's): the options follow
	r.setProfiles(v.AlarmProfiles[0], v.AlarmProfiles[1], config.AlarmProfile{Name: "Loud"})
	if strings.Join(sel.Options, "|") != "None|Morning|Quiet|Loud" {
		t.Errorf("options after a save: %v", sel.Options)
	}
	// without the dropdown (a daemon that never built it): nothing to sync
	d.profiles.sel = nil
	d.alarmProfilesChanged()
}
