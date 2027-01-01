package tui

import (
	"encoding/json"
	"strings"
)

// What clockd's API returns, as far as the TUI reads it (unknown fields are
// ignored; the web UI's index.html and cmd/clockd/webui.go are the truth).

// Status is GET /api/status.
type Status struct {
	Version           string      `json:"version"`
	LocalTime         string      `json:"local_time"` // "2006-01-02 15:04:05 MST"
	UTCOffset         *int        `json:"utc_offset"` // seconds east of UTC (clockd 1.8.16+)
	Timezone          string      `json:"timezone"`
	TimezoneKnown     bool        `json:"timezone_known"`
	TimeSource        string      `json:"time_source"`
	LastSync          bool        `json:"last_sync"`
	LastSyncSource    string      `json:"last_sync_source"`
	LastSyncAge       float64     `json:"last_sync_age"`
	TimeSet           *bool       `json:"time_set"` // nil: unknown, false: not set
	TimeApprox        bool        `json:"time_approx"`
	HaConnected       bool        `json:"ha_connected"`
	State             string      `json:"state"` // idle, listening, responding
	MicMuted          bool        `json:"mic_muted"`
	MicMutedSwitch    bool        `json:"mic_muted_switch"`
	MicMutedSoft      bool        `json:"mic_muted_soft"`
	CPUGovernor       string      `json:"cpu_governor"`
	CPUMHz            int         `json:"cpu_mhz"`
	CPUMinMHz         int         `json:"cpu_min_mhz"`
	CPUMaxMHz         int         `json:"cpu_max_mhz"`
	UsbTrack          int         `json:"usb_track"` // the USB player: song n of total, times in seconds
	UsbTotal          int         `json:"usb_total"`
	UsbElapsed        float64     `json:"usb_elapsed"`
	UsbDuration       float64     `json:"usb_duration"`
	UsbShuffle        bool        `json:"usb_shuffle"`
	UsbRepeat         string      `json:"usb_repeat"` // off, all, one
	Setup             *SetupInfo  `json:"setup"`      // the setup hotspot (nil: clockd without it) // the Mute switch (web page and Home Assistant); the hardware switch is MicMutedSwitch
	MicAlive          bool        `json:"mic_alive"`
	WakeWords         []string    `json:"wake_words"`
	LastWake          *LastWake   `json:"last_wake"`
	AlarmRinging      bool        `json:"alarm_ringing"`
	Volume            float64     `json:"volume"`
	NightLight        float64     `json:"night_light"`
	IP                []string    `json:"ip"`
	EsphomeName       string      `json:"esphome_name"`
	EsphomeFriendly   string      `json:"esphome_friendly"`
	BTEnabled         bool        `json:"bt_enabled"`
	BTState           string      `json:"bt_state"`
	BTError           string      `json:"bt_error"`
	BTAdvMin          float64     `json:"bt_adv_min"`
	HaClient          string      `json:"ha_client"`
	SendspinPlaying   bool        `json:"sendspin_playing"`
	SendspinEnabled   bool        `json:"sendspin_enabled"`
	SendspinServer    bool        `json:"sendspin_server"`
	NowPlaying        *NowPlaying `json:"now_playing"`
	WeatherAge        float64     `json:"weather_age"` // -1: never
	WeatherEntity     string      `json:"weather_entity"`
	WeatherCondition  string      `json:"weather_condition"`
	WeatherTemp       string      `json:"weather_temp"`
	AmbientLight      *float64    `json:"ambient_light"`
	DisplayBrightness int         `json:"display_brightness"`
	DisplayOff        bool        `json:"display_off"`
	Board             string      `json:"board"`   // the device's nickname: luna, halo, iris (older servers send none)
	Without           []string    `json:"without"` // the parts this device lacks, as the status names them (usb, nightlight, proximity, soc_temp)
	NightActive       bool        `json:"night_active"`
	RoomDark          bool        `json:"room_dark"`
	Dnd               bool        `json:"dnd"`
	DndByHand         bool        `json:"dnd_by_hand"`
	Sunset            string      `json:"sunset"`
	Sunrise           string      `json:"sunrise"`
	Uptime            float64     `json:"uptime"`
	ClockdUptime      float64     `json:"clockd_uptime"`
	Load              string      `json:"load"`
	MemTotalMB        int         `json:"mem_total_mb"`
	MemAvailableMB    int         `json:"mem_available_mb"`
	ClockdRssMB       int         `json:"clockd_rss_mb"`
	SocTemp           float64     `json:"soc_temp"`
	WifiDbm           *int        `json:"wifi_dbm"`
	CpuCores          int         `json:"cpu_cores"`
	Health            *Health     `json:"health"` // nil: an older clockd, or not checked yet
}

// Health is the device's own check: flash memory, storage, Wi-Fi chip.
type Health struct {
	State string `json:"state"` // ok, warn, bad
	Items []struct {
		Text string `json:"text"`
	} `json:"items"`
}

