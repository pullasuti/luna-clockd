package tui

import (
	"lenovo-satellite/internal/faceimg"

	"strconv"
	"strings"
	"time"
)

// The dashboard in text: the clock's face in ASCII digits, a line of LED
// chips, the services as a list with their LED and one detail line, the
// next alarm and the device figures. It reads like a status report; what
// the web UI draws (tiles, rings, icons) becomes text and LEDs.
//
// LEDs follow the web UI's table: fine = lit [*], off or neutral = hollow
// [ ], needs a look = [?] with a slow blink, error = [!] in red with a fast
// double flash. Text mode carries the meaning in the glyph too, so a
// terminal without attributes or motion (NO_COLOR, --reduced-motion, the
// TERM of an adb shell) still shows every state.

// LED states.
type led int

const (
	ledOK led = iota
	ledOff
	ledWarn
	ledBad
)

// View is what fills the screen.
type View int

const (
	ViewDash View = iota
	ViewLogin
	ViewPicker   // over the dashboard
	ViewHelp     // over the dashboard
	ViewControls // the everyday controls (2)
	ViewAlarms   // the alarm list (3)
	ViewAlarmEdit
	ViewPlayer   // now playing, USB, radio (4)
	ViewSettings // every setting, as the web UI's cards (5)
	ViewSystem   // logs, wake history, Wi-Fi, update, sessions, SSH, processes (6)
)

// Model is everything the screen shows plus the UI state; Draw paints it
// at any size and Next tells when it changes by itself.
type Model struct {
	Now      time.Time // the frame's time
	Pal      Palette   // the colours (the web UI's themes)
	SplashAt time.Time // the splash's start (zero: none)
	Host     string    // the clock's host:port
	Status   *Status   // nil: not loaded yet
	StatusAt time.Time // when Status arrived; its clock runs on from here
	Alarms   *Alarms
	Clocks   []Peer
	Cfg      *Config
	SSID     string
	Err      string    // the last error on the status row ("" = fine)
	ErrUntil time.Time // a one-shot error leaves after this; zero: until the next good poll

	View    View
	Back    View      // what help, the picker and the palette return to (and draw over)
	hits    []hit     // the clickable rows of the last frame (panels.go)
	Drop    *Dropdown // an open dropdown list (dropdown.go)
	Sleep   *Sleep    // the sleep sound and its timer (nil: not read, or no such feature)
	Uploads []Upload  // the clock's uploaded sounds (the alarm editor's list)
	// WxEntities: Home Assistant's weather entities (nil: not read; empty:
	// none, or no HA API: the field is typed)
	WxEntities []HAEntity
	SleepAt    time.Time // when Sleep arrived (the timer counts down from there)
	Pick       int       // the selected clock in the picker
	Style      Style     // what the terminal can show
	Motion     bool      // animations on (not --reduced-motion)
	Braille    bool      // graphs in braille dots (twice the history a column)
	// LiveFace: the clock's display as it shows now (GET /api/face, polled
	// while Home is on screen); FaceMode: what f on Home cycles through
	LiveFace   *faceimg.Face
	LiveFaceAt time.Time
	FaceMode   int // FaceText, FacePicture, FaceTime
	// Pictures: the terminal shows Kitty graphics (asked at start; never
	// in tmux); CellW/CellH its cell in pixels (0: unknown)
	Pictures     bool
	CellW, CellH int
	// Picture: where this frame wants the face as a picture (nil: none);
	// set by Draw, shown by the app after the text is out
	Picture   *PictureSpot
	Intro     bool   // play the teaser at start
	Eyes      bool   // the eyes while the assistant works
	Login     Login  // the login view's state
	Quit      bool   // a key asked to leave
	Act       int    // what a key asked the app to do (actNone: nothing)
	ActName   string // actAction
	ActValue  float64
	Note      string // a message for the status row (what an action did)
	NoteUntil time.Time

	Ctl     Controls // the controls view (2)
	Alm     AlarmsUI // the alarm list and editor (3)
	Play    PlayerUI // the player view (4)
	Pending *pend    // a change waiting for its debounce

	Set     SettingsUI     // the settings view (5)
	Sys     SystemUI       // the system pages (6)
	Cmd     PaletteUI      // the command palette (:)
	Dlg     *Dialog        // a question waiting for OK or Cancel
	Hist    History        // the polls' numbers, for the sparklines
	CfgMap  map[string]any // the clock's settings (flat, dotted keys)
	CfgBase map[string]any // as loaded when the editing started
	CfgEdit map[string]any // this screen's changes

	teaser *Teaser
	eyes   *Eyes
	state  string // the state the eyes show
	since  time.Time
	anim   bool // something animates: the app frames at full rate
}

