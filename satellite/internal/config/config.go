// Package config holds clockd's user settings (/data/local/clockd/config.json).
// Missing fields keep their defaults; the file is rewritten with all fields so
// it doubles as documentation.
package config

import (
	"bytes"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"unicode"
	"unicode/utf8"

	"lenovo-satellite/internal/alarms"
	"lenovo-satellite/internal/board"
)

// Time sources.
const (
	TimeHomeAssistant = "homeassistant" // GetTimeRequest over the ESPHome API (default)
	TimeNTP           = "ntp"           // SNTP from NTPServer only
	TimeBoth          = "both"          // NTP when reachable, Home Assistant as well
	TimeNone          = "none"          // leave the system clock alone
)

type Config struct {
	// TimeSource selects where the clock gets its time. No source ever
	// contacts the internet unless the user points NTPServer at it.
	TimeSource string `json:"time_source"`
	// NTPServer is host or host:port of a user-chosen NTP server (for example the
	// LAN router or the Home Assistant host). Empty disables NTP.
	NTPServer string `json:"ntp_server"`
	// NTPIntervalMinutes is how often to poll NTPServer.
	NTPIntervalMinutes int `json:"ntp_interval_minutes"`
	// Timezone is an IANA name ("Europe/Helsinki"). Empty uses the one Home
	// Assistant reports (cached in state for offline boots).
	Timezone string `json:"timezone"`
	// WakeWords are the active model ids.
	WakeWords []string `json:"wake_words"`
	// WeatherEntity is a Home Assistant weather entity (e.g. "weather.home")
	// shown on the clock face. Empty = no weather.
	WeatherEntity string `json:"weather_entity"`
	// Display settings for the LED clock face.
	Display Display `json:"display"`
	// Voice satellite behaviour.
	Voice Voice `json:"voice"`
	// LEDs: the four status LEDs above the display.
	LEDs LEDs `json:"leds"`
	// Night is the daily night period.
	Night Night `json:"night"`
	// Chime: the hourly chime.
	Chime Chime `json:"chime"`
	// Sendspin player (Music Assistant multi-room audio).
	Sendspin Sendspin `json:"sendspin"`
	// HA is the optional Home Assistant REST API access (entity pickers). The
	// token itself is stored separately (ha_token, mode 0600).
	HA HAAPI `json:"ha_api"`
	// Bluetooth: the optional BLE proxy for Home Assistant (cmd/clockd/bluetooth.go).
	Bluetooth Bluetooth `json:"bluetooth"`
	// DLNA: the USB drive as a media server, the clock as a renderer
	// (cmd/clockd/dlna.go). Both off by default: UPnP has no authentication.
	DLNA DLNA `json:"dlna"`
	// Radio: the FM radio from an RTL-SDR stick (cmd/clockd/radio.go).
	Radio Radio `json:"radio"`
	// DND: do not disturb (cmd/clockd/dnd.go).
	DND DND `json:"dnd"`
	// LineOut: the Echo Dot 2's 3.5 mm jack (internal/output/dot.go), the
	// clock has none.
	LineOut LineOut `json:"line_out"`
	// UpdateCheck lets clockd ask the project's GitHub releases once a day
	// whether a newer version exists (cmd/clockd/onlineupdate.go). Off by
	// default: it is the only internet access clockd has.
	UpdateCheck bool `json:"update_check"`
	// UpdateInHA shows a newer release found by UpdateCheck in Home Assistant's
	// firmware update entity, which can then install it (cmd/clockd/firmware.go).
	// Off by default: HA's voice setup wizard installs any update it sees.
	UpdateInHA bool `json:"update_ha"`
	// Label is the user's own name for this device ("Living room"), as the
	// clock picker and the page title show it; "" = none, the friendly name
	// is used. Not the device name (state.json), which Home Assistant and
	// mDNS identify the device by: that one never changes. ValidLabel on a
	// save; it rides in the picker's mDNS TXT record (cmd/clockd/peers.go).
	Label string `json:"label"`
}

// LineOut is how the Echo Dot 2 plays through its jack.
type LineOut struct {
	// Channels: LineOutStereo (the default: left and right as they are) or
	// LineOutMono (both mixed into each side, for a single-speaker dock
	// that takes the left channel only).
	Channels string `json:"channels"`
}

// The line out's channel choices (LineOut.Channels).
const (
	LineOutStereo = "stereo"
	LineOutMono   = "mono"
)

// ValidLineOutChannels reports whether s is a channel choice of the line out.
func ValidLineOutChannels(s string) bool { return s == LineOutStereo || s == LineOutMono }

// DLNA switches the two UPnP/DLNA devices.
type DLNA struct {
	Server   bool `json:"server"`
	Renderer bool `json:"renderer"`
}

// DND silences what the clock sounds on its own (the hourly chime, the wake
// sound, Home Assistant's announcements, the startup tune), never alarms or
// timers. Schedule: "none" (only by hand), "night" (while night mode is on)
// or "times" (Start to End, "HH:MM"; "" = none).
type DND struct {
	Schedule string `json:"schedule"`
	Start    string `json:"start"`
	End      string `json:"end"`
}

type Radio struct {
	// Region: "europe" (87.5-108 MHz, 50 us de-emphasis: most of the world),
	// "americas" (87.5-108 MHz, 75 us: also South Korea) or "japan" (76-95
	// MHz, 50 us). "" = europe.
	Region string `json:"region"`
	// Reception: "normal", "weak" (more tuner gain, for far-off stations) or
	// "strong" (less, next to a transmitter). "" = normal.
	Reception string `json:"reception"`
}

// Bluetooth is the BLE advertisement proxy. Default off: the radio shares its
// antenna with Wi-Fi, so it runs only when asked for.
type Bluetooth struct {
	// Proxy forwards nearby BLE advertisements to Home Assistant (passive
	// scanning while HA subscribes).
	Proxy bool `json:"proxy"`
}