// LastWake is the newest wake word detection or near miss.
type LastWake struct {
	Word  string  `json:"word"`
	Kind  string  `json:"kind"` // detected, near...
	Score float64 `json:"score"`
	Age   float64 `json:"age"`
}

// NowPlaying is what the clock plays, whatever started it.
type NowPlaying struct {
	Source  string `json:"source"`
	Title   string `json:"title"`
	Detail  string `json:"detail"`
	Paused  bool   `json:"paused"`
	OnClock bool   `json:"on_clock"`
}

// Alarm is one alarm; Alarms is GET /api/alarms.
type Alarm struct {
	ID      string `json:"id"`
	Time    string `json:"time"`           // "HH:MM"
	Days    []int  `json:"days,omitempty"` // none = once
	On      bool   `json:"on"`
	Label   string `json:"label"`
	Sound   string `json:"sound,omitempty"` // a timer sound name, "fm:<MHz>" or "usb:<path>"; "" = the clock's timer sound
	Sunrise bool   `json:"sunrise,omitempty"`
	Fade    int    `json:"fade,omitempty"` // minutes the sound fades in (1-3); 0 = the quick 30 s ramp
	Skip    string `json:"skip,omitempty"` // the day whose ring is skipped (ISO date)
	// set on the web page (alarm profiles, the spoken message): shown, and
	// kept as they are when the TUI saves the list
	Profile     string `json:"profile,omitempty"`
	Speech      string `json:"speech,omitempty"`
	SpeechEvery int    `json:"speech_every,omitempty"`
	// extra: fields a newer clockd has that this TUI doesn't know; they go
	// back unchanged, so saving the whole list never drops a setting
	extra map[string]json.RawMessage
}

type alarmJSON Alarm // the fields without the methods below

func (a *Alarm) UnmarshalJSON(b []byte) error {
	if err := json.Unmarshal(b, (*alarmJSON)(a)); err != nil {
		return err
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(b, &all); err != nil {
		return err
	}
	for _, k := range alarmKeys {
		delete(all, k)
	}
	a.extra = nil
	if len(all) > 0 {
		a.extra = all
	}
	return nil
}

func (a Alarm) MarshalJSON() ([]byte, error) {
	b, err := json.Marshal(alarmJSON(a))
	if err != nil || len(a.extra) == 0 {
		return b, err
	}
	var all map[string]json.RawMessage
	if err := json.Unmarshal(b, &all); err != nil {
		return nil, err
	}
	for k, v := range a.extra {
		if _, known := all[k]; !known {
			all[k] = v
		}
	}
	return json.Marshal(all)
}

// alarmKeys: the JSON names Alarm knows.
var alarmKeys = []string{"id", "time", "days", "on", "label", "sound", "sunrise", "fade", "skip", "profile", "speech", "speech_every"}

// Sounds the clock can ring or chime with (cmd/clockd/main.go alarmSounds, the
// web UI's list in the same order); "" is the clock's own timer sound. An
// alarm can also carry "fm:<MHz>" or "usb:<path>" (alarms.go alarmSoundLabel):
// those are kept and shown, not picked here (the page's station and song
// lists).
type soundName struct{ id, label string }

var alarmSoundNames = []soundName{
	{"", "Same as timers"}, {"gentle", "Gentle beeps"}, {"chime", "Chime"}, {"classic", "Classic beeps"},
	{"urgent", "Urgent beeps"}, {"morning", "Morning Mood (Grieg)"}, {"birds", "Birdsong"},
	{"bells", "Westminster bells"}, {"reveille", "Reveille (bugle)"}, {"rise", "Rising chord"}, {"cuckoo", "Cuckoo"},
}

var fadeNames = []string{"Quick: louder over 30 s", "1 min", "2 min", "3 min"}

type Alarms struct {
	Today        string  `json:"today"`
	Alarms       []Alarm `json:"alarms"`
	Next         *Next   `json:"next"`
	SnoozedUntil string  `json:"snoozed_until"`
	Ringing      bool    `json:"ringing"`
	AllOff       bool    `json:"all_off"`    // every alarm silenced (a holiday)
	TimeKnown    *bool   `json:"time_known"` // false after a power cut until the time is set
	Max          int     `json:"max"`
	RadioStick   bool    `json:"radio_stick"`
	USBMode      string  `json:"usb_mode"`
}

// withList: the same answer with another list (what a save sends and shows
// until the clock answers).
func (a *Alarms) withList(list []Alarm) *Alarms {
	n := Alarms{}
	if a != nil {
		n = *a
	}
	n.Alarms = list
	return &n
}

// Next is the next alarm to ring.
type Next struct {
	At    string `json:"at"` // RFC 3339
	ID    string `json:"id"`
	Label string `json:"label"`
}

// Peer is a clock on the network (GET /api/clocks); the first one is self.
// Label is the user's name for the device ("" = none) and Kind "clock" or
// "dot" (clockd 1.9+; older servers send neither: Shown and KindName fall
// back as the server does).
type Peer struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Version string `json:"version"`
	URL     string `json:"url"`
	Self    bool   `json:"self"`
	Online  bool   `json:"online"`
	Label   string `json:"label"`
	Kind    string `json:"kind"`
}

