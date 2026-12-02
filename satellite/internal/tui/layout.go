package tui

import (
	"strconv"
	"strings"
	"time"
)

// The Home tab: btop's structure, boxes with titles filling the screen.
//
//	╭─ Clock ──────────────────────╮╭─ Assistant ──────────────────────╮
//	│  ___   ___     ___   ___     ││ ● Ready      Okay Nabu            │
//	│ |   | |   | . |   | |   |    ││ ● Mic on     last wake 12m ago    │
//	│ |___| |___|   |___| |___|    ││ Volume  ████████░░░░  43%         │
//	│  Monday 30 November   1 °C   │╰──────────────────────────────────╯
//	╰──────────────────────────────╯╭─ Next alarm ─────────────────────╮
//	╭─ Services ───────────────────╮│ 07:00  Mon to Fri     in 19 h     │
//	│ ● Home Assistant  2026.11.3  │╰──────────────────────────────────╯
//	│ ○ Music Assistant off        │╭─ Device ─────────────────────────╮
//	│ ● Wi-Fi  -43 dBm  ▂▄▆█       ││ 44 °C ▂▃▃▄▃▂  load 0.91  up 1h 8m │
//	╰──────────────────────────────╯╰──────────────────────────────────╯

type homeBox struct {
	name  string
	r     Rect
	draw  func(m *Model, s *Screen)
	focus bool
}

// homeLayout places the boxes for a screen size. From 80 columns: the
// Clock, the next alarm and the services on the left, the assistant and the
// device on the right; each box is as tall as its content, the spare rows
// go to the Clock (up to a few, to centre the face) and the services on the
// left and to the device's graphs on the right, so no frame stands empty.
// Below 80 columns the boxes stack and the ones that do not fit are left out
// from the bottom.
func (m *Model) homeLayout(w, h int) []homeBox {
	top, bottom := 2, h-2 // between the tab bar and the key bar
	st := m.Status
	has := func(ok bool) int {
		if ok {
			return 1
		}
		return 0
	}
	playing := has(st != nil && m.playingText() != "")
	nServices := len(m.services())
	if st == nil {
		nServices = 1
	}
	clock := homeBox{"Clock", Rect{}, (*Model).homeClock, true}
	assistant := homeBox{"Assistant", Rect{}, (*Model).homeAssistant, false}
	services := homeBox{"Services", Rect{}, (*Model).homeServices, false}
	alarm := homeBox{"Next alarm", Rect{}, (*Model).homeAlarm, false}
	device := homeBox{"Device", Rect{}, (*Model).homeDevice, false}
	if w >= 80 && bottom-top >= 18 {
		lw := max(40, min(56, (w-3)/2))
		rx, rw := lw+2, w-lw-3
		face := FaceFor(m.U(), lw-4, bottom-top-14)
		_, fh := face.Dims()
		clockH := fh + 4 // frame, face, two text lines
		alarmH := 2 + m.nextAlarmRows()
		servH := 2 + nServices
		spare := bottom - top - clockH - alarmH - servH
		if spare > 0 {
			extra := min(spare, 4)
			clockH += extra
			servH += spare - extra
		}
		asstH := 2 + 4 + playing
		return []homeBox{
			{clock.name, Rect{1, top, lw, clockH}, clock.draw, true},
			{alarm.name, Rect{1, top + clockH, lw, alarmH}, alarm.draw, false},
			{services.name, Rect{1, top + clockH + alarmH, lw, max(3, bottom-(top+clockH+alarmH))}, services.draw, false},
			{assistant.name, Rect{rx, top, rw, asstH}, assistant.draw, false},
			{device.name, Rect{rx, top + asstH, rw, max(3, bottom-(top+asstH))}, device.draw, false},
		}
	}
	// stacked: the clock with the face that fits, then the rest until the key bar
	_, fh := FaceFor(m.U(), w-4, 7).Dims()
	boxes := []homeBox{clock, alarm, assistant, services, device}
	heights := []int{fh + 4, 2 + m.nextAlarmRows(), 2 + 4 + playing, 2 + nServices, 7}
	y := top
	var out []homeBox
	for i, b := range boxes {
		hh := min(heights[i], bottom-y)
		if hh < 3 {
			break
		}
		out = append(out, homeBox{b.name, Rect{1, y, w - 2, hh}, b.draw, i == 0})
		y += hh
	}
	return out
}