type Voice struct {
	WakeSound bool `json:"wake_sound"` // chime after the wake word
	// NoSpeechBeep: the error beep (and red LED flash) when Home Assistant
	// recognised no speech after the wake word ("stt-no-text-recognized").
	// Off keeps that case silent, which suits a very sensitive wake word at
	// night; other errors always beep.
	NoSpeechBeep bool `json:"no_speech_beep"`
	// WakeVote: with several clocks around, the one that heard the wake word
	// best answers (claims over UDP 6054 to the clocks found by mDNS)
	WakeVote bool `json:"wake_vote"`
	StopWord bool `json:"stop_word"` // "stop" ends speech, announcements, media and timers
	// MicGainDB is a digital gain on the microphone (after the vendor AEC),
	// -12..+24 dB. It affects the wake word, the stop word and what HA hears.
	MicGainDB float64 `json:"mic_gain_db"`
	// StopCutoff is the stop word's score threshold (0 = DefaultStopCutoff).
	// The model's own 0.5 missed most real attempts (they peaked at 0.35-0.46).
	StopCutoff float64 `json:"stop_cutoff"`
	// AlarmSound is the timer ringing pattern: "gentle" (default), "classic",
	// "urgent" or "chime".
	AlarmSound string `json:"alarm_sound"`
	// SnoozeMinutes is how long a snoozed alarm waits (0 = 10).
	SnoozeMinutes int `json:"snooze_minutes"`
	// AlarmRepeats is how many times an alarm nobody stops or snoozes rings
	// again after its 5 minutes, each after the snooze length (0 = once; at
	// most MaxAlarmRepeats). Timers from Home Assistant ring once.
	AlarmRepeats int `json:"alarm_repeats"`
	// AlarmSpeech is the spoken clip played over a ringing alarm's sound
	// every AlarmSpeechEvery seconds, for alarms that don't say otherwise
	// (alarms.Alarm Speech and SpeechEvery; cmd/clockd/alarmspeech.go): ""
	// (none) or "upload:<id>", an uploaded sound.
	AlarmSpeech string `json:"alarm_speech"`
	// AlarmSpeechEvery is the seconds between the starts of two clips
	// (alarms.SpeechEveryMin-SpeechEveryMax; 0 = DefaultAlarmSpeechEvery).
	AlarmSpeechEvery int `json:"alarm_speech_every"`
	// AlarmProfiles are the named alarm audio profiles (AlarmProfile), at
	// most MaxAlarmProfiles, in the user's order; AlarmProfile is the id of
	// the default one ("" = none). An alarm without its own choice
	// (alarms.Alarm Profile) rings with the default profile: what it plays
	// is resolved at ring time (cmd/clockd/alarmprofile.go).
	AlarmProfiles []AlarmProfile `json:"alarm_profiles"`
	AlarmProfile  string         `json:"alarm_profile"`
	// WakeSensitivity: "slight" (the model's cutoff, default), "moderate", "very".
	WakeSensitivity string `json:"wake_sensitivity"`
	// WakeEasierPlaying: one sensitivity step easier while the clock plays sound
	// (music, announcements, a ringing timer): the echo canceller dims the voice then.
	// With music playing it also turns the music down for a few seconds when a
	// wake word score starts to rise (clockd: dipFloor), for the second try.
	WakeEasierPlaying bool `json:"wake_easier_playing"`
	// WakeCustom: the entries in WakeThresholds replace the sensitivity's
	// threshold for their wake word, in both directions (stricter or looser
	// than the built-in value). Off (the default): the built-in values; the
	// entries are kept but unused. cmd/clockd/wakesens.go decides.
	WakeCustom bool `json:"wake_custom"`
	// WakeThresholds: wake word model id -> threshold, MinWakeThreshold to
	// MaxWakeThreshold in WakeThresholdStep steps, at most MaxWakeThresholds
	// entries (checked when a config is saved). A removed model drops its
	// entry. The map is replaced under the store's lock and never edited in
	// place: the mic thread holds the copy an earlier Get() returned.
	WakeThresholds map[string]float64 `json:"wake_thresholds"`
	// WakeMinLevelDB: a wake word score that reaches its threshold is ignored
	// when the microphones heard less than this, in dBFS before any
	// processing (the loudest 50 ms of the last second; cmd/clockd/wakefloor.go).
	// 0 = no floor (the default), else MinWakeLevelDB..0. It does not apply
	// while the clock plays sound, nor on the vendor's microphone source.
	WakeMinLevelDB float64 `json:"wake_min_level_db"`
	// StartupSound is the tune played once after power-up ("" = none; ids in
	// cmd/clockd/startup.go). Default: our own rising chord.
	StartupSound string `json:"startup_sound"`
	// MicSource: "webrtc" (raw microphones + our build of the open WebRTC audio
	// processing; the default) or "vendor" (iot_audio_capture, as shipped; also
	// the fallback); cmd/clockd/micsource.go. "local" (LocalVQE, disabled in
	// v0.84.3) is read as "webrtc".
	MicSource string `json:"mic_source"`
	// MicNull: the two-mic echo null in front of the echo
	// canceller, while the clock plays (internal/localmic/null.go).
	MicNull bool `json:"mic_null"`

	// Shush: while music plays, the master volume drops the closer a hand
	// comes (the proximity sensor), and restores when it leaves.
	Shush bool `json:"shush"`
	// AttemptClips: save a short clip of what the microphone heard with
	// every wake word / stop word detection and near miss (Recent attempts
	// in the web UI gets a play button; the newest few dozen are kept in
	// <state>/clips).
	AttemptClips bool `json:"attempt_clips"`
	// ShowExchange: the Echo Dot 2's front page shows the last voice turn,
	// what Home Assistant heard and what it answered (cmd/clockd/hero.go). The
	// texts are kept in memory only; off, clockd keeps none of them at all.
	ShowExchange bool `json:"show_exchange"`
	// LogTexts writes what was said and what was answered (STT_END's text,
	// INTENT_END's speech) into the Info log, for debugging voice turns. Off
	// by default: only their length is logged. The log is on the device
	// (the Echo Dot 2 keeps it on flash), so it is the user's choice.
	LogTexts bool `json:"log_texts"`
	// RoomLevel: the "Room sound level" sensor for Home Assistant (dBFS, the
	// mean of the raw microphones over 5 s; cmd/clockd/roomlevel.go). Off by
	// default: a new use of the microphones, so nothing is measured or sent
	// until the user turns it on (here or through the HA switch).
	RoomLevel bool `json:"room_level"`
	// SoundEvents: the "Sound" event for Home Assistant (snoring, water
	// running, a dog barking ...: the soundd helper's classifier on the raw
	// microphones; cmd/clockd/soundevents.go). Off by default, like
	// RoomLevel: nothing is listened for until the user turns it on.
	SoundEvents bool `json:"sound_events"`
}

const DefaultStopCutoff = 0.3

// Custom wake word thresholds (Voice.WakeThresholds, used while
// Voice.WakeCustom is on): the range the web UI offers (scores bunch near 1;
// Voice PE steps 1/255), their grid, and the most entries a config may hold.
const (
	MinWakeThreshold  = 0.50
	MaxWakeThreshold  = 0.995
	WakeThresholdStep = 0.005
	MaxWakeThresholds = 32
)

// MinWakeLevelDB is the lowest wake word level floor (Voice.WakeMinLevelDB)
// a config may hold: below it nothing a microphone hears is quieter.
const MinWakeLevelDB = -80

// MaxAlarmRepeats is the most re-rings an unanswered alarm may have
// (Voice.AlarmRepeats); a file with more (or a negative number) gets the default.
const MaxAlarmRepeats = 5

// DefaultAlarmSpeechEvery is Voice.AlarmSpeechEvery when unset or out of
// range (an old file has no such field).
const DefaultAlarmSpeechEvery = 60

// MaxAlarmProfiles is the most alarm audio profiles a clock keeps.
const MaxAlarmProfiles = 8

