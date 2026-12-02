package main

// Alarm audio profiles: named sets of what a ringing alarm plays with — a
// sound, a fade-in, a spoken clip and its interval, a volume — kept in the
// config (config Voice.AlarmProfiles, at most eight) with one of them the
// clock's default (Voice.AlarmProfile). An alarm without its own choice
// (alarms.Alarm Profile "") rings with the default profile, one that names a
// profile rings with it, "none" rings without any. What plays is worked out
// at ring time from the alarm and the config as they are then
// (resolveAlarmAudio), so an edited profile reaches every alarm that uses
// it without touching the alarm list: for each field the alarm's own
// explicit value wins (Sound, Fade, Speech including "off", SpeechEvery),
// else the profile's, else what an alarm rang with before profiles (the
// clock's timer sound, its default speech, the quick ramp, full volume). A
// profile gone after an alarm chose it is no profile, logged once at the
// ring. Timers ring as they always did. The ring's volume is the profile's:
// the ramp's target, its start scaled with it, and the spoken clip's level
// relative to it (alarmspeech.go).
//
// Home Assistant: the "Alarm profile" dropdown (alarm_profile) is the default
// profile, None or one of the names; a command saves it (config.json, once:
// a user action). Its options follow the profile list; a changed list makes
// HA reconnect to read it, like the radio's station list (radioha.go). The
// action set_alarm_profile picks an alarm's profile by the alarm's label or
// time (as delete_alarm names one). The web UI saves profiles with the
// config (POST /api/config: alarmProfileSettings checks them for it).
//
// Flash writes: profiles live in config.json, written only on a user change
// through the config Store, which skips unchanged content.

import (
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"sync"

	esphome "github.com/ygelfand/go-esphome-device"

	"lenovo-satellite/internal/alarms"
	"lenovo-satellite/internal/config"
)

// alarmAudio is what the ring of one alarm plays with, resolved
// (resolveAlarmAudio): what ring() and the speech layer take.
type alarmAudio struct {
	sound       string // a timer sound name, "fm:", "usb:" or "upload:"; "" = the clock's timer sound
	fade        int    // minutes the sound fades in (0 = the quick ramp)
	speech      string // "upload:<id>", "off" or "" (nothing)
	speechEvery int    // seconds between clips (0 = the clock's default)
	volume      int    // percent of the clock's volume the ring ramps up to
	profile     string // the profile's name ("" = none)
	gone        bool   // the alarm's own profile is gone: it rings without one
}

// resolveAlarmAudio is what the alarm plays with as the config is now: the
// profile it chose, else the default one ("none": neither); then the alarm's
// own Sound, Fade, Speech and SpeechEvery win over the profile's, and what
// neither sets is what every alarm rang with before profiles. Timers never
// come here (they ring with ring("", "", ...)).
func resolveAlarmAudio(a alarms.Alarm, v config.Voice) alarmAudio {
	out := alarmAudio{speech: v.AlarmSpeech, speechEvery: v.AlarmSpeechEvery, volume: 100}
	var sound string
	id := a.Profile
	if id == "" {
		id = v.AlarmProfile
	}
	if p, ok := v.Profile(id); ok {
		out.profile = p.Name
		sound, out.fade, out.speech = p.Sound, p.Fade, p.Speech
		if p.SpeechEvery != 0 {
			out.speechEvery = p.SpeechEvery // 0: the clock's default interval
		}
		if p.Volume != 0 {
			out.volume = p.Volume
		}
	} else if a.Profile != "" && a.Profile != alarms.ProfileNone {
		out.gone = true // its own profile was deleted: no profile, not the default
	}
	if a.Sound != "" {
		sound = a.Sound
	}
	if a.Fade != 0 {
		out.fade = a.Fade
	}
	if a.Speech != "" {
		out.speech = a.Speech
	}
	if a.SpeechEvery != 0 {
		out.speechEvery = a.SpeechEvery
	}
	if sound == "" {
		sound = v.AlarmSound
	}
	out.sound = sound
	return out
}