// drawDash paints the Home tab.
func (m *Model) drawDash(s *Screen) {
	if m.Status == nil && m.teaser == nil {
		// nothing read yet: say what we are doing, not the PC's time
		_, ud, _ := m.arrows()
		_ = ud
		in := s.Sub(m.box(s, Rect{1, 2, s.W - 2, s.H - 4}, "Clock", true))
		msg := "Connecting..."
		if m.Err != "" {
			msg = m.Err
		}
		in.Write(0, 0, Cut(msg, in.W), m.palette().err)
		return
	}
	for _, b := range m.homeLayout(s.W, s.H) {
		in := m.box(s, b.r, b.name, b.focus)
		if in.W > 0 && in.H > 0 {
			b.draw(m, s.Sub(in))
		}
	}
}

// homeClock: the time in big block digits, centred, the date and the
// weather under it, then the room (or what plays) dim.
func (m *Model) homeClock(s *Screen) {
	if f := m.liveFace(); f != nil {
		m.homeLiveFace(s, f)
		return
	}
	p := m.palette()
	face := FaceFor(m.U(), s.W-2, s.H-2) // two rows stay for the date and the room
	fw, fh := face.Dims()
	lines := 2
	top := max(0, (s.H-fh-1-lines)/2) // centred in the spare rows
	g, colon := m.faceGlyphs()
	face.Draw(s, max(0, (s.W-fw)/2), top, g, colon, p.showUnlit, p.seg, p.segOff)
	y := top + fh + 1
	if s.H-y < lines {
		y = top + fh
	}
	center := func(y int, text string, a Attr) {
		if y >= 0 && y < s.H && text != "" {
			text = Cut(text, s.W)
			s.Write((s.W-runeLen(text))/2, y, text, a)
		}
	}
	date := m.Clock().Format("Monday 2 January")
	if wx := m.weatherShort(); wx != "" && runeLen(date)+3+runeLen(wx) <= s.W {
		date += " · " + wx
	}
	center(y, date, p.val)
	extra := ""
	for _, part := range strings.Split(m.roomText(), " · ") { // whole parts only
		if next := strings.TrimPrefix(extra+" · "+part, " · "); runeLen(next) <= s.W {
			extra = next
		}
	}
	if np := m.playingText(); np != "" {
		extra = np
	}
	center(y+1, extra, p.dim)
}

// weatherShort: "1 °C Cloudy" for the Clock box (the age goes to Services).
func (m *Model) weatherShort() string {
	st := m.Status
	if st == nil || st.WeatherEntity == "" || st.WeatherTemp == "" {
		return ""
	}
	label := weatherLabel[st.WeatherCondition]
	if label == "" {
		label = st.WeatherCondition
	}
	return strings.TrimSpace(st.WeatherTemp + " " + label)
}