// AlarmProfile is a named set of what a ringing alarm plays with, for the
// alarms that choose it or, as the default, for every alarm that doesn't
// say otherwise (Voice.AlarmProfile, alarms.Alarm Profile; resolved at ring
// time in cmd/clockd/alarmprofile.go: an alarm's own Sound, Fade, Speech
// and SpeechEvery win). The fields mean what they mean on an alarm, with
// one difference: a profile's empty Speech says nothing over the sound,
// where an alarm's empty Speech is the clock's default (Voice.AlarmSpeech).
type AlarmProfile struct {
	// ID is 6 lowercase letters and digits, made by the clock when a
	// profile is saved without one (alarms.ProfileID).
	ID string `json:"id"`
	// Name is what the user calls it: 1-30 printable characters, unique
	// (any case); "none" is reserved (alarms.Alarm Profile).
	Name string `json:"name"`
	// Sound is what rings: a timer sound name, "fm:91.2", "usb:/Music/a.mp3"
	// or "upload:<id>" (an uploaded sound); "" = the clock's timer sound.
	Sound string `json:"sound,omitempty"`
	// Fade is the minutes the sound fades in from near silence (1-3); 0 =
	// the quick 30 s ramp.
	Fade int `json:"fade,omitempty"`
	// Speech is the spoken clip over the sound every SpeechEvery seconds:
	// "upload:<id>" or "" (none).
	Speech string `json:"speech,omitempty"`
	// SpeechEvery is the seconds between the starts of two clips
	// (alarms.SpeechEveryMin-SpeechEveryMax); 0 = the clock's default
	// (Voice.AlarmSpeechEvery).
	SpeechEvery int `json:"speech_every,omitempty"`
	// Volume is the percent of the clock's volume the ring ramps up to
	// (10-100; 0 = 100).
	Volume int `json:"volume,omitempty"`
}

// Clean checks a profile as the web UI or a file gives it and normalises
// it: the name trimmed, a sound shaped like an alarm's (Clean there; a
// timer sound by name only when sounds has it, nil = not checked), an
// upload as speech, the ranges, the volume 0 as 100. An id must have the
// clock's shape when there is one (one is given on save otherwise).
func (p AlarmProfile) Clean(sounds map[string]bool) (AlarmProfile, error) {
	p.Name = strings.TrimSpace(p.Name)
	if n := []rune(p.Name); len(n) == 0 || len(n) > 30 || !ProfileNameOK(p.Name) {
		return AlarmProfile{}, fmt.Errorf("name %q: want 1-30 printable characters", p.Name)
	}
	if strings.EqualFold(p.Name, alarms.ProfileNone) {
		return AlarmProfile{}, fmt.Errorf("name %q is reserved (it means no profile)", p.Name)
	}
	if p.ID != "" && !alarms.ProfileID(p.ID) {
		return AlarmProfile{}, fmt.Errorf("id %q: want 6 lowercase letters and digits, or nothing for a new one", p.ID)
	}
	if hz, radio := alarms.RadioHz(p.Sound); radio {
		p.Sound = fmt.Sprintf("fm:%.1f", float64(hz)/1e6)
	} else if path, usb := strings.CutPrefix(p.Sound, "usb:"); usb {
		if !strings.HasPrefix(path, "/") || len(path) > 1024 || strings.ContainsRune(path, 0) {
			return AlarmProfile{}, fmt.Errorf("sound %q: want a file on the USB drive such as usb:/Music/song.mp3", p.Sound)
		}
	} else if strings.HasPrefix(p.Sound, "fm:") {
		return AlarmProfile{}, fmt.Errorf("sound %q: want an FM frequency such as fm:91.2", p.Sound)
	} else if _, up := strings.CutPrefix(p.Sound, "upload:"); up {
		if _, ok := alarms.UploadIDOf(p.Sound); !ok {
			return AlarmProfile{}, fmt.Errorf("sound %q: want upload:<id> with the id the sounds list gives", p.Sound)
		}
	} else if p.Sound != "" && sounds != nil && !sounds[p.Sound] {
		return AlarmProfile{}, fmt.Errorf("unknown sound %q", p.Sound)
	}
	if p.Fade < 0 || p.Fade > 3 {
		return AlarmProfile{}, fmt.Errorf("fade-in %d minutes (want 0-3)", p.Fade)
	}
	if p.Speech != "" {
		if _, ok := alarms.UploadIDOf(p.Speech); !ok {
			return AlarmProfile{}, fmt.Errorf("speech %q: want upload:<id> with the id the sounds list gives, or nothing for none", p.Speech)
		}
	}
	if e := p.SpeechEvery; e != 0 && (e < alarms.SpeechEveryMin || e > alarms.SpeechEveryMax) {
		return AlarmProfile{}, fmt.Errorf("speech interval %d seconds (want %d-%d)", e, alarms.SpeechEveryMin, alarms.SpeechEveryMax)
	}
	if p.Volume != 0 && (p.Volume < 10 || p.Volume > 100) {
		return AlarmProfile{}, fmt.Errorf("volume %d %% (want 10-100, or 0 for 100)", p.Volume)
	}
	if p.Volume == 0 {
		p.Volume = 100
	}
	return p, nil
}

// ProfileNameOK: every rune printable (no control characters).
func ProfileNameOK(s string) bool {
	for _, r := range s {
		if !unicode.IsPrint(r) {
			return false
		}
	}
	return true
}

// CleanProfiles checks a profile list for a save and gives the profiles
// without one their id: at most MaxAlarmProfiles, each one valid
// (AlarmProfile.Clean; sounds as there), ids and names unique (names any
// case). The first wrong one is the error, named by its place.
func CleanProfiles(l []AlarmProfile, sounds map[string]bool) ([]AlarmProfile, error) {
	if len(l) > MaxAlarmProfiles {
		return nil, fmt.Errorf("at most %d profiles", MaxAlarmProfiles)
	}
	var b profileBuilder
	for i, p := range l {
		if err := b.add(p, sounds); err != nil {
			return nil, fmt.Errorf("profile %d: %w", i+1, err)
		}
	}
	if b.out == nil {
		b.out = []AlarmProfile{} // written as [] in the file, not null
	}
	return b.out, nil
}

// loadProfiles reads a file's profiles: a wrong one is dropped (the clock
// must keep working on a hand-edited file) and the rest kept.
func loadProfiles(l []AlarmProfile) []AlarmProfile {
	var b profileBuilder
	for i, p := range l {
		if len(b.out) == MaxAlarmProfiles {
			slog.Warn("config: alarm profiles beyond the maximum dropped", "kept", MaxAlarmProfiles)
			break
		}
		if err := b.add(p, nil); err != nil {
			slog.Warn("config: alarm profile dropped", "profile", i+1, "name", p.Name, "err", err)
		}
	}
	if b.out == nil {
		b.out = []AlarmProfile{}
	}
	return b.out
}

