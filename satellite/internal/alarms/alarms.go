// Package alarms holds the clock's own alarms: what they are, when each rings
// next, and the file they are kept in. The ringing itself is clockd's.
package alarms

import (
	"bytes"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Max is how many alarms a clock keeps.
const Max = 10

// The seconds between the starts of two speech clips over a ringing alarm
// (Alarm.SpeechEvery, config Voice.AlarmSpeechEvery).
const (
	SpeechEveryMin = 20
	SpeechEveryMax = 600
)

// SpeechOff is Alarm.Speech for an alarm that says nothing, whatever the
// clock's default.
const SpeechOff = "off"

// ProfileNone is Alarm.Profile for an alarm that uses no audio profile
// (config AlarmProfile), whatever the clock's default one.
const ProfileNone = "none"

// ProfileID reports whether id has the shape of a profile's id: 6 lowercase
// letters and digits, made by the clock (config newProfileID).
func ProfileID(id string) bool {
	if len(id) != 6 {
		return false
	}
	for _, c := range []byte(id) {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z') {
			return false
		}
	}
	return true
}

// Alarm is one alarm. Days empty = rings once (then turns itself off).
type Alarm struct {
	ID      string `json:"id"`
	Time    string `json:"time"`           // "HH:MM", 24 h, local time
	Days    []int  `json:"days,omitempty"` // 0 = Sunday ... 6 = Saturday
	On      bool   `json:"on"`
	Label   string `json:"label,omitempty"`
	Sound   string `json:"sound,omitempty"` // a timer sound name, "fm:91.2" (the FM radio), "usb:/Music/song.mp3" (a file on the USB drive) or "upload:<id>" (an uploaded sound, web UI); "" = the clock's timer sound
	Sunrise bool   `json:"sunrise,omitempty"`
	// Speech is a spoken clip played over the sound every SpeechEvery
	// seconds while the alarm rings (cmd/clockd/alarmspeech.go):
	// "upload:<id>" (an uploaded sound; the TTS cache stores its clips the
	// same way), "off" (none for this alarm) or "" = the clock's default
	// (config Voice.AlarmSpeech).
	Speech string `json:"speech,omitempty"`
	// SpeechEvery is the seconds between the starts of two clips
	// (SpeechEveryMin-SpeechEveryMax); 0 = the clock's default.
	SpeechEvery int `json:"speech_every,omitempty"`
	Fade        int `json:"fade,omitempty"` // minutes the sound fades in from near silence (1-3); 0 = the quick 30 s ramp
	// Profile is the audio profile the alarm rings with (config
	// AlarmProfiles; resolved at ring time, cmd/clockd/alarmprofile.go):
	// a profile's id, ProfileNone ("none": no profile, whatever the clock's
	// default) or "" = the clock's default profile. The alarm's own Sound,
	// Fade, Speech and SpeechEvery win over the profile's.
	Profile string `json:"profile,omitempty"`
	// Skip is a day ("2006-01-02") the alarm does not ring on: "skip the next
	// one" (a past day is harmless and just never matches again)
	Skip string `json:"skip,omitempty"`
}

// HM is the alarm's hour and minute.
func (a Alarm) HM() (h, m int, err error) {
	hs, ms, ok := strings.Cut(a.Time, ":")
	if !ok || len(hs) == 0 || len(hs) > 2 || len(ms) != 2 {
		return 0, 0, fmt.Errorf("time %q: want HH:MM", a.Time)
	}
	h, e1 := strconv.Atoi(hs)
	m, e2 := strconv.Atoi(ms)
	if e1 != nil || e2 != nil || h < 0 || h > 23 || m < 0 || m > 59 {
		return 0, 0, fmt.Errorf("time %q: want HH:MM", a.Time)
	}
	return h, m, nil
}

// Repeats reports whether the alarm rings on chosen days (not once).
func (a Alarm) Repeats() bool { return len(a.Days) > 0 }

func (a Alarm) onDay(w time.Weekday) bool {
	if len(a.Days) == 0 {
		return true
	}
	for _, d := range a.Days {
		if time.Weekday(d) == w {
			return true
		}
	}
	return false
}