// What a key asked the app to do (Model.Act); the app resets it to actNone.
// actSignal is set by the app itself when a signal ended the session.
const (
	actNone = iota
	actSwitchClock
	actStartLogin
	actCancelLogin
	actPasswordLogin
	actRefresh
	actRedraw
	actSignal
	actAction      // an /api/action: ActName, ActValue
	actSaveAlarms  // POST the list in Alarms
	actSkipAlarm   // skip the next ring of Alm.Sel
	actLoadPlayer  // read the radio, USB and library for the player view
	actUsbPlay     // Play.Path with Play.Queue
	actUsbPause    // Play.Paused
	actUsbSkip     // Play.Steps
	actRadioPlay   // Play.Hz
	actRadioFavs   // Play.Favs
	actRadioSearch // a station search
	actSaveConfig  // post the changed settings on top of the clock's fresh ones
	actSysLoad     // read the system page that is open
	actWifiScan    // scan for networks
	actWifiOp      // ActName "switch:<id>" or "forget:<id>"
	actWifiConnect // Sys.ConnectSSID with Sys.Pw
	actUpdateOp    // ActName: check, download, install, cancel, revert
	actRevoke      // Sys.RevokeID
	actSysOp       // ActName: usb:host|adb, ssh:on|off|add|remove:<fp>, auth:approve:<code>|deny|password|nopassword|logout, ha:key|token|notoken|test (typed text in Sys.NewKey)
	actSleep       // ActName: load, sound:<id> ("" stops), timer:<minutes>
	actText        // ActName: a message to scroll across the face once
	actAlarmSounds // the alarm editor's sounds: GET /api/sounds and /api/radio
	actUsbOpts     // ActName: shuffle:on|off, repeat:off|all|one
	actWxEntities  // Home Assistant's weather entities (Settings' weather entity list)
	actRadioLink   // a new stream link (the old one stops working)
)

type palette struct {
	lit, unlit, dim, err, sel, val Attr
	title, frame, focus            Attr
	seg, segOff                    Attr // the big digits: lit and unlit segments
	showUnlit                      bool // unlit segments are drawn (only with colour)
}

func (m *Model) palette() palette {
	p := palette{lit: Bold | C(COk), unlit: Dim, dim: Dim, sel: Reverse | Bold, val: Bold | C(CAcc), err: Bold | C(CBad),
		title: Bold | C(CAcc2), frame: C(CLine), focus: Bold | C(CAcc),
		seg: Bold, segOff: C(CGhost), showUnlit: m.Style.colour()}
	// night: the clock dims its display; here the text dims, the digits stay
	if m.Status != nil && m.Status.NightActive {
		p.val = 0
	}
	return p
}

// U: the terminal draws Unicode (rounded frames, block gauges, braille).
func (m *Model) U() bool { return m.Style.Unicode() }

// NewModel is a dashboard before anything was read.
func NewModel(style Style, motion, intro, eyes bool) *Model {
	return &Model{Style: style, Pal: paletteDark, Motion: motion, Intro: intro, Eyes: eyes, eyes: NewEyes(time.Now().UnixNano()),
		Alm: AlarmsUI{Delete: -1}}
}

// Name is the clock as the user named it.
func (m *Model) Name() string {
	if len(m.Clocks) > 0 && m.Clocks[0].Name != "" {
		return m.Clocks[0].Name
	}
	if m.Status != nil && m.Status.EsphomeName != "" {
		return m.Status.EsphomeName
	}
	return "clock"
}

// Clock is the clock's time now: its local_time, advanced since StatusAt.
func (m *Model) Clock() time.Time {
	if m.Status == nil {
		return m.Now
	}
	t, ok := clock(m.Status.LocalTime, m.Status.UTCOffset)
	if !ok {
		return m.Now
	}
	return t.Add(m.Now.Sub(m.StatusAt))
}

// fail puts an error on the status row for a while (a refused action, a
// page that did not load); a poll error stays until the clock answers again.
func (m *Model) fail(msg string) {
	// an error stays until dismissed (Esc) or the next thing that works
	m.Err, m.ErrUntil = msg, m.Now.Add(time.Hour)
}

