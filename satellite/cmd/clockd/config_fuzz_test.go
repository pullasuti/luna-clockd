package main

import (
	"encoding/hex"
	"encoding/json"
	"fmt"
	"math"
	"runtime"
	"strings"
	"testing"
	"time"

	"lenovo-satellite/internal/alarms"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/haapi"
	"lenovo-satellite/internal/timesync"
)

// The web API's POST /api/config body: whatever the backend accepts is
// within every documented limit, passes the backend's own checks again on
// the next save (a stored setting that would fail an unrelated later
// save would be a trap), and no body makes it panic. The rig needs the
// wake word model (newProfileRig skips without it); DLNA is forced off so
// no fuzzed input starts a network server.
func FuzzApplyConfigJSON(f *testing.F) {
	f.Add([]byte(`{}`))
	f.Add([]byte(`{"time_source":"ntp","ntp_server":"pool.example.org","ntp_interval_minutes":15,"wake_words":["okay_nabu"],"display":{"brightness":16,"scroll_ms":80},"voice":{"mic_gain_db":24,"stop_cutoff":0.9,"snooze_minutes":0},"leds":{"brightness":0},"night":{"sunset_offset":-180,"dark_level":50}}`))
	f.Add([]byte(`{"wake_words":["okay_nabu"],"voice":{"mic_gain_db":25}}`))
	f.Add([]byte(`{"wake_words":["okay_nabu","hey_jarvis","stop"],"chime":{"volume":9}}`))
	f.Add([]byte(`{"wake_words":["nope"],"night":{"enabled":true,"start":"25:00"}}`))
	f.Add([]byte(`{"wake_words":["okay_nabu"],"voice":{"alarm_profiles":[{"name":"A","volume":0,"fade":3},{"name":"a"}],"alarm_profile":"abc123"}}`))
	f.Add([]byte(`{"wake_words":["okay_nabu"],"ha_api":{"url":"http://ha.example:8123/","tls_fingerprint":"ab:cdef:00:00:00:00:00:00:00:00:00:00:00:00:00:00:00:00:00:00:00:00:00:00:00:00:00:00:00:00"},"timezone":"Europe/Helsinki"}`))
	f.Add([]byte(`{"wake_words":["okay_nabu"],"voice":{"mic_gain_db":1e308,"alarm_speech_every":0,"alarm_repeats":5},"sendspin":{"delay_ms":1000},"dnd":{"schedule":"times","start":"00:00","end":"23:59"}}`))
	f.Add([]byte(`{"wake_words":"okay_nabu","voice":{"stop_cutoff":true},"display":[]}`))
	f.Add([]byte(`{"wake_words":["okay_nabu"],"voice":{"alarm_profiles":[{"name":"none"}]}}`))
	f.Add([]byte(`{"wake_words":["okay_nabu","okay_nabu"],"voice":{"alarm_speech":"upload:0123456789abcdef"}}`))
	f.Add([]byte(`{"wake_words":["okay_nabu"],"night":{"schedule":"sun","enabled":false,"start":"x"},"voice":{"wake_sensitivity":"very","alarm_sound":"urgent","startup_sound":"","mic_source":"local"},"radio":{"region":"japan","reception":"strong"},"chime":{"quiet":"times","quiet_start":"1:2","quiet_end":"23:59","sound":""},"display":{"ha_lost_hint":"message"},"dlna":{"server":true}}`))
	f.Add([]byte(`{"wake_words":["okay_nabu"],"leds":{"speak_style":"mirror","responding":"#ff0000"}}`))
	f.Add([]byte(`{"wake_words":["okay_nabu"],"leds":{"speak_style":"disco"}}`))
	f.Add([]byte(`{"wake_words":["okay_nabu"],"leds":{"error":"#00ff00","lost":"","setup":"red","hidden_states":["thinking","disco"]}}`))
	f.Add([]byte(`{"wake_words":["okay_nabu"],"leds":{"volume":"cyan","hidden_states":["volume","volume"]}}`))
	f.Add([]byte(`{"wake_words":["okay_nabu"],"leds":{"hidden_states":"thinking","error":5}}`))
	f.Add([]byte(`{"wake_words":["okay_nabu"],"voice":{"wake_custom":true,"wake_thresholds":{"okay_nabu":0.9950000000000001,"hey_jarvis":0.5,"not_installed":0.6}}}`))
	f.Add([]byte(`{"wake_words":["okay_nabu"],"voice":{"wake_custom":false,"wake_thresholds":{"okay_nabu":0.49,"hey_jarvis":0.907,"Bad Name":0.9,"stop":0.9}}}`))
	f.Fuzz(func(t *testing.T, data []byte) {
		// the whole round, rig included, under a time limit: a stuck input is a bug
		fin := make(chan struct{})
		go func() {
			select {
			case <-fin:
			case <-time.After(10 * time.Second):
				buf := make([]byte, 1<<20)
				n := runtime.Stack(buf, true)
				panic(fmt.Sprintf("round stuck after 10 s on %q\n%s", data, buf[:n]))
			}
		}()
		defer close(fin)
		var c config.Config
		if json.Unmarshal(data, &c) != nil {
			t.Skip()
		}
		c.DLNA = config.DLNA{}
		r := newProfileRig(t)
		done := make(chan error, 1)
		go func() { done <- r.b.ApplyConfig(c) }()
		select {
		case err := <-done:
			if err != nil {
				return
			}
		case <-time.After(5 * time.Second): // an input that blocks the save is a bug too
			t.Fatalf("ApplyConfig still running after 5 s: %s", data)
		}
		got := r.d.cfg.Get()
		checkDocumented(t, got)
		if err := r.b.ApplyConfig(got); err != nil {
			t.Errorf("the accepted config is refused on the next save: %v\nconfig %s", err, data)
		}
	})
}

