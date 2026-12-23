package tui

import "strconv"

// What the system pages read (web.go, update.go, ssh.go, password.go;
// cmd/clockd's WakeHistory, Processes, UpdateStatus).

// WakeHistory is GET /api/wake/history.
type WakeEvent struct {
	At        string      `json:"at"`
	Kind      string      `json:"kind"` // detected, near_miss, too_quiet
	Word      string      `json:"word"`
	Stop      bool        `json:"stop"`
	Score     float64     `json:"score"`
	Threshold float64     `json:"threshold"`
	LevelDB   float64     `json:"level_db"`
	Playing   bool        `json:"playing"`
	Test      bool        `json:"test"`
	Levels    *WakeLevels `json:"levels"` // clockd 1.8.18+
}

// WakeLevels is the microphone at an attempt's highest score; only the raw
// signal's loudest 50 ms is read here.
type WakeLevels struct {
	Raw        *WakeLevel `json:"raw"`
	HeadroomDB float64    `json:"headroom_db"`
}

// WakeLevel is one signal's level around an attempt, dBFS.
type WakeLevel struct {
	LoudDB float64 `json:"loud_db"`
}

// MicDB is the attempt's level the way the web page shows it: the loudest
// moment before any processing (the level the minimum level setting
// compares, the automatic headroom added back) when the clock measured it
// and played nothing, else the level after the processing.
func (e WakeEvent) MicDB() float64 {
	if l := e.Levels; l != nil && l.Raw != nil && !e.Playing {
		return l.Raw.LoudDB - l.HeadroomDB
	}
	return e.LevelDB
}

type WakeHistory struct {
	Events     []WakeEvent    `json:"events"`
	Sens       string         `json:"sensitivity"`
	Thresholds map[string]any `json:"thresholds"` // per word: per sensitivity
}

// WifiInfo is GET /api/wifi; networks is POST /api/wifi/scan's answer.
type WifiStatus struct {
	State  string `json:"state"`
	SSID   string `json:"ssid"`
	BSSID  string `json:"bssid"`
	ID     int    `json:"id"`
	Freq   int    `json:"freq"`
	IP     string `json:"ip"`
	Signal int    `json:"signal"`
	Job    struct {
		State   string `json:"state"`
		SSID    string `json:"ssid"`
		Message string `json:"message"`
		At      string `json:"at"`
	} `json:"job"`
}

type SavedNetwork struct {
	ID      int    `json:"id"`
	SSID    string `json:"ssid"`
	Current bool   `json:"current"`
}

type WifiInfo struct {
	Status WifiStatus     `json:"status"`
	Saved  []SavedNetwork `json:"saved"`
}

// WifiNetwork is a scan result: one per SSID, the strongest kept.
type WifiNetwork struct {
	SSID     string `json:"ssid"`
	Signal   int    `json:"signal"`   // dBm
	Freq     int    `json:"freq"`     // MHz
	Security string `json:"security"` // open, WPA2, WPA2/WPA3, WPA3, WEP, enterprise
	Saved    bool   `json:"saved"`
	Current  bool   `json:"current"`
}

// channel words a scan result's frequency: "2.4 GHz ch 6" or "5 GHz ch 36".
func channel(mhz int) string {
	switch {
	case mhz == 0:
		return ""
	case mhz < 3000:
		return "2.4 GHz ch " + strconv.Itoa((mhz-2412)/5+1)
	}
	return "5 GHz ch " + strconv.Itoa((mhz-5000)/5)
}