// dismissError: Esc, or an action that worked.
func (m *Model) dismissError() {
	if !m.ErrUntil.IsZero() {
		m.Err, m.ErrUntil = "", time.Time{}
	}
}

// SetStatus takes a new status; the intro starts once the first one is in.
func (m *Model) SetStatus(s *Status, at time.Time) {
	m.Status, m.StatusAt = s, at
	m.controlsConfirmed()
	m.Hist.add(s.SocTemp, firstNumber(s.Load))
	if m.teaser == nil && m.Intro {
		m.startSplash(at)
	}
}

// setConfig takes the clock's settings as a poll or a save brought them; while
// this screen has edits waiting, a poll changes nothing (the save is the
// reference the edits are diffed against).
func (m *Model) setConfig(cfgMap map[string]any) {
	if len(m.CfgEdit) > 0 && m.Pending != nil {
		return
	}
	m.CfgMap = cfgMap
	if len(m.CfgEdit) == 0 {
		m.CfgBase = cfgMap
	}
	if c := cfgTyped(cfgMap); c != nil {
		m.Cfg = c
		m.Eyes = c.Config.Display.Eyes && m.Motion
	}
}

// faceGlyphs is what the four digits and the colon show: the teaser, the
// eyes, or the time.
func (m *Model) faceGlyphs() (g [4]byte, colon bool) {
	now := m.Now
	t := m.Clock()
	var normal [4]byte
	if m.Status != nil {
		// "15:04", or " 3:04" when the clock shows 12 h (the first digit
		// stays dark)
		text := t.Format("15:04")
		if m.Cfg != nil && !m.Cfg.Config.Display.Clock24h {
			text = t.Format("3:04")
		}
		digits := strings.ReplaceAll(text, ":", "")
		if len(digits) == 3 {
			digits = " " + digits
		}
		for i, r := range []rune(digits) {
			normal[i] = Glyph(r)
		}
	}
	if m.teaser != nil {
		var ok bool
		g, ok = m.teaser.Frame(normal, now)
		if !ok {
			m.teaser = nil
		} else {
			m.anim = true
			return g, false
		}
	}
	if m.Eyes && m.Status != nil {
		if m.state != m.Status.State {
			m.state, m.since = m.Status.State, now
		}
		mood := MoodOf(m.Status.State, m.since, now)
		if mood != MoodNone {
			g, colon, ok := m.eyes.Frame(mood, now)
			if ok {
				m.anim = true
				return g, colon
			}
		}
	}
	// the colon blinks with the clock's setting (steady without motion)
	blink := m.Cfg == nil || m.Cfg.Config.Display.ColonBlink
	on := t.Nanosecond() < 500000000
	if !m.Motion || !blink {
		on = true
	}
	return normal, on
}

// Next is the next time the screen changes by itself (the app sleeps until
// then); zero when nothing will.
func (m *Model) Next() time.Time {
	m.anim = false
	m.faceGlyphs()
	if m.anim {
		return m.Now.Add(66 * time.Millisecond)
	}
	var next time.Time
	t := m.Clock()
	if m.Cfg == nil || m.Cfg.Config.Display.ColonBlink {
		next = t.Truncate(500 * time.Millisecond).Add(500 * time.Millisecond)
	}
	if m.Motion && m.Status != nil {
		// the spinner and the LED blinks tick in 100 ms steps
		tick := m.Now.Truncate(100 * time.Millisecond).Add(100 * time.Millisecond)
		if next.IsZero() || tick.Before(next) {
			next = tick
		}
	}
	if m.Pending != nil && (next.IsZero() || m.Pending.due.Before(next)) {
		next = m.Pending.due
	}
	return next
}

// firstNumber reads the first number of a text like "0.91 0.99 1.00".
func firstNumber(s string) float64 {
	i := strings.IndexByte(s, ' ')
	if i > 0 {
		s = s[:i]
	}
	v, _ := strconv.ParseFloat(s, 64)
	return v
}

// History keeps the last polls' numbers for the sparklines.
type History struct {
	Temp, Load []float64
}

func (h *History) add(temp, load float64) {
	h.Temp = append(h.Temp, temp)
	h.Load = append(h.Load, load)
	if len(h.Temp) > 240 { // 8 min at 2 s: enough for a wide graph
		h.Temp, h.Load = h.Temp[1:], h.Load[1:]
	}
}