// homeAssistant: the chips as rows, the volume as a gauge.
func (m *Model) homeAssistant(s *Screen) {
	p := m.palette()
	st := m.Status
	y := 0
	if y < s.H {
		x := m.led(s, 0, y, ledOK, false)
		x = s.Write(x, y, " "+Pad(m.stateLabel(), 14), p.val)
		if st != nil {
			s.Write(x, y, Cut(strings.Join(st.WakeWords, ", "), s.W-x), p.dim)
		}
		y++
	}
	if y < s.H {
		ml := ledOK
		if st == nil || !st.MicAlive {
			ml = ledBad
		}
		x := m.led(s, 0, y, ml, st != nil && st.MicMuted)
		label := "Mic off"
		if st != nil && st.MicAlive && !st.MicMuted {
			label = "Mic on"
		}
		x = s.Write(x, y, " "+Pad(label, 14), p.val)
		if st != nil && st.LastWake != nil {
			s.Write(x, y, Cut("last wake "+ago(st.LastWake.Age), s.W-x), p.dim)
		}
		y++
	}
	if y < s.H && st != nil {
		s.Write(0, y, Pad("Volume", 7), p.dim)
		x := m.gauge(s, 7, y, max(4, min(16, s.W-14)), st.Volume, strconv.Itoa(pct(st.Volume))+"%", false)
		_ = x
		y++
	}
	if y < s.H && st != nil {
		x := m.led(s, 0, y, ledOK, !st.NightActive)
		x = s.Write(x, y, " Night mode ", p.val)
		if st.Dnd {
			x = m.led(s, x+1, y, ledOK, false) + s.Write(x+1, y, " Do not disturb", p.val)
		}
		if st.MicMutedSwitch {
			x = m.led(s, x+1, y, ledWarn, false) + s.Write(x+1, y, " hw mute", p.val)
		}
		y++
	}
	if y < s.H && st != nil && st.AlarmRinging {
		m.led(s, 0, y, ledBad, false)
		s.Write(3, y, Cut("Alarm ringing: the clock's buttons stop or snooze it", s.W-3), p.err)
		y++
	}
	if y < s.H {
		if np := m.playingText(); np != "" {
			x := m.led(s, 0, y, ledOK, false)
			s.Write(x+1, y, Cut(np, s.W-x-1), p.val)
		} else if lw := st.LastWake; lw != nil && lw.Word != "" {
			s.Write(0, y, Cut("Last: "+lw.Kind+" "+lw.Word+" "+strconv.FormatFloat(lw.Score, 'f', 2, 64), s.W), p.dim)
		}
	}
}

// homeServices: a row per service with its LED and one detail.
func (m *Model) homeServices(s *Screen) {
	p := m.palette()
	if m.Status == nil {
		return
	}
	for i, sv := range m.services() {
		if i >= s.H {
			s.Write(0, s.H-1, Pad("… "+strconv.Itoa(len(m.services())-s.H+1)+" more", s.W), p.dim)
			return
		}
		off := sv.led == ledOff
		x := m.led(s, 0, i, sv.led, off)
		x = s.Write(x, i, " "+Pad(Cut(sv.name, 17), 17), p.val)
		if s.W-x > 0 {
			s.Write(x, i, Cut(shortDetail(sv.name, sv.text), s.W-x), p.dim)
		}
	}
}

// shortDetail words a service's detail for a narrow box.
func shortDetail(name, text string) string {
	last := func() string {
		if i := strings.LastIndex(text, " · "); i >= 0 {
			return text[i+3:]
		}
		return text
	}
	switch name {
	case "Home Assistant":
		if i := strings.LastIndexByte(text, ' '); i >= 0 && text != "Not connected" {
			return text[i+1:] // the version
		}
	case "Time":
		if i := strings.IndexByte(text, ','); i >= 0 {
			return strings.TrimSpace(text[i+1:]) // "58m ago"
		}
		return strings.TrimPrefix(text, "From ")
	case "Voice", "Wi-Fi":
		return strings.TrimSpace(last())
	}
	return strings.TrimSpace(text)
}

// nextAlarmRows: the Next alarm box's content rows (the time and countdown,
// the snooze, skipped alarms).
func (m *Model) nextAlarmRows() int {
	n := 1
	if m.Alarms != nil {
		if m.Alarms.SnoozedUntil != "" {
			n++
		}
		for _, a := range m.Alarms.Alarms {
			if a.Skip != "" && a.On {
				n++
			}
		}
	}
	return min(n, 3)
}