// profileBuilder builds a checked list: each addition is checked against
// the ones already in.
type profileBuilder struct {
	out        []AlarmProfile
	ids, names map[string]bool
}

func (b *profileBuilder) add(p AlarmProfile, sounds map[string]bool) error {
	q, err := p.Clean(sounds)
	if err != nil {
		return err
	}
	if b.ids == nil {
		b.ids, b.names = map[string]bool{}, map[string]bool{}
	}
	if q.ID == "" {
		q.ID = newProfileID(b.ids)
	}
	if b.ids[q.ID] {
		return fmt.Errorf("id %s twice", q.ID)
	}
	if b.names[strings.ToLower(q.Name)] {
		return fmt.Errorf("the name %q is taken (names count any case alike)", q.Name)
	}
	b.ids[q.ID], b.names[strings.ToLower(q.Name)] = true, true
	b.out = append(b.out, q)
	return nil
}

// newProfileID is an id no taken profile has: 6 lowercase letters and
// digits (alarms.ProfileID).
func newProfileID(taken map[string]bool) string {
	const alphabet = "0123456789abcdefghijklmnopqrstuvwxyz"
	for {
		var b [6]byte
		rand.Read(b[:]) // crypto/rand: never fails (the program would stop if it could)
		for i := range b {
			b[i] = alphabet[int(b[i])%len(alphabet)]
		}
		if id := string(b[:]); !taken[id] {
			return id
		}
	}
}

// Profile is the profile with this id.
func (v Voice) Profile(id string) (AlarmProfile, bool) {
	for _, p := range v.AlarmProfiles {
		if p.ID == id {
			return p, true
		}
	}
	return AlarmProfile{}, false
}

// StopThreshold is the effective stop word threshold.
func (v Voice) StopThreshold() float64 {
	if v.StopCutoff <= 0 {
		return DefaultStopCutoff
	}
	return v.StopCutoff
}

// LEDs colours are "classic" (blue/red/yellow/green), "classic_dim",
// "#rrggbb" (all four LEDs) or "" (off). On the Smart Clock with Alexa the
// two classic sets load and save as white and dim white (OneColourLEDs).
type LEDs struct {
	Brightness int    `json:"brightness"` // 0..100 % for all states (0 = LEDs off)
	Animate    bool   `json:"animate"`    // pulse while listening, run while thinking
	Listening  string `json:"listening"`
	Thinking   string `json:"thinking"`   // speech received, waiting for the answer
	Responding string `json:"responding"` // speaking the answer
	Muted      string `json:"muted"`
	Ringing    string `json:"ringing"`
	// SpeakNightLight: the night light pulses with the voice too while the
	// clock speaks (needs Animate).
	SpeakNightLight bool `json:"speak_night_light"`
	// SpeakStyle is how the Echo Dot 2's ring shows the speaking state, from
	// the same voice level the clock's four LEDs follow, each segment fully
	// on or off: "steps" (the default; light from two opposite points, 2, 6
	// or 10 segments), "dots" (every third segment, every other one, all),
	// "voicebox" (two columns of five, top and bottom, as KITT's voice box)
	// or "column" (one column over the whole ring, from the top down both
	// sides). "" is "steps"; the styles before 1.9 (pulse, mirror, arcs) load
	// as their nearest (LegacySpeakStyle). The clock's own LEDs and night
	// light take the same frame whatever it is. Needs Animate.
	SpeakStyle string `json:"speak_style"`
	// SpeakPeak is how bright a lit segment of the speaking styles is, in %
	// of the ring's top with the responding colour (10-100; 0 in an old
	// file: DefaultSpeakPeak). The Echo Dot 2's ring only.
	SpeakPeak int `json:"speak_peak"`
	// ThinkStyle is how the ring shows the thinking state: "comet" (one soft
	// comet going round; the default, "") or "scanner" (a block of two
	// segments sweeping to and fro over the top arc). Needs Animate.
	ThinkStyle string `json:"think_style"`
	// The Echo Dot 2's ring only: the colours of its four states the clock's
	// four LEDs have no setting for, each a "#rrggbb" colour (ValidRingColour:
	// not "", not the classic sets; a file that says nothing else, or nothing,
	// gives the defaults, the colours the ring had before these settings). To
	// have no light in one of them, HiddenStates switches the state off.
	Error string `json:"error"` // the error flash
	Lost  string `json:"lost"`  // Home Assistant unreachable (the clock's face shows its hint)
	Setup string `json:"setup"` // the setup hotspot is on
	// Volume is the colour of the volume cue: the speaker's volume as an arc
	// from the top of the ring, for a moment after the volume changes (the
	// Dot's buttons, the web page, Home Assistant).
	Volume string `json:"volume"`
	// HiddenStates are the ring states that do not light the ring, by the name
	// the status gives them (RingStates); the ring shows what it would if
	// the state were not on. Empty: every state lights it.
	HiddenStates []string `json:"hidden_states"`
}

// The Echo Dot 2's speaking styles (LEDs.SpeakStyle).
const (
	SpeakStyleSteps    = "steps"    // light from two opposite points: 2, 6, 10 segments
	SpeakStyleDots     = "dots"     // every third segment, every other one, all
	SpeakStyleVoicebox = "voicebox" // two columns of five, top and bottom
	SpeakStyleColumn   = "column"   // one column over the whole ring
)

// DefaultSpeakPeak is LEDs.SpeakPeak's default, in %.
const DefaultSpeakPeak = 60

// The ring's thinking styles (LEDs.ThinkStyle).
const (
	ThinkStyleComet   = "comet"
	ThinkStyleScanner = "scanner"
)

// ValidSpeakStyle reports whether s is a speaking style of the ring.
func ValidSpeakStyle(s string) bool {
	switch s {
	case SpeakStyleSteps, SpeakStyleDots, SpeakStyleVoicebox, SpeakStyleColumn:
		return true
	}
	return false
}

// LegacySpeakStyle is the style a speaking style from before 1.9 became:
// the soft styles gave way to stepped ones (each segment on or off). ok is
// false for anything else.
func LegacySpeakStyle(s string) (style string, ok bool) {
	switch s {
	case "pulse": // the whole ring: the one that ends on the whole ring
		return SpeakStyleDots, true
	case "mirror": // from two opposite points
		return SpeakStyleSteps, true
	case "arcs": // the clock's columns
		return SpeakStyleVoicebox, true
	}
	return "", false
}

// ValidThinkStyle reports whether s is a thinking style of the ring.
func ValidThinkStyle(s string) bool { return s == ThinkStyleComet || s == ThinkStyleScanner }

// ValidSpeakPeak reports whether p is a SpeakPeak (in %).
func ValidSpeakPeak(p int) bool { return p >= 10 && p <= 100 }

// SpeakPeakShare is SpeakPeak as a share (0.1-1); one the file never had
// (a config built without Load) is the default.
func (l LEDs) SpeakPeakShare() float64 {
	if !ValidSpeakPeak(l.SpeakPeak) {
		return DefaultSpeakPeak / 100.0
	}
	return float64(l.SpeakPeak) / 100
}