// Draw paints the current view into s: the header, the tab bar, the view
// between them and the key bar; toasts, the clock picker, the help, the
// palette and a dialog go over it. The login view has none of that.
func (m *Model) Draw(s *Screen) {
	s.Clear()
	m.hits = m.hits[:0]
	m.Picture = nil
	if m.View == ViewLogin {
		m.drawLogin(s)
		return
	}
	if !m.splashDone() {
		m.drawSplash(s)
		return
	}
	m.drawHeader(s, 0)
	m.drawTabBar(s, 1)
	switch m.baseView() {
	case ViewControls:
		m.drawControls(s)
	case ViewAlarms, ViewAlarmEdit:
		m.drawAlarms(s)
	case ViewPlayer:
		m.drawPlayer(s)
	case ViewSettings:
		m.drawSettings(s)
	case ViewSystem:
		m.drawSystem(s)
	default:
		m.drawDash(s)
	}
	m.drawKeyBar(s)
	m.drawToasts(s)
	switch m.View {
	case ViewPicker:
		m.drawPicker(s)
	case ViewHelp:
		m.drawHelp(s)
	case ViewPalette:
		m.drawPalette(s)
	}
	m.drawDropdown(s)
	if m.Dlg != nil {
		m.drawDialog(s)
	}
}

// drawHeader: the clock's name and version on the left; the Home Assistant
// and Wi-Fi LEDs and the clock's time on the right.
func (m *Model) drawHeader(s *Screen, row int) {
	p := m.palette()
	name := m.Name()
	if st := m.Status; st != nil {
		name += " · clockd " + st.Version
	} else if m.Host != "" {
		name = m.Host
	}
	x := s.Write(1, row, Cut(name, s.W-2), p.title)
	_ = x
	ha, wifi := ledOff, ledOff
	clock := ""
	if st := m.Status; st != nil {
		ha = ledWarn
		if st.HaConnected {
			ha = ledOK
		}
		wifi = ledBad
		if st.WifiDbm != nil {
			wifi = ledOK
		}
		clock = "  " + m.Clock().Format("15:04")
	}
	// the right part: LED HA, LED Wi-Fi, the time; LEDs are one column
	width := 1 + 2 + 2 + 1 + 2 + 5 + runeLen(clock)
	if s.W-width-2 > x {
		x = s.W - width - 1
		x = m.led(s, x, row, ha, false)
		x = s.Write(x, row, " HA  ", p.dim)
		x = m.led(s, x, row, wifi, false)
		x = s.Write(x, row, " Wi-Fi", p.dim)
		s.Write(x, row, clock, p.val)
	}
}

// drawStatusLine: the login view's message row (errors in red) and key hints.
func (m *Model) drawStatusLine(s *Screen, p palette, withErr bool) {
	H, W := s.H, s.W
	msg, a := "", Attr(0)
	switch {
	case withErr && m.Err != "":
		msg, a = m.Err, p.err
	case m.Status != nil && m.Status.AlarmRinging:
		msg, a = "!! Alarm ringing (stop and snooze: next increment)", p.err
	}
	if !m.ErrUntil.IsZero() && m.Now.After(m.ErrUntil) {
		m.Err, m.ErrUntil, msg = "", time.Time{}, ""
	}
	if msg == "" && m.Note != "" {
		if m.Now.After(m.NoteUntil) {
			m.Note = ""
		} else {
			msg = m.Note
		}
	}
	s.Write(0, H-2, Cut(msg, W), a)
	m.drawKeyBar(s)
	_ = H
}

// ---- pieces of the dashboard ----

type chip struct {
	led  led
	text string
	attr Attr
	off  bool // the hollow phase of a blink
	spin rune // replaces the LED glyph while a turn runs
}

type chipCell struct {
	text string
	attr Attr
}

// ledAttr and the blink phases: the glyph keeps the meaning, the attribute
// animates (a hollow [ ] in the off phase of a slow blink would hide a
// warning half the time; so [?] only dims, and [!] flashes reverse).
func (m *Model) ledStyle(l led) (attr Attr, off bool) {
	p := m.palette()
	switch l {
	case ledOK:
		return p.lit, false
	case ledOff:
		return p.dim, false
	case ledWarn:
		if m.Motion && m.Now.UnixMilli()%1200 >= 600 {
			return p.dim, false
		}
		return p.lit, false
	case ledBad:
		ms := m.Now.UnixMilli() % 1200
		if m.Motion && (ms < 200 || ms >= 400 && ms < 600) {
			return p.err | Reverse, false
		}
		return p.err, false
	}
	return 0, false
}