// UpdateInfo is GET /api/update and every /api/update/{op} answer: the
// known fields typed, the rest shown as they come (the page's own list).
type UpdateInfo struct {
	Version   string       `json:"version"`
	Go        string       `json:"go"`
	Last      string       `json:"last"`   // the last change: "<from> <to> <RFC3339> [back]"
	Failed    string       `json:"failed"` // a failed update: "<to> <RFC3339> <why>"
	Trial     string       `json:"trial"`  // "<from> <to>" while the new version is on trial
	ConfirmIn int          `json:"confirm_in"`
	Prev      string       `json:"prev"` // a version to go back to
	Keys      []string     `json:"keys"` // fingerprints of the keys updates must be signed with
	Notes     []UpdateNote `json:"notes"`
	Pending   *struct {
		Version   string       `json:"version"`
		Created   string       `json:"created"`
		Changed   []string     `json:"changed"`
		Downgrade bool         `json:"downgrade"`
		Notes     []UpdateNote `json:"notes"`
	} `json:"pending"`
	Online struct {
		Enabled   bool    `json:"enabled"`
		Checking  bool    `json:"checking"`
		Project   string  `json:"project"`
		Checked   string  `json:"checked"`
		Latest    string  `json:"latest"`
		Available bool    `json:"available"`
		Size      float64 `json:"size"`
		Error     string  `json:"error"`
	} `json:"online"`
	Restarting bool   `json:"restarting"` // install / revert answers
	To         string `json:"to"`
}

// UpdateNote is a release note: what a version brought.
type UpdateNote struct {
	Version string `json:"version"`
	Text    string `json:"text"`
}

// Session is one login the clock lists (GET /api/auth/sessions).
type Session struct {
	ID       string `json:"id"`
	Label    string `json:"label"`
	IP       string `json:"ip"`
	Method   string `json:"method"`
	Created  string `json:"created"`
	LastSeen string `json:"last_seen"`
	Current  bool   `json:"current"`
}

// SSHInfo is GET /api/ssh.
type SSHInfo struct {
	Available bool   `json:"available"`
	Enabled   bool   `json:"enabled"`
	Running   bool   `json:"running"`
	HostKey   string `json:"host_key"`
	Max       int    `json:"max"`
	Keys      []struct {
		Type        string `json:"type"`
		Fingerprint string `json:"fingerprint"`
		Comment     string `json:"comment"`
	} `json:"keys"`
}

type Proc struct {
	PID     int     `json:"pid"`
	Name    string  `json:"name"`
	Desc    string  `json:"desc"`
	CPU     float64 `json:"cpu"`
	MemMB   float64 `json:"mem_mb"`
	Threads int     `json:"threads"`
	UpS     int     `json:"up_s"`
	Kernel  bool    `json:"kernel"`
	Helper  bool    `json:"helper"` // a short-lived helper (a sleep in a script loop)
	Cmd     string  `json:"cmd"`
}

// Procs is GET /api/procs.
type Procs struct {
	Cores     int     `json:"cores"`
	CPUBusy   float64 `json:"cpu_busy"`
	MemAvail  int     `json:"mem_avail_mb"`
	MemTotal  int     `json:"mem_total_mb"`
	Processes []Proc  `json:"procs"`
}

// PendingLogin is a login another browser waits for (GET /api/auth/pending).
type PendingLogin struct {
	Code    string `json:"code"`
	Browser string `json:"browser"`
	IP      string `json:"ip"`
	Age     int    `json:"age_s"`
}

// HAInfo is GET /api/ha: the Home Assistant API's token and set-up.
type HAInfo struct {
	TokenSet   bool `json:"token_set"`
	Configured bool `json:"configured"`
}

// HATest is POST /api/ha/test's answer; a certificate the clock doesn't
// trust comes with its fingerprint to pin.
type HATest struct {
	OK          bool   `json:"ok"`
	Error       string `json:"error"`
	Fingerprint string `json:"fingerprint"`
	Subject     string `json:"subject"`
}

// WakeModel is one of GET /api/wake/models' models.
type WakeModel struct {
	ID     string  `json:"id"`
	Phrase string  `json:"phrase"`
	Cutoff float64 `json:"cutoff"`
	Source string  `json:"source"`
	HA     bool    `json:"ha"` // offered by Home Assistant
	Active bool    `json:"active"`
}

// MicLevel is GET /api/mic: the microphone's level now.
type MicLevel struct {
	PeakDB  float64 `json:"peak_db"`
	RMSDB   float64 `json:"rms_db"`
	Clipped bool    `json:"clipped"`
	GainDB  float64 `json:"gain_db"`
	Muted   bool    `json:"muted"`
	Fresh   bool    `json:"fresh"`
}

// HAEntity is one of GET /api/ha/entities' entities.
type HAEntity struct {
	ID    string `json:"id"`
	Name  string `json:"name"`
	State string `json:"state"`
}