// Shown is what the picker calls the clock: its label, else its name.
func (p Peer) Shown() string {
	if p.Label != "" {
		return p.Label
	}
	return p.Name
}

// KindName is the kind in words: "Clock" or "Echo Dot". From the server's
// kind, else (clockd 1.8.x) from the id: the Echo Dots are "halo-<mac>".
func (p Peer) KindName() string {
	switch {
	case p.Kind == "dot", p.Kind == "" && strings.HasPrefix(p.ID, "halo-"):
		return "Echo Dot"
	default:
		return "Clock"
	}
}

// Methods says which logins the clock allows (GET /api/auth/methods).
type Methods struct {
	Password bool `json:"password"`
	HTTPS    bool `json:"https"`
	First    bool `json:"first"`
}

// Config is GET /api/config: only what the face shows (the display
// section); settings get their own view in a later increment.
type Config struct {
	Config struct {
		Display struct {
			Enabled    bool `json:"enabled"`
			Clock24h   bool `json:"clock_24h"`
			ColonBlink bool `json:"colon_blink"`
			Eyes       bool `json:"eyes"`
		} `json:"display"`
	} `json:"config"`
}

// RadioStation is one station the clock found; Radio is GET /api/radio and
// every /api/radio/{op} answer (cmd/clockd/radio.go radioStatus).
type RadioStation struct {
	Hz   int    `json:"hz"`
	Name string `json:"name"`
}

type Radio struct {
	Stick     string         `json:"stick"` // the stick's USB product name; "": none plugged in
	Found     bool           `json:"found"`
	Playing   int            `json:"playing"` // Hz; 0: nothing plays
	Searching bool           `json:"searching"`
	Progress  float64        `json:"progress"`
	Error     string         `json:"error"`
	Name      string         `json:"name"`
	Stereo    bool           `json:"stereo"`
	Speaker   bool           `json:"speaker"`
	Listeners int            `json:"listeners"`
	Band      []int          `json:"band"`
	Stations  []RadioStation `json:"stations"`
	Last      int            `json:"last"` // Hz of the last station played; 0: none
	Favs      []int          `json:"favs"`
	Stream    string         `json:"stream"` // the stream's path on the clock (/radio/<token>.flac)
}

// USB is GET /api/usb (cmd/clockd/usb.go Status).
type USB struct {
	Mode      string   `json:"mode"`
	Device    string   `json:"device"`
	Mounted   bool     `json:"mounted"`
	Attached  []string `json:"attached"` // what is plugged in (host mode only): manufacturer + product
	Switching bool     `json:"switching"`
	ADB       *bool    `json:"adb"` // false: a locked clock (no adb; device mode leaves the socket unused)
	Error     string   `json:"error"`
	SizeBytes *float64 `json:"size_bytes"`
	FreeBytes *float64 `json:"free_bytes"`
}

// hasADB: the clock has adb (older clockd versions do not say: they do).
func (u *USB) hasADB() bool { return u.ADB == nil || *u.ADB }

// Track is one song of the USB library; Library is GET /api/usb/library.
type Track struct {
	Path   string `json:"p"`
	Title  string `json:"t"`
	Artist string `json:"a"`
	Album  string `json:"al"`
	Track  int    `json:"n"`
	Secs   int    `json:"s"`
}

type Library struct {
	Drive    string  `json:"drive"`
	Scanning bool    `json:"scanning"`
	Count    int     `json:"count"`
	Tracks   []Track `json:"tracks"`
}

// Sleep is GET /api/sleep: the sleep sound playing ("" none), the sounds,
// the timer's choices in minutes, its time left and total in seconds.
type Sleep struct {
	Sound  string `json:"sound"`
	Sounds []struct {
		ID   string `json:"id"`
		Name string `json:"name"`
	} `json:"sounds"`
	TimerChoices []int `json:"timer_choices"`
	TimerLeft    int   `json:"timer_left"`
	TimerTotal   int   `json:"timer_total"`
	LastTimer    int   `json:"last_timer"`
}

// SetupInfo is /api/status's "setup": the setup hotspot.
type SetupInfo struct {
	Available bool   `json:"available"`
	Active    bool   `json:"active"`
	Hotspot   string `json:"hotspot"`
	Secured   bool   `json:"secured"`
	Reason    string `json:"reason"`
	Error     string `json:"error"`
}

// Upload is one of GET /api/sounds' sounds: an uploaded file or a rendered
// message ("upload:<id>" as an alarm sound).
type Upload struct {
	ID    string `json:"id"`
	Sound string `json:"sound"`
	Name  string `json:"name"`
	Role  string `json:"role"` // music or message
}