var spinner = []string{"|", "/", "-", "\\"}

// chips are the state line (the web UI's chips): what is on right now.
func (m *Model) chips() []chip {
	st := m.Status
	if st == nil {
		return nil
	}
	var c []chip
	stateLabel := m.stateLabel()
	if st.AlarmRinging {
		c = append(c, chip{ledBad, "Ringing", 0, false, 0})
	}
	if !st.HaConnected {
		c = append(c, chip{ledBad, "Assistant offline", 0, false, 0})
	} else {
		var spin rune
		if m.Motion && st.State != "idle" {
			spin = []rune(spinner[m.Now.UnixMilli()/150%4])[0]
		}
		c = append(c, chip{ledOK, stateLabel, 0, false, spin})
	}
	if st.MicMuted {
		t := "Mic muted"
		if st.MicMutedSwitch {
			t += " (switch)"
		}
		c = append(c, chip{ledWarn, t, 0, false, 0})
	} else {
		c = append(c, chip{ledOK, "Mic on", 0, false, 0})
	}
	c = append(c, chip{ledOff, "Volume " + strconv.Itoa(pct(st.Volume)) + "%", 0, false, 0})
	if st.NowPlaying != nil && st.NowPlaying.Title != "" {
		t := "Playing"
		if st.NowPlaying.Paused {
			t = "Paused"
		}
		c = append(c, chip{ledOff, t, 0, false, 0})
	}
	if st.NightActive {
		c = append(c, chip{ledOff, "Night mode", 0, false, 0})
	}
	if st.Dnd {
		c = append(c, chip{ledOff, "Do not disturb", 0, false, 0})
	}
	return c
}

// chipLines lays the chips on lines of at most width columns, each chip as
// its LED cells and its text.
func (m *Model) chipLines(width int) [][]chipCell {
	var lines [][]chipCell
	var cur []chipCell
	used := 0
	for _, c := range m.chips() {
		attr, off := m.ledStyle(c.led)
		led := ledText(c.led, off)
		if c.spin != 0 {
			led = "[" + string(c.spin) + "]"
		}
		cells := []chipCell{{led, attr}, {" " + c.text, 0}}
		n := runeLen(led) + 1 + runeLen(c.text)
		if used > 0 && used+3+n > width {
			lines = append(lines, cur)
			cur, used = nil, 0
		}
		if used > 0 {
			cells = append([]chipCell{{"  ", 0}}, cells...)
			n += 2
		}
		cur = append(cur, cells...)
		used += n
	}
	if len(cur) > 0 || len(lines) == 0 {
		lines = append(lines, cur)
	}
	return lines
}

// ledText is an LED slot: [*] lit, [ ] hollow, [?] needs a look, [!] error.
func ledText(l led, off bool) string {
	switch {
	case off:
		return "[ ]"
	case l == ledOK:
		return "[*]"
	case l == ledWarn:
		return "[?]"
	case l == ledBad:
		return "[!]"
	}
	return "[ ]"
}

// stateLabel words the assistant state like the web UI (responding is
// thinking first, then speaking: as the eyes see it).
func (m *Model) stateLabel() string {
	switch MoodOf(m.Status.State, m.since, m.Now) {
	case MoodListening:
		return "Listening"
	case MoodThinking:
		return "Thinking"
	case MoodSpeaking:
		return "Speaking"
	}
	return "Ready"
}

type service struct {
	name string
	led  led
	text string
}

// drawService: "LED Name    detail" with the detail at a fixed column.
func (m *Model) drawService(s *Screen, x, y int, sv service, width int) {
	attr, off := m.ledStyle(sv.led)
	s.Write(x, y, ledText(sv.led, off), attr)
	s.Write(x+4, y, Cut(sv.name, 19), 0)
	if width > 26 {
		s.Write(x+24, y, Cut(sv.text, width-24), 0)
	}
}