// Next is the first time after t the alarm rings, in t's location (a skipped
// day left out); zero when it is off or invalid.
func (a Alarm) Next(t time.Time) time.Time {
	h, m, err := a.HM()
	if !a.On || err != nil {
		return time.Time{}
	}
	y, mo, d := t.Date()
	for i := 0; i <= 14; i++ { // two weeks: a weekly alarm with its next day skipped
		c := time.Date(y, mo, d+i, h, m, 0, 0, t.Location())
		if c.After(t) && a.onDay(c.Weekday()) && c.Format(time.DateOnly) != a.Skip {
			return c
		}
	}
	return time.Time{}
}

// SkipNext: the alarm with its next ring after t skipped (skip false: with
// no day skipped).
func (a Alarm) SkipNext(t time.Time, skip bool) Alarm {
	a.Skip = ""
	if skip {
		if n := a.Next(t); !n.IsZero() {
			a.Skip = n.Format(time.DateOnly)
		}
	}
	return a
}

// Skipping reports whether a coming ring (today or later, as of t) is skipped.
func (a Alarm) Skipping(t time.Time) bool {
	return a.Skip != "" && a.Skip >= t.Format(time.DateOnly)
}

// List is all of a clock's alarms.
type List []Alarm

// Next is the alarm that rings first after t.
func (l List) Next(t time.Time) (time.Time, Alarm, bool) {
	var best time.Time
	var which Alarm
	for _, a := range l {
		if n := a.Next(t); !n.IsZero() && (best.IsZero() || n.Before(best)) {
			best, which = n, a
		}
	}
	return best, which, !best.IsZero()
}

// AnyOn reports whether an alarm is switched on.
func (l List) AnyOn() bool {
	for _, a := range l {
		if a.On {
			return true
		}
	}
	return false
}

// RadioHz is the station of an FM radio alarm sound ("fm:91.2" -> 91200000
// Hz, on the 100 kHz raster, 76-108 MHz: Japan's band included).
func RadioHz(sound string) (int, bool) {
	s, ok := strings.CutPrefix(sound, "fm:")
	if !ok {
		return 0, false
	}
	f, err := strconv.ParseFloat(s, 64)
	if err != nil || f < 76 || f > 108 {
		return 0, false
	}
	return int(f*10+0.5) * 100_000, true
}