// RingStates are the Echo Dot 2's ring states a setting can switch off, by
// the name the status and the log give them (ledStateName): the ones the
// "Light ring" card has a row for.
var RingStates = [...]string{"listening", "thinking", "speaking", "muted", "ringing", "error", "lost", "setup", "volume"}

// ValidRingState reports whether s is one of RingStates.
func ValidRingState(s string) bool {
	for _, r := range RingStates {
		if r == s {
			return true
		}
	}
	return false
}

// ValidHiddenStates reports whether every name is a ring state.
func ValidHiddenStates(list []string) error {
	for _, s := range list {
		if !ValidRingState(s) {
			return fmt.Errorf("unknown ring state %q", s)
		}
	}
	return nil
}

// ValidRingColour reports whether s is a colour of the ring's own states
// (LEDs.Error, Lost, Setup, Volume): a "#rrggbb" colour. Not "": a save
// through the config API takes that as the default, and those states are
// switched off with HiddenStates, not by a colour.
func ValidRingColour(s string) bool {
	return s != "" && ValidColour(s) && s[0] == '#'
}

// MaxLabelRunes is how long the device label may be (Config.Label).
const MaxLabelRunes = 32

// ValidLabel reports whether s is a device label a save takes (ApplyConfig
// trims it first; Load drops one that fails): at most MaxLabelRunes
// characters, no "=" (the picker's mDNS TXT record is key=value, and the
// usual tools read a second "=" as another pair), and no control or format
// character (U+0000..U+001F, U+007F..U+009F, bidi overrides, zero-width
// spaces: invisible, and a line break would break every TXT listing). The
// limit also keeps "label=<label>" under DNS-SD's 255 bytes per string
// (32 x 4-byte runes). Everything else is fine: any language, digits,
// punctuation, emoji.
func ValidLabel(s string) error {
	if n := utf8.RuneCountInString(s); n > MaxLabelRunes {
		return fmt.Errorf("the device label must be at most %d characters, not %d", MaxLabelRunes, n)
	}
	for _, r := range s {
		switch {
		case r == '=':
			return errors.New("the device label must not contain \"=\"")
		case unicode.IsControl(r) || unicode.Is(unicode.Cf, r):
			return fmt.Errorf("the device label must not contain invisible or control characters (U+%04X)", r)
		}
	}
	return nil
}

// FillRingColours sets the ring's own colours (Error, Lost, Setup, Volume)
// that are unset or not a colour to their defaults: a file from before the
// settings, or a typo in one.
func (l *LEDs) FillRingColours() {
	err, lost, setup, volume := DefaultRingColours()
	for _, c := range []struct {
		v   *string
		def string
	}{{&l.Error, err}, {&l.Lost, lost}, {&l.Setup, setup}, {&l.Volume, volume}} {
		if !ValidRingColour(*c.v) {
			*c.v = c.def
		}
	}
}

// CheckRingColours is the config API's check of the ring's own colours: unset
// ("": a page or a backup that does not know the setting yet) takes the
// default; anything else but a colour is refused.
func (l *LEDs) CheckRingColours() error {
	err, lost, setup, volume := DefaultRingColours()
	for _, c := range []struct {
		name string
		v    *string
		def  string
	}{{"error", &l.Error, err}, {"lost", &l.Lost, lost}, {"setup", &l.Setup, setup}, {"volume", &l.Volume, volume}} {
		switch {
		case *c.v == "":
			*c.v = c.def
		case !ValidRingColour(*c.v):
			return fmt.Errorf("bad ring %s colour %q", c.name, *c.v)
		}
	}
	return nil
}

// Hides reports whether the ring state s (a RingStates name) is switched off.
func (l LEDs) Hides(s string) bool { return listed(l.HiddenStates, s) }