// drawServiceHead: "LED Name" alone (narrow layout; the detail follows).
func (m *Model) drawServiceHead(s *Screen, x, y int, sv service) {
	attr, off := m.ledStyle(sv.led)
	x = s.Write(x, y, ledText(sv.led, off), attr)
	s.Write(x, y, " "+sv.name, 0)
}

// services are the dashboard's tiles with the web UI's LED rules.
func (m *Model) services() []service {
	st := m.Status
	if st == nil {
		return nil
	}
	stateLabel := strings.ToLower(m.stateLabel())
	voice := service{"Voice", ledOK, ""}
	switch {
	case !st.HaConnected:
		voice.led, voice.text = ledBad, "Waiting for Home Assistant"
	case st.MicMuted:
		voice.led, voice.text = ledWarn, "Microphone muted"
	case !st.MicAlive:
		voice.led, voice.text = ledBad, "No audio from the microphone"
	default:
		voice.text = strings.Join(st.WakeWords, ", ") + " · " + stateLabel
		if lw := st.LastWake; lw != nil {
			if lw.Kind == "detected" {
				voice.text += " · heard " + lw.Word + ", " + ago(lw.Age)
			} else {
				voice.text += " · almost heard " + lw.Word + " (" + strconv.FormatFloat(lw.Score, 'f', 2, 64) + "), " + ago(lw.Age)
			}
		}
	}
	ha := service{"Home Assistant", ledBad, "Not connected"}
	if st.HaConnected {
		ha.led = ledOK
		ha.text = "Connected"
		if c := st.HaClient; c != "" {
			if i := strings.Index(c, "("); i > 0 {
				c = strings.TrimSpace(c[:i])
			}
			ha.text += " · " + c
		}
	}
	ma := service{"Music Assistant", ledOff, "Off"}
	switch {
	case !st.SendspinEnabled:
	case st.SendspinPlaying:
		ma.led, ma.text = ledOK, "Playing"
	case st.SendspinServer:
		ma.led, ma.text = ledOK, "Connected"
	default:
		ma.led, ma.text = ledWarn, "Waiting for Music Assistant"
	}
	tm := service{"Time", ledOff, ""}
	switch {
	case st.TimeSet != nil && !*st.TimeSet:
		tm.led, tm.text = ledBad, "Not set, alarms wait"
		if st.TimeApprox {
			tm.text = "Approximate, alarms wait"
		}
	case st.TimeSource == "none":
		tm.text = "No time source"
	case st.LastSync && st.LastSyncAge < 7*3600: // HA re-sends the time every 6 h
		tm.led, tm.text = ledOK, "From "+st.LastSyncSource+", "+ago(st.LastSyncAge)
	case st.LastSync:
		tm.led, tm.text = ledWarn, "From "+st.LastSyncSource+", "+ago(st.LastSyncAge)
	default:
		tm.led, tm.text = ledWarn, "Not synced yet"
	}
	wx := service{"Weather", ledOff, "Not set"}
	if st.WeatherEntity != "" {
		wx.text = "Updated " + ago(st.WeatherAge)
		if st.WeatherAge >= 0 && st.WeatherAge < 6*3600 {
			wx.led = ledOK
		} else {
			wx.led = ledWarn
			if st.WeatherAge < 0 {
				wx.text = "No data yet"
			} else {
				wx.text = "No update for " + dur(st.WeatherAge)
			}
		}
	}
	wf := service{"Wi-Fi", ledBad, "No signal"}
	if st.WifiDbm != nil && *st.WifiDbm != 0 {
		sig := *st.WifiDbm
		wf.led = ledWarn
		if sig >= -67 {
			wf.led = ledOK
		}
		wf.text = "Connected"
		if m.SSID != "" {
			wf.text = m.SSID
		}
		if len(st.IP) > 0 {
			wf.text += " · " + st.IP[0]
		}
		wf.text += " · " + strconv.Itoa(sig) + " dBm"
	}
	return []service{ha, voice, ma, tm, wx, wf}
}

// weatherText: "3 °C · Partly cloudy · updated 5m ago", or that none is set.
func (m *Model) weatherText() string {
	st := m.Status
	if st == nil {
		return ""
	}
	if st.WeatherEntity == "" {
		return "No weather entity set"
	}
	label := weatherLabel[st.WeatherCondition]
	if label == "" {
		label = st.WeatherCondition
	}
	t := st.WeatherTemp
	if t == "" {
		t = "-"
	}
	out := t + " · " + label
	if st.WeatherAge >= 0 {
		out += " · updated " + ago(st.WeatherAge)
	}
	return out
}