// homeAlarm: the next alarm with its countdown, the snooze, skipped ones.
func (m *Model) homeAlarm(s *Screen) {
	p := m.palette()
	if m.Status == nil || m.Alarms == nil {
		s.Write(0, 0, Cut(m.alarmText(), s.W), p.dim)
		return
	}
	a := m.Alarms
	y := 0
	if n := a.Next; n != nil && n.At != "" {
		if at, err := time.Parse(time.RFC3339, n.At); err == nil {
			x := s.Write(0, y, hhmm(at), p.val)
			when := ""
			for _, al := range a.Alarms {
				if al.ID == n.ID {
					when = dayList(al.Days)
				}
			}
			if n.Label != "" {
				when = strings.TrimSpace(when + " · " + n.Label)
			}
			left := ""
			if in := at.Sub(m.Clock()); in > 0 {
				left = "in " + untilText(in)
			}
			if left != "" && s.W-runeLen(left) > x+2 {
				s.Write(s.W-runeLen(left), y, left, p.val)
			}
			s.Write(x+2, y, Cut(when, max(0, s.W-x-3-runeLen(left))), p.dim)
		}
	} else {
		s.Write(0, y, "No alarm set", p.dim)
	}
	y++
	if a.SnoozedUntil != "" && y < s.H {
		if t, err := time.Parse(time.RFC3339, a.SnoozedUntil); err == nil {
			s.Write(0, y, Cut("Snoozed until "+hhmm(t), s.W), p.val)
			y++
		}
	}
	for _, al := range a.Alarms {
		if y >= s.H {
			break
		}
		if al.Skip != "" && al.On {
			s.Write(0, y, Cut(al.Time+" skipped on "+al.Skip, s.W), p.dim)
			y++
		}
	}
}

// untilText words a time left as the web UI's alarm list does: "45 min",
// "19 h 54 min".
func untilText(d time.Duration) string {
	mins := int(d.Minutes() + 0.5)
	if mins < 60 {
		return strconv.Itoa(mins) + " min"
	}
	return strconv.Itoa(mins/60) + " h " + strconv.Itoa(mins%60) + " min"
}

// homeDevice: temperature and load with their graphs (taller when the box
// has the rows), then memory, Wi-Fi and uptime as label/value rows.
func (m *Model) homeDevice(s *Screen) {
	p := m.palette()
	st := m.Status
	if st == nil {
		return
	}
	const lw = 7 // the label column
	row := func(y int, label, value string) int {
		if y >= s.H {
			return s.W
		}
		s.Write(0, y, Pad(label, lw), p.dim)
		return s.Write(lw, y, Cut(value, s.W-lw), p.val)
	}
	fixed := 3 // memory, Wi-Fi, uptime
	gh := max(1, min(10, (s.H-fixed)/2))
	temp := "-"
	if st.SocTemp != 0 {
		temp = strconv.FormatFloat(st.SocTemp, 'f', 1, 64) + " °C"
	}
	load := strings.SplitN(st.Load, " ", 2)[0]
	y := 0
	for _, g := range []struct {
		label, value string
		hist         []float64
		lo, span     float64 // the scale: lo to lo+span (wider if the history is); temperature 30-80 °C
	}{{"Temp", temp, m.Hist.Temp, 30, 50}, {"Load", load, m.Hist.Load, 0, 2}} {
		x := row(y, g.label, g.value)
		gx := max(x+2, lw+9)
		m.graph(s, gx, y, s.W-gx, min(gh, s.H-y), g.hist, g.lo, g.span)
		y += gh
	}
	mem := strconv.Itoa(st.MemAvailableMB) + " of " + strconv.Itoa(st.MemTotalMB) + " MB free"
	row(y, "Memory", mem)
	y++
	wifi := "no signal"
	if st.WifiDbm != nil {
		wifi = m.wifiBars(*st.WifiDbm) + " " + strconv.Itoa(*st.WifiDbm) + " dBm"
	}
	row(y, "Wi-Fi", wifi)
	y++
	row(y, "Up", dur(st.Uptime)+" · clockd "+dur(st.ClockdUptime))
}