// alarmProfileSettings checks the audio profiles for the web backend's
// ApplyConfig and gives the ones without an id theirs: the list as
// config.CleanProfiles has it (names, ranges, sound shapes; a timer sound
// by name from sounds), every upload a sound or speech names one that
// exists (hasUpload nil = not checked, as for an alarm's), the default one
// of them, and no profile an alarm still names gone (the alarm times say
// which). l is the clock's alarm list; nothing is checked without one.
func alarmProfileSettings(v *config.Voice, sounds map[string]bool, hasUpload func(string) bool, l alarms.List) error {
	p, err := config.CleanProfiles(v.AlarmProfiles, sounds)
	if err != nil {
		return err
	}
	for _, x := range p {
		for _, u := range []struct{ what, s string }{{"sound", x.Sound}, {"speech", x.Speech}} {
			if id, ok := alarms.UploadIDOf(u.s); ok && hasUpload != nil && !hasUpload(id) {
				return fmt.Errorf("profile %q: %s %q: no such upload (deleted?)", x.Name, u.what, u.s)
			}
		}
	}
	if id := v.AlarmProfile; id != "" && !slices.ContainsFunc(p, func(x config.AlarmProfile) bool { return x.ID == id }) {
		return fmt.Errorf("default profile %q: no such profile", id)
	}
	var times []string
	for _, a := range l {
		if a.Profile != "" && a.Profile != alarms.ProfileNone && !slices.ContainsFunc(p, func(x config.AlarmProfile) bool { return x.ID == a.Profile }) {
			times = append(times, a.Time)
		}
	}
	if len(times) > 0 {
		return fmt.Errorf("the alarms at %s use a profile that is gone (give them another profile first)", strings.Join(times, ", "))
	}
	v.AlarmProfiles = p
	return nil
}

// ---- Home Assistant ----

// profileNoneOption is the dropdown's entry for "no default profile" (a
// select option can't be empty).
const profileNoneOption = "None"

// profileSelect is the "Alarm profile" dropdown and the options it last
// had (a change makes HA reconnect to read them).
type profileSelect struct {
	mu   sync.Mutex
	sel  *esphome.Select
	opts []string
}

// alarmProfileOptions: None, then the profile names in their order.
func alarmProfileOptions(v config.Voice) []string {
	opts := []string{profileNoneOption}
	for _, p := range v.AlarmProfiles {
		opts = append(opts, p.Name)
	}
	return opts
}

// alarmProfileOption is the dropdown's state for the config: the default
// profile's name, else None.
func alarmProfileOption(v config.Voice) string {
	if p, ok := v.Profile(v.AlarmProfile); ok {
		return p.Name
	}
	return profileNoneOption
}

// profileNamed is the id of the profile called name (any case), as a
// dropdown option or an action's argument gives it.
func profileNamed(v config.Voice, name string) (string, bool) {
	name = strings.TrimSpace(name)
	for _, p := range v.AlarmProfiles {
		if strings.EqualFold(p.Name, name) {
			return p.ID, true
		}
	}
	return "", false
}