// roomText: light, display, night light.
func (m *Model) roomText() string {
	st := m.Status
	if st == nil {
		return ""
	}
	var parts []string
	if st.AmbientLight != nil {
		parts = append(parts, "light "+strconv.Itoa(int(*st.AmbientLight))+"%")
	}
	if st.DisplayOff {
		parts = append(parts, "display off")
	} else {
		parts = append(parts, "display "+strconv.Itoa(st.DisplayBrightness)+"/16")
	}
	if st.NightLight > 0 {
		parts = append(parts, "night light "+strconv.Itoa(int(st.NightLight/2.55+.5))+"%")
	}
	return strings.Join(parts, " · ")
}

// sunText: "sunset 16:55, sunrise 08:52".
func (m *Model) sunText() string {
	st := m.Status
	if st == nil || st.Sunset == "" {
		return ""
	}
	return "sunset " + st.Sunset + ", sunrise " + st.Sunrise
}

// playingText: what plays now, if anything.
func (m *Model) playingText() string {
	st := m.Status
	if st == nil || st.NowPlaying == nil || st.NowPlaying.Title == "" {
		return ""
	}
	np := st.NowPlaying
	out := "Playing: " + np.Title
	if np.Detail != "" {
		out += " · " + np.Detail
	}
	if np.Paused {
		out = "Paused: " + np.Title
	}
	return out
}

// deviceLines: the figures the web UI's rings show, as text, then the alarm.
func (m *Model) deviceLines() []string {
	st := m.Status
	if st == nil {
		return nil
	}
	var parts []string
	if st.SocTemp > 0 {
		parts = append(parts, strconv.FormatFloat(st.SocTemp, 'f', 1, 64)+" °C")
	}
	if st.MemTotalMB > 0 {
		parts = append(parts, strconv.Itoa(st.MemAvailableMB)+" MB free of "+strconv.Itoa(st.MemTotalMB))
	}
	if st.Load != "" {
		parts = append(parts, "load "+st.Load)
	}
	if st.CPUMHz > 0 { // the page's CPU line: speed now, range, governor
		parts = append(parts, "CPU "+strconv.Itoa(st.CPUMHz)+" MHz ("+strconv.Itoa(st.CPUMinMHz)+"-"+strconv.Itoa(st.CPUMaxMHz)+", "+st.CPUGovernor+")")
	}
	out := []string{strings.Join(parts, " · ")}
	parts = parts[:0]
	if st.Uptime > 0 {
		parts = append(parts, "up "+dur(st.Uptime))
	}
	if st.ClockdUptime > 0 {
		parts = append(parts, "clockd "+dur(st.ClockdUptime))
	}
	if st.Timezone != "" {
		tz := "UTC" + m.Clock().Format("-07:00")
		if !st.TimezoneKnown {
			tz += " (no zone from HA yet)"
		}
		parts = append(parts, tz)
	}
	if st.Health != nil && st.Health.State == "ok" {
		parts = append(parts, "health good")
	}
	out = append(out, strings.Join(parts, " · "))
	if st.Health != nil {
		for _, i := range st.Health.Items {
			out = append(out, i.Text)
		}
	}
	return append(out, m.alarmText())
}

// alarmText: the next alarm and when, or a snooze in force.
func (m *Model) alarmText() string {
	if m.Alarms == nil {
		return ""
	}
	a := m.Alarms
	if a.SnoozedUntil != "" {
		if t, err := time.Parse(time.RFC3339, a.SnoozedUntil); err == nil {
			return "Snoozed until " + hhmm(t)
		}
	}
	n := a.Next
	if n == nil || n.At == "" {
		return "No alarm set"
	}
	at, err := time.Parse(time.RFC3339, n.At)
	if err != nil {
		return "Next alarm " + n.Label
	}
	days := ""
	for _, al := range a.Alarms {
		if al.ID == n.ID {
			days = dayList(al.Days)
		}
	}
	out := "Next alarm " + hhmm(at)
	if days != "" {
		out += " " + days
	}
	if n.Label != "" {
		out += " · " + n.Label
	}
	if in := at.Sub(m.Clock()); in > 0 { // was Clock().Sub(at): never shown
		out += " · in " + untilText(in)
	}
	return out
}