// UploadID reports whether id is an uploaded sound's (web UI): 16 lowercase
// hex digits, the name of its file in the alarm music directory.
func UploadID(id string) bool {
	if len(id) != 16 || strings.ToLower(id) != id {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

// UploadIDOf is the id in an uploaded sound's name ("upload:<id>"); false
// for any other sound.
func UploadIDOf(sound string) (string, bool) {
	id, ok := strings.CutPrefix(sound, "upload:")
	return id, ok && UploadID(id)
}

// Clean checks a list from the web UI or Home Assistant: valid times and
// days, ids given to new alarms, days sorted and unique, at most Max. An
// uploaded sound must have the "upload:<id>" shape; whether that upload
// exists is for clockd to say (it knows the directory).
func (l List) Clean(sounds map[string]bool) (List, error) {
	if len(l) > Max {
		return nil, fmt.Errorf("at most %d alarms", Max)
	}
	out := make(List, 0, len(l))
	ids := map[string]bool{}
	for i, a := range l {
		if _, _, err := a.HM(); err != nil {
			return nil, fmt.Errorf("alarm %d: %w", i+1, err)
		}
		h, m, _ := a.HM()
		a.Time = fmt.Sprintf("%02d:%02d", h, m)
		seen := map[int]bool{}
		var days []int
		for _, d := range a.Days {
			if d < 0 || d > 6 {
				return nil, fmt.Errorf("alarm %d: day %d (want 0-6, Sunday = 0)", i+1, d)
			}
			if !seen[d] {
				seen[d] = true
				days = append(days, d)
			}
		}
		sort.Ints(days)
		a.Days = days
		if len([]rune(a.Label)) > 40 {
			return nil, fmt.Errorf("alarm %d: label longer than 40 characters", i+1)
		}
		if hz, radio := RadioHz(a.Sound); radio {
			a.Sound = fmt.Sprintf("fm:%.1f", float64(hz)/1e6)
		} else if p, usb := strings.CutPrefix(a.Sound, "usb:"); usb {
			if !strings.HasPrefix(p, "/") || len(p) > 1024 || strings.ContainsRune(p, 0) {
				return nil, fmt.Errorf("alarm %d: sound %q: want a file on the USB drive such as usb:/Music/song.mp3", i+1, a.Sound)
			}
		} else if strings.HasPrefix(a.Sound, "fm:") {
			return nil, fmt.Errorf("alarm %d: sound %q: want an FM frequency such as fm:91.2", i+1, a.Sound)
		} else if _, up := strings.CutPrefix(a.Sound, "upload:"); up {
			if _, ok := UploadIDOf(a.Sound); !ok {
				return nil, fmt.Errorf("alarm %d: sound %q: want upload:<id> with the id the sounds list gives", i+1, a.Sound)
			}
		} else if a.Sound != "" && sounds != nil && !sounds[a.Sound] {
			return nil, fmt.Errorf("alarm %d: unknown sound %q", i+1, a.Sound)
		}
		if a.Fade < 0 || a.Fade > 3 {
			return nil, fmt.Errorf("alarm %d: fade-in %d minutes (want 0-3)", i+1, a.Fade)
		}
		// the profile: none, "" (the clock's default) or an id; whether that
		// profile exists is for clockd to say (it knows the config)
		if a.Profile != "" && a.Profile != ProfileNone && !ProfileID(a.Profile) {
			return nil, fmt.Errorf("alarm %d: profile %q: want a profile's id, %s, or nothing for the clock's default", i+1, a.Profile, ProfileNone)
		}
		// the speech over the sound: "off", or an uploaded clip of the
		// "upload:<id>" shape (whether that upload exists is clockd's call)
		if a.Speech != "" && a.Speech != SpeechOff {
			if _, ok := UploadIDOf(a.Speech); !ok {
				return nil, fmt.Errorf("alarm %d: speech %q: want %s or upload:<id> with the id the sounds list gives", i+1, a.Speech, SpeechOff)
			}
		}
		if e := a.SpeechEvery; e != 0 && (e < SpeechEveryMin || e > SpeechEveryMax) {
			return nil, fmt.Errorf("alarm %d: speech interval %d seconds (want %d-%d)", i+1, e, SpeechEveryMin, SpeechEveryMax)
		}
		if _, err := time.Parse(time.DateOnly, a.Skip); a.Skip != "" && err != nil {
			return nil, fmt.Errorf("alarm %d: skip %q: want a date such as 2026-11-24", i+1, a.Skip)
		}
		if a.ID == "" || ids[a.ID] || len(a.ID) > 32 {
			a.ID = newID(ids)
		}
		ids[a.ID] = true
		out = append(out, a)
	}
	return out, nil
}

func newID(taken map[string]bool) string {
	for n := time.Now().UnixNano(); ; n++ {
		id := strconv.FormatInt(n%1e9, 36)
		if !taken[id] {
			return id
		}
	}
}

// Load reads the alarms file; a missing file is an empty list.
func Load(path string) (List, error) {
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return List{}, nil
	}
	if err != nil {
		return nil, err
	}
	var l List
	if err := json.Unmarshal(data, &l); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return l, nil
}

// Save writes the list durably (data synced before the rename: UBIFS can
// otherwise leave a zero-byte file after a power cut). A list that is what
// the file already holds is not written again (each write is on the flash).
func Save(path string, l List) error {
	if l == nil {
		l = List{}
	}
	data, _ := json.MarshalIndent(l, "", "  ")
	data = append(data, '\n')
	if cur, err := os.ReadFile(path); err == nil && bytes.Equal(cur, data) {
		return nil
	}
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