// checkDocumented: the limits the config's comments and the backend's
// error messages name, for every setting that has one.
func checkDocumented(t *testing.T, c config.Config) {
	t.Helper()
	rng := func(name string, v, lo, hi int) {
		if v < lo || v > hi {
			t.Errorf("%s = %d, want %d..%d", name, v, lo, hi)
		}
	}
	oneof := func(name, v string, vals ...string) {
		for _, w := range vals {
			if v == w {
				return
			}
		}
		t.Errorf("%s = %q, want one of %v", name, v, vals)
	}
	clock := func(name, v string) {
		if _, err := parseClock(v); err != nil {
			t.Errorf("%s = %q: %v", name, v, err)
		}
	}
	oneof("time source", c.TimeSource, config.TimeHomeAssistant, config.TimeNTP, config.TimeBoth, config.TimeNone)
	if c.NTPIntervalMinutes < 1 {
		t.Errorf("NTP interval %d", c.NTPIntervalMinutes)
	}
	rng("scroll speed", c.Display.ScrollMs, 80, 2000)
	rng("brightness", c.Display.Brightness, 1, 16)
	rng("brightness minimum", c.Display.BrightnessMin, 1, 16)
	oneof("connection-lost hint", c.Display.HALostHint, "off", "icon", "icon_blink", "small", "message")
	oneof("small digits", c.Display.Indoor, config.IndoorOff, config.IndoorAlternate, config.IndoorOnly)
	rng("LED brightness", c.LEDs.Brightness, 0, 100)
	for _, col := range []string{c.LEDs.Listening, c.LEDs.Thinking, c.LEDs.Responding, c.LEDs.Muted, c.LEDs.Ringing} {
		if !config.ValidColour(col) {
			t.Errorf("LED colour %q", col)
		}
	}
	oneof("LED speaking style", c.LEDs.SpeakStyle, config.SpeakStyleSteps, config.SpeakStyleDots, config.SpeakStyleVoicebox, config.SpeakStyleColumn)
	rng("LED speaking brightness", c.LEDs.SpeakPeak, 10, 100)
	oneof("LED thinking style", c.LEDs.ThinkStyle, config.ThinkStyleComet, config.ThinkStyleScanner)
	oneof("line out channels", c.LineOut.Channels, config.LineOutStereo, config.LineOutMono)
	for name, col := range map[string]string{"error": c.LEDs.Error, "lost": c.LEDs.Lost, "setup": c.LEDs.Setup, "volume": c.LEDs.Volume} {
		if !config.ValidRingColour(col) {
			t.Errorf("ring %s colour %q", name, col)
		}
	}
	if err := config.ValidHiddenStates(c.LEDs.HiddenStates); err != nil {
		t.Error(err)
	}
	if c.Night.Enabled {
		clock("night start", c.Night.Start)
		clock("night end", c.Night.End)
	}
	oneof("night schedule", c.Night.Schedule, "times", "sun")
	rng("sunset offset", c.Night.SunsetOffset, -180, 180)
	rng("sunrise offset", c.Night.SunriseOffset, -180, 180)
	oneof("night display", c.Night.Display, "normal", "dim", "off", "off_dark")
	rng("night display brightness", c.Night.DisplayBrightness, 1, 16)
	oneof("night light", c.Night.NightLight, "none", "on", "dark")
	rng("night light level", c.Night.NightLightLevel, 1, 255)
	rng("night fade", c.Night.FadeMinutes, 0, 60)
	rng("dark level", c.Night.DarkLevel, 1, 50)
	if c.Voice.MicGainDB < -12 || c.Voice.MicGainDB > 24 {
		t.Errorf("mic gain %v dB", c.Voice.MicGainDB)
	}
	if c.Voice.StopCutoff != 0 && (c.Voice.StopCutoff < 0.1 || c.Voice.StopCutoff > 0.9) {
		t.Errorf("stop word threshold %v", c.Voice.StopCutoff)
	}
	if len(c.Voice.WakeThresholds) > config.MaxWakeThresholds {
		t.Errorf("%d custom wake word thresholds", len(c.Voice.WakeThresholds))
	}
	for id, w := range c.Voice.WakeThresholds {
		if !modelID.MatchString(id) || !(w >= config.MinWakeThreshold && w <= config.MaxWakeThreshold) || math.Abs(w-wakeFromSteps(wakeSteps(w))) > wakeNoise {
			t.Errorf("custom wake word threshold %q = %v", id, w)
		}
	}
	if _, ok := alarmSounds[c.Voice.AlarmSound]; !ok && c.Voice.AlarmSound != "" {
		t.Errorf("alarm sound %q", c.Voice.AlarmSound)
	}
	rng("snooze minutes", c.Voice.SnoozeMinutes, 0, 30)
	rng("alarm repeats", c.Voice.AlarmRepeats, 0, config.MaxAlarmRepeats)
	rng("alarm speech interval", c.Voice.AlarmSpeechEvery, alarms.SpeechEveryMin, alarms.SpeechEveryMax)
	if _, ok := wakeSensitivity[c.Voice.WakeSensitivity]; !ok && c.Voice.WakeSensitivity != "" {
		t.Errorf("wake sensitivity %q", c.Voice.WakeSensitivity)
	}
	oneof("microphone source", c.Voice.MicSource, "", "webrtc", "vendor", "local")
	if _, ok := tuneByID(c.Voice.StartupSound); !ok && c.Voice.StartupSound != "" {
		t.Errorf("startup sound %q", c.Voice.StartupSound)
	}
	if len(c.Voice.AlarmProfiles) > config.MaxAlarmProfiles {
		t.Errorf("%d alarm profiles", len(c.Voice.AlarmProfiles))
	}
	if _, err := config.CleanProfiles(c.Voice.AlarmProfiles, alarmSoundNames()); err != nil {
		t.Errorf("alarm profiles: %v", err)
	}
	if c.Voice.AlarmProfile != "" {
		if _, ok := c.Voice.Profile(c.Voice.AlarmProfile); !ok {
			t.Errorf("default alarm profile %q is not one of the profiles", c.Voice.AlarmProfile)
		}
	}
	if c.Chime.Sound != "" {
		if _, ok := chimeByID(c.Chime.Sound); !ok {
			t.Errorf("chime %q", c.Chime.Sound)
		}
	}
	oneof("chime quiet", c.Chime.Quiet, "night", "times", "none")
	rng("chime volume", c.Chime.Volume, 10, 100)
	clock("chime quiet start", c.Chime.QuietStart)
	clock("chime quiet end", c.Chime.QuietEnd)
	rng("sendspin delay", c.Sendspin.DelayMs, 0, 1000)
	switch c.DND.Schedule {
	case "", "none", "night":
	case "times":
		clock("do not disturb start", c.DND.Start)
		clock("do not disturb end", c.DND.End)
	default:
		t.Errorf("do not disturb schedule %q", c.DND.Schedule)
	}
	oneof("radio region", c.Radio.Region, "", "europe", "americas", "japan")
	oneof("radio reception", c.Radio.Reception, "", "normal", "weak", "strong")
	if len(c.WakeWords) < 1 || len(c.WakeWords) > 2 {
		t.Errorf("wake words %v", c.WakeWords)
	}
	if c.Timezone != "" {
		if _, err := timesync.LoadZone(c.Timezone); err != nil {
			t.Errorf("timezone %q: %v", c.Timezone, err)
		}
	}
	if c.HA.URL != "" {
		if _, err := haapi.ValidateURL(c.HA.URL, c.HA.AllowHTTP); err != nil {
			t.Errorf("HA url %q: %v", c.HA.URL, err)
		}
	}
	if c.HA.TLSFingerprint != "" {
		if b, err := hex.DecodeString(c.HA.TLSFingerprint); err != nil || len(b) != 32 {
			t.Errorf("certificate fingerprint %q", c.HA.TLSFingerprint)
		}
	}
	if strings.Contains(c.HA.TLSFingerprint, ":") || c.HA.URL != strings.TrimRight(strings.TrimSpace(c.HA.URL), "/") {
		t.Errorf("HA url %q / fingerprint %q not normalised", c.HA.URL, c.HA.TLSFingerprint)
	}
}