// listed reports whether s is in list.
func listed(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// ValidColour reports whether s is a valid LEDs colour.
func ValidColour(s string) bool {
	switch s {
	case "", "classic", "classic_dim":
		return true
	}
	if len(s) != 7 || s[0] != '#' {
		return false
	}
	for _, c := range s[1:] {
		if !strings.ContainsRune("0123456789abcdefABCDEF", c) {
			return false
		}
	}
	return true
}

type Night struct {
	Enabled bool   `json:"enabled"`
	Start   string `json:"start"` // "HH:MM" local time
	End     string `json:"end"`
	// Schedule: "times" (Start..End) or "sun" (sunset+SunsetOffset ..
	// sunrise+SunriseOffset from Home Assistant's sun.sun; Start..End are the
	// fallback while that is unknown).
	Schedule      string `json:"schedule"`
	SunsetOffset  int    `json:"sunset_offset"`  // minutes, -180..180
	SunriseOffset int    `json:"sunrise_offset"` // minutes, -180..180
	// Display: "normal", "dim" (DisplayBrightness, even above the day's), "off", or
	// "off_dark" (off while the room is dark). Buttons wake it for 10 s.
	Display           string `json:"display"`
	DisplayBrightness int    `json:"display_brightness"` // 1..16
	// DimFollow: "dim" follows the room's light like auto brightness, from the
	// display's BrightnessMin up to DisplayBrightness (the most it gets).
	DimFollow bool `json:"dim_follow"`
	// NightLight: "none", "on", or "dark" (on while the room is dark).
	NightLight      string `json:"night_light"`
	NightLightLevel int    `json:"night_light_level"` // 1..255
	FadeMinutes     int    `json:"fade_minutes"`      // night light and face fade at start/end, 0..60
	// DarkLevel: the room counts as dark below this ambient light % (1..50).
	DarkLevel int `json:"dark_level"`
	// ProximityWake shows a switched-off face when something comes close.
	ProximityWake bool `json:"proximity_wake"`
}

// Chime is the hourly chime (cmd/clockd/chime.go).
type Chime struct {
	// Sound: "" (off) or a chime id from cmd/clockd/chime.go.
	Sound string `json:"sound"`
	// Half also chimes on the half hour, more quietly (ship's bells always do).
	Half bool `json:"half"`
	// Volume is a percentage of the speaker volume, 10..100.
	Volume int `json:"volume"`
	// Quiet: "night" (silent while night mode is on), "times" (silent from
	// QuietStart to QuietEnd) or "none".
	Quiet      string `json:"quiet"`
	QuietStart string `json:"quiet_start"` // "HH:MM"
	QuietEnd   string `json:"quiet_end"`
	// NotWhilePlaying skips a chime while media (music, a sleep sound) plays.
	NotWhilePlaying bool `json:"not_while_playing"`
}

type Sendspin struct {
	Enabled        bool   `json:"enabled"`
	Name           string `json:"name"`             // shown in Music Assistant; empty = the clock's name
	DelayMs        int    `json:"delay_ms"`         // extra delay to line up with other speakers, 0..1000
	ShowNowPlaying bool   `json:"show_now_playing"` // scroll "artist - title" once when a track starts
}

type HAAPI struct {
	URL            string `json:"url"`             // e.g. https://homeassistant.lan:8123
	AllowHTTP      bool   `json:"allow_http"`      // permit plain http (token unencrypted)
	TLSFingerprint string `json:"tls_fingerprint"` // pinned SHA-256 of the server certificate
}

type Display struct {
	Enabled    bool `json:"enabled"`
	Brightness int  `json:"brightness"` // 1..16
	Clock24h   bool `json:"clock_24h"`
	ColonBlink bool `json:"colon_blink"`
	ScrollMs   int  `json:"scroll_ms"` // time per scroll step of text messages
	// AutoBrightness follows the light sensor between BrightnessMin (dark)
	// and Brightness (bright room).
	AutoBrightness bool `json:"auto_brightness"`
	BrightnessMin  int  `json:"brightness_min"` // 1..16
	// Eyes animates a pair of eyes on the big digits while the assistant
	// listens, thinks and speaks.
	Eyes bool `json:"eyes"`
	// StartupAnimation plays the original luna teaser once when clockd starts.
	StartupAnimation bool `json:"startup_animation"`
	// DigitAnim is what the big digits do when the time changes: one of
	// DigitAnims (DigitAnimOff: they simply switch; cmd/clockd/digitanim.go).
	DigitAnim string `json:"digit_anim"`
	// DigitAnimSpeed is the pace of that animation in ms per step: 80-400 in
	// steps of AnimSpeedPass.
	DigitAnimSpeed int `json:"digit_anim_speed"`
	// HALostHint shows that Home Assistant is unreachable: "off", "icon"
	// (warning icon), "icon_blink", "small" ("--" instead of the temperature)
	// or "message" (scrolls "no home assistant" once a minute).
	HALostHint string `json:"ha_lost_hint"`
	// TimerOnFace shows a running voice timer's time left on the small digits
	// in place of the temperature, minutes rounded up as the sleep timer's,
	// the last minute counting seconds; a voice timer wins over the sleep
	// timer (cmd/clockd/face.go).
	TimerOnFace bool `json:"timer_on_face"`
	// TimerTick is the sign that a timer's minutes are counting (the
	// minute count itself changes only once a minute): "minus" (the sign
	// in front of the minutes ticks once a second, default), "blink" (the
	// minutes go out briefly every 2 s), "bar" (the weekday marks shrink as
	// the time runs out) or "off".
	TimerTick string `json:"timer_tick"`
	// Cloth is the colour of the Smart Clock with Alexa's cloth in the web
	// UI's picture of it: "red" (default) or "blue". Other clocks ignore it.
	Cloth string `json:"cloth"`
	// Indoor is what the Smart Clock with Alexa's small digits show: one of
	// "outdoors" (the weather entity's values, default), "alternate" or
	// "indoors", these two with the house symbol lit for IndoorTemp and
	// IndoorHumidity, Home Assistant sensors (either may be empty). Other
	// clocks have no such symbol and ignore all three.
	Indoor         string `json:"indoor"`
	IndoorTemp     string `json:"indoor_temp"`
	IndoorHumidity string `json:"indoor_humidity"`
}

// The choices of Display.Indoor.
const (
	IndoorOff       = "outdoors"
	IndoorAlternate = "alternate"
	IndoorOnly      = "indoors"
)

// The digit-change styles (Display.DigitAnim) as the settings offer them,
// Off first: the clock's face shows them in this order (cmd/clockd/digitanim.go).
const (
	DigitAnimOff    = "off"
	DigitAnimSlide  = "slide"
	DigitAnimGlitch = "glitch"
	DigitAnimMorph  = "morph"
	DigitAnimDraw   = "draw"
	DigitAnimRoll   = "roll"
	DigitAnimFall   = "fall"
	DigitAnimWipe   = "wipe"
	DigitAnimBlink  = "blink"
)

// DigitAnims lists the styles, Off first.
var DigitAnims = []string{DigitAnimOff, DigitAnimSlide, DigitAnimGlitch, DigitAnimMorph, DigitAnimDraw,
	DigitAnimRoll, DigitAnimFall, DigitAnimWipe, DigitAnimBlink}

// ValidDigitAnim reports whether s names a digit-change style.
func ValidDigitAnim(s string) bool {
	for _, a := range DigitAnims {
		if a == s {
			return true
		}
	}
	return false
}

// The pace of a digit-change animation (Display.DigitAnimSpeed), ms per
// step: a whole number of the face's passes (it draws one every
// AnimSpeedPass ms), so that each step is really shown, within
// AnimSpeedMin..AnimSpeedMax.
const (
	AnimSpeedPass    = 40
	AnimSpeedMin     = 80
	AnimSpeedMax     = 400
	DefaultAnimSpeed = 120
)

// ValidAnimSpeed reports whether v is an animation speed as the face uses it.
func ValidAnimSpeed(v int) bool {
	return v >= AnimSpeedMin && v <= AnimSpeedMax && v%AnimSpeedPass == 0
}

// AnimSpeed is v as an animation speed: the unset value (0: a file from
// before the setting) is the default, a value between two passes rounds to
// the nearer, and one out of range is clamped.
func AnimSpeed(v int) int {
	if v <= 0 {
		return DefaultAnimSpeed
	}
	v = (v + AnimSpeedPass/2) / AnimSpeedPass * AnimSpeedPass
	return max(AnimSpeedMin, min(AnimSpeedMax, v))
}

func Defaults() Config {
	return Config{
		TimeSource:         TimeHomeAssistant,
		NTPIntervalMinutes: 60,
		WakeWords:          []string{"okay_nabu"},
		Display:            Display{Enabled: true, Brightness: 10, Clock24h: true, ColonBlink: true, AutoBrightness: true, ScrollMs: 250, BrightnessMin: 1, Eyes: false, StartupAnimation: true, DigitAnim: DigitAnimOff, DigitAnimSpeed: DefaultAnimSpeed, HALostHint: "icon", TimerOnFace: true, TimerTick: "minus", Cloth: "red", Indoor: IndoorOff},
		Voice:              Voice{WakeSound: true, NoSpeechBeep: true, WakeVote: true, StopWord: true, StopCutoff: DefaultStopCutoff, AlarmSound: "gentle", SnoozeMinutes: 10, AlarmRepeats: 2, AlarmSpeechEvery: DefaultAlarmSpeechEvery, AlarmProfiles: []AlarmProfile{}, WakeSensitivity: "slight", WakeEasierPlaying: true, StartupSound: "arpeggio", MicSource: "webrtc", AttemptClips: true, Shush: false, ShowExchange: true},
		LEDs:               DefaultLEDs(),
		Sendspin:           Sendspin{Enabled: true, ShowNowPlaying: true},
		Chime:              Chime{Volume: 40, Quiet: "night", QuietStart: "22:00", QuietEnd: "08:00", NotWhilePlaying: true},
		Radio:              Radio{Region: "europe", Reception: "normal"},
		DND:                DND{Schedule: "none", Start: "22:00", End: "07:00"},
		LineOut:            LineOut{Channels: LineOutStereo},
		Night: Night{Start: "22:00", End: "07:00", Schedule: "times", Display: "dim", DisplayBrightness: 1,
			NightLight: "dark", NightLightLevel: 40, FadeMinutes: 2, DarkLevel: 5},
	}
}

// settleDigitAnim settles the digit-change animation of a loaded file
// (data is the file as it was): unknown or unset is off. The feature's
// earlier keys, slide_digits and slide_speed (1.8.10 while it was being
// built; never released), carry over.
func (s *Store) settleDigitAnim(data []byte) {
	var old struct {
		Display struct {
			SlideDigits    bool    `json:"slide_digits"`
			SlideSpeed     int     `json:"slide_speed"`
			DigitAnim      *string `json:"digit_anim"`
			DigitAnimSpeed *int    `json:"digit_anim_speed"`
		} `json:"display"`
	}
	_ = json.Unmarshal(data, &old)
	if old.Display.SlideDigits && old.Display.DigitAnim == nil {
		s.cfg.Display.DigitAnim = DigitAnimSlide // the file has no style of its own
	}
	if !ValidDigitAnim(s.cfg.Display.DigitAnim) {
		s.cfg.Display.DigitAnim = DigitAnimOff
	}
	if old.Display.DigitAnimSpeed == nil && old.Display.SlideSpeed != 0 {
		s.cfg.Display.DigitAnimSpeed = old.Display.SlideSpeed // the file has no key of its own (the default is already in)
	}
}

func DefaultLEDs() LEDs {
	// white (dim while answering) rather than the vendor's classic colours;
	// the night light follows the voice
	l := LEDs{Brightness: 100, Animate: true, Listening: "#ffffff", Thinking: "#ffffff", Responding: "#333333", Muted: "", Ringing: "#ffffff", SpeakNightLight: true, SpeakStyle: SpeakStyleSteps, SpeakPeak: DefaultSpeakPeak, ThinkStyle: ThinkStyleComet, HiddenStates: []string{}}
	// the ring's own four: three as the ring showed them before they were
	// settings, and the volume cue in white (a colour of its own, not the
	// listening white, so the cue can be told from a turn's light)
	l.Error, l.Lost, l.Setup, l.Volume = DefaultRingColours()
	return l
}

// DefaultRingColours are the ring's error, lost, setup and volume colours:
// red, white, the classic blue (hw.ClassicColours' first, which the ring
// showed) and white.
func DefaultRingColours() (errColour, lostColour, setupColour, volumeColour string) {
	return "#ff0000", "#ffffff", "#0000ff", "#ffffff"
}

// Store loads and saves a Config file.
type Store struct {
	Path string
	mu   sync.Mutex
	cfg  Config
	last []byte // the file as last read or written: an unchanged config isn't rewritten
	// board is the device the settings run on (SetBoard; zero: the Essential's rules)
	board board.Kind
}

// Load reads the file, filling defaults; a missing file is created.
func Load(path string) (*Store, error) {
	s := &Store{Path: path, cfg: Defaults()}
	data, err := os.ReadFile(path)
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return s, s.save()
	case err != nil:
		return nil, err
	}
	s.last = data
	if err := json.Unmarshal(data, &s.cfg); err != nil {
		// a corrupt config (power cut mid-write) must not brick the clock:
		// keep the file for inspection, continue from defaults
		_ = os.Rename(path, path+".corrupt")
		slog.Warn("config was corrupt; starting from defaults", "saved_as", path+".corrupt")
		s.cfg = Defaults()
	}
	if s.cfg.Voice.MicSource == "local" {
		s.cfg.Voice.MicSource = "webrtc"
	}
	if s.cfg.Display.ScrollMs < 80 || s.cfg.Display.ScrollMs > 2000 {
		s.cfg.Display.ScrollMs = 250
	}
	if s.cfg.Display.Brightness < 1 || s.cfg.Display.Brightness > 16 {
		s.cfg.Display.Brightness = 10
	}
	if s.cfg.Display.BrightnessMin < 1 || s.cfg.Display.BrightnessMin > 16 {
		s.cfg.Display.BrightnessMin = 1
	}
	s.settleDigitAnim(data)
	s.cfg.Display.DigitAnimSpeed = AnimSpeed(s.cfg.Display.DigitAnimSpeed) // unset, between passes or out of range
	if s.cfg.LEDs.Brightness < 0 || s.cfg.LEDs.Brightness > 100 {
		s.cfg.LEDs.Brightness = 100
	}
	for _, c := range []*string{&s.cfg.LEDs.Listening, &s.cfg.LEDs.Thinking, &s.cfg.LEDs.Responding, &s.cfg.LEDs.Muted, &s.cfg.LEDs.Ringing} {
		*c = strings.Replace(*c, "google", "classic", 1) // v0.9.0 name
		if !ValidColour(*c) {
			*c = ""
		}
	}
	if st, ok := LegacySpeakStyle(s.cfg.LEDs.SpeakStyle); ok {
		s.cfg.LEDs.SpeakStyle = st // a style from before 1.9
	}
	if !ValidSpeakStyle(s.cfg.LEDs.SpeakStyle) {
		s.cfg.LEDs.SpeakStyle = SpeakStyleSteps // unset in an old file, or unknown
	}
	if !ValidSpeakPeak(s.cfg.LEDs.SpeakPeak) {
		s.cfg.LEDs.SpeakPeak = DefaultSpeakPeak
	}
	if !ValidThinkStyle(s.cfg.LEDs.ThinkStyle) {
		s.cfg.LEDs.ThinkStyle = ThinkStyleComet
	}
	if !ValidLineOutChannels(s.cfg.LineOut.Channels) {
		s.cfg.LineOut.Channels = LineOutStereo // unset in an old file, or unknown
	}
	// the ring's own colours: unset in an old file or unknown, they load as the
	// default; hidden states this clockd does not know the name of, and a name
	// twice, are dropped
	s.cfg.LEDs.FillRingColours()
	kept := s.cfg.LEDs.HiddenStates[:0]
	for _, h := range s.cfg.LEDs.HiddenStates {
		if ValidRingState(h) && !listed(kept, h) {
			kept = append(kept, h)
		}
	}
	if kept == nil {
		kept = []string{} // the file said nothing: an empty list, not null, in the status and the API
	}
	s.cfg.LEDs.HiddenStates = kept
	if s.cfg.Night.DarkLevel < 1 || s.cfg.Night.DarkLevel > 50 {
		s.cfg.Night.DarkLevel = 5
	}
	if s.cfg.Voice.AlarmRepeats < 0 || s.cfg.Voice.AlarmRepeats > MaxAlarmRepeats {
		s.cfg.Voice.AlarmRepeats = 2
	}
	if f := s.cfg.Voice.WakeMinLevelDB; f < MinWakeLevelDB || f > 0 {
		s.cfg.Voice.WakeMinLevelDB = 0 // a hand-edited value out of range: no floor, as a save would refuse it
	}
	if e := s.cfg.Voice.AlarmSpeechEvery; e < alarms.SpeechEveryMin || e > alarms.SpeechEveryMax {
		s.cfg.Voice.AlarmSpeechEvery = DefaultAlarmSpeechEvery // unset in an old file, or out of range
	}
	if _, ok := alarms.UploadIDOf(s.cfg.Voice.AlarmSpeech); !ok {
		s.cfg.Voice.AlarmSpeech = "" // only an uploaded sound can be the default speech
	}
	s.cfg.Voice.AlarmProfiles = loadProfiles(s.cfg.Voice.AlarmProfiles)
	if _, ok := s.cfg.Voice.Profile(s.cfg.Voice.AlarmProfile); !ok {
		s.cfg.Voice.AlarmProfile = "" // none, or one the file no longer has
	}
	if s.cfg.NTPIntervalMinutes <= 0 {
		s.cfg.NTPIntervalMinutes = 60
	}
	switch s.cfg.TimeSource {
	case TimeHomeAssistant, TimeNTP, TimeBoth, TimeNone:
	default:
		s.cfg.TimeSource = TimeHomeAssistant
	}
	// the device label: trimmed as a save would; one a hand-edited file got
	// wrong is dropped, not advertised (it rides in the picker's TXT record)
	s.cfg.Label = strings.TrimSpace(s.cfg.Label)
	if ValidLabel(s.cfg.Label) != nil {
		s.cfg.Label = ""
	}
	return s, s.save()
}