// alarmProfileEntity is the "Alarm profile" dropdown in Home Assistant: the
// clock's default profile, None without one. A command saves the default at
// once (a user action; config.json is not rewritten for the same choice).
// alarmProfilesChanged keeps the options on the saved list.
func (d *daemon) alarmProfileEntity() *esphome.Select {
	v := d.cfg.Get().Voice
	sel := &esphome.Select{
		Base:    esphome.Base{ObjectID: "alarm_profile", Name: "Alarm profile", Category: esphome.CategoryConfig, Icon: "mdi:alarm-note"},
		Options: alarmProfileOptions(v),
		OnCommand: func(s string) {
			v := d.cfg.Get().Voice
			id := ""
			if s != profileNoneOption {
				var ok bool
				if id, ok = profileNamed(v, s); !ok {
					d.log.Warn("alarm profile from Home Assistant: no such profile", "profile", s)
					d.alarmProfileSync()
					return
				}
			}
			if err := d.cfg.Update(func(c *config.Config) { c.Voice.AlarmProfile = id }); err != nil {
				d.log.Warn("alarm profile: not saved", "err", err)
			}
			d.log.Info("default alarm profile set from Home Assistant", "profile", s)
			d.alarmProfileSync()
		},
	}
	sel.Set(alarmProfileOption(v))
	d.profiles.mu.Lock()
	d.profiles.sel, d.profiles.opts = sel, sel.Options
	d.profiles.mu.Unlock()
	return sel
}

// alarmProfileSync shows the default profile in the dropdown.
func (d *daemon) alarmProfileSync() {
	d.profiles.mu.Lock()
	sel := d.profiles.sel
	d.profiles.mu.Unlock()
	if sel != nil {
		if v := alarmProfileOption(d.cfg.Get().Voice); sel.Get() != v {
			sel.Set(v)
		}
	}
}

// alarmProfilesChanged: the config was saved. The dropdown's state and
// options follow the profile list, and when the options changed HA
// reconnects to read them (between voice turns; during one it sees them at
// its next reconnect). The music copies follow the profiles' usb: sounds
// (alarmCopies.sync reads the list).
func (d *daemon) alarmProfilesChanged() {
	opts := alarmProfileOptions(d.cfg.Get().Voice)
	d.profiles.mu.Lock()
	sel, same := d.profiles.sel, slices.Equal(opts, d.profiles.opts)
	if sel != nil {
		d.profiles.opts = opts
	}
	d.profiles.mu.Unlock()
	d.alarmProfileSync()
	if d.alarms != nil {
		d.alarms.copies.sync(d.alarms.List())
	}
	if sel == nil || same {
		return
	}
	sel.SetOptions(opts)
	d.mu.Lock()
	idle := d.st == stIdle
	d.mu.Unlock()
	if idle && d.esp != nil {
		d.log.Info("alarm profiles: new list, Home Assistant reconnects to read it", "profiles", len(opts)-1)
		d.esp.Reconnect()
	}
}

// setAlarmProfile picks an alarm's profile: profile is a profile's name (any
// case), "none" (no profile for this alarm, whatever the default) or ""
// (the clock's default). The alarm is named as delete_alarm names one: its
// label, else its time. The list is a copy; the changed alarm keeps the rest.
func setAlarmProfile(l alarms.List, v config.Voice, alarm, profile string) (alarms.List, error) {
	i := findAlarm(l, alarm)
	if i < 0 {
		return nil, fmt.Errorf("no alarm %q (give its label or HH:MM)", alarm)
	}
	var id string
	switch p := strings.TrimSpace(profile); {
	case p == "":
	case strings.EqualFold(p, alarms.ProfileNone):
		id = alarms.ProfileNone
	default:
		var ok bool
		if id, ok = profileNamed(v, p); !ok {
			return nil, fmt.Errorf("no profile %q (give its name, none, or nothing for the default)", profile)
		}
	}
	l = append(alarms.List{}, l...)
	l[i].Profile = id
	return l, nil
}

// alarmListJSON is the alarm list as list_alarms answers it: each alarm as
// its JSON, with the name of its profile ("profile_name") when it has one.
func alarmListJSON(l alarms.List, v config.Voice) []map[string]any {
	out := make([]map[string]any, 0, len(l))
	for _, a := range l {
		m := map[string]any{}
		if b, err := json.Marshal(a); err == nil {
			_ = json.Unmarshal(b, &m)
		}
		if p, ok := v.Profile(a.Profile); ok {
			m["profile_name"] = p.Name
		}
		out = append(out, m)
	}
	return out
}