func (s *Store) Get() Config {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.cfg
	c.WakeWords = append([]string(nil), s.cfg.WakeWords...)
	c.Voice.AlarmProfiles = append([]AlarmProfile{}, s.cfg.Voice.AlarmProfiles...) // a copy: a caller may edit its list
	return c
}

// Update applies fn and saves (nothing is written when fn changed nothing).
func (s *Store) Update(fn func(*Config)) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(&s.cfg)
	s.settle()
	return s.save()
}

// Apply changes the config in memory only: it counts at once, and the next
// Update or Save writes it. For settings Home Assistant sends as a stream
// (a slider, an automation stepping a value): the caller saves once, after
// the stream settles, instead of on every value.
func (s *Store) Apply(fn func(*Config)) {
	s.mu.Lock()
	defer s.mu.Unlock()
	fn(&s.cfg)
	s.settle()
}

// Save writes the config unless it is unchanged since the last write.
func (s *Store) Save() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.save()
}

func (s *Store) save() error {
	data, err := json.MarshalIndent(s.cfg, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	if bytes.Equal(data, s.last) {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(s.Path), 0o700); err != nil {
		return err
	}
	tmp := s.Path + ".tmp"
	if err := writeDurable(tmp, data); err != nil {
		return err
	}
	if err := os.Rename(tmp, s.Path); err != nil {
		return err
	}
	s.last = data
	return nil
}

// writeDurable writes and fsyncs before the caller renames: without the fsync,
// UBIFS can commit the rename while the data is still in RAM, and a power cut
// leaves a zero-byte file (seen 2026-11-07 after several hard power-cycles).
func writeDurable(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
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
	return f.Close()
}

// State is small machine-written data kept across restarts.
type State struct {
	Timezone string `json:"timezone"`  // last timezone Home Assistant reported
	MicMuted bool   `json:"mic_muted"` // software mic mute (survives restarts)
	// AlarmsOff: every alarm silenced (vacation) without touching the alarm
	// list (cmd/clockd/alarms.go); the HA switch "All alarms off".
	AlarmsOff bool `json:"alarms_off,omitempty"`
	// Volume is the speaker volume 0..1 (nil = never set: 0.5).
	Volume *float32 `json:"volume,omitempty"`
	// MusicVolume is Music Assistant's volume of this player, 0..100 (nil =
	// never set: 100); it works on top of Volume.
	MusicVolume *int `json:"music_volume,omitempty"`
	// NightLight is the night light level 0..255 last set by hand or by the
	// schedule (the target, not fade steps).
	NightLight int `json:"night_light"`
	// NightLightDay is the level the night light had before the night
	// schedule took it over (NightLightHeld); the schedule gives it back at the
	// end of the night.
	NightLightDay  int  `json:"night_light_day,omitempty"`
	NightLightHeld bool `json:"night_light_held,omitempty"`
	// DeviceName / FriendlyName: chosen once (see clockd names.go).
	DeviceName   string `json:"device_name,omitempty"`
	FriendlyName string `json:"friendly_name,omitempty"`
	// SleepSound / SleepTimer: the last sleep sound and timer length chosen
	// (minutes, 0 = off; nil = never set). A sleep sound started from silence
	// starts the last timer with it.
	SleepSound string `json:"sleep_sound,omitempty"`
	SleepTimer *int   `json:"sleep_timer,omitempty"`
	// FM radio (an RTL-SDR stick on the USB socket): the stations the last
	// search found and the last frequency played, Hz
	RadioStations []RadioStation `json:"radio_stations,omitempty"`
	RadioLast     int            `json:"radio_last,omitempty"`
	// RadioFavs: the favourite stations (Hz, up to six, in the user's order);
	// when set, Home Assistant's FM radio dropdown lists these
	RadioFavs []int `json:"radio_favs,omitempty"`
	// the secret in the radio's stream link (/radio/<token>.wav)
	RadioStreamToken string `json:"radio_stream_token,omitempty"`
}

// RadioStation is one FM station a search found.
type RadioStation struct {
	Hz      int     `json:"hz"`
	PilotDB float64 `json:"pilot_db"`       // stereo pilot over the noise: how well it comes in
	Name    string  `json:"name,omitempty"` // RDS name, learned while it played
}

var stateMu sync.Mutex

// UpdateState loads, modifies and saves the state file atomically with respect
// to other UpdateState calls. A change that leaves the state as it was is not
// written (each write is an fsync on the flash).
func UpdateState(path string, fn func(*State)) error {
	stateMu.Lock()
	defer stateMu.Unlock()
	st := LoadState(path)
	before, _ := json.Marshal(st)
	fn(&st)
	if after, _ := json.Marshal(st); bytes.Equal(before, after) {
		if _, err := os.Stat(path); err == nil {
			return nil
		}
	}
	return SaveState(path, st)
}

func LoadState(path string) State {
	var st State
	if data, err := os.ReadFile(path); err == nil {
		json.Unmarshal(data, &st)
	}
	return st
}

func SaveState(path string, st State) error {
	data, _ := json.MarshalIndent(st, "", "  ")
	tmp := path + ".tmp"
	if err := writeDurable(tmp, append(data, '\n')); err != nil {
		return err
	}
	return os.Rename(tmp, path)
}
