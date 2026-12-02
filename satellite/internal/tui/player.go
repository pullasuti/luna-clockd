package tui

import (
	"sort"
	"strconv"
	"strings"
)

// The player view (key 4): what plays now, the USB drive's songs and the
// radio's stations in one list. Enter plays the chosen entry; the keys of
// the web UI's player (pause, skip, stop, tune, favourite, search) work
// on what plays. Everything here makes sound on the clock: test silently.

// PlayerUI is the view's state and the parameters of its last request.
type PlayerUI struct {
	Sel    int
	Radio  *Radio
	USB    *USB
	Lib    *Library
	Loaded bool
	Hz     int // the tune cursor, Hz on the 0.1 MHz raster

	Path   string
	Queue  []string
	Paused bool
	Steps  int
	Favs   []int

	InBtns bool // the focus is on the Now playing card's buttons (Btn the one)
	Btn    int
	Filter string // the songs shown: title or artist containing it
	Typing bool   // typing the filter
}

// npSources names a now-playing source as the web page does (NP_SRC).
var npSources = map[string]string{"fm": "FM radio", "usb": "USB drive", "dlna": "DLNA", "url": "Home Assistant", "sleep": "Sleep sound", "music_assistant": "Music Assistant"}

// playingSource: what plays now ("" nothing).
func (m *Model) playingSource() string {
	if m.Status == nil || m.Status.NowPlaying == nil || m.Status.NowPlaying.Title == "" {
		return ""
	}
	return m.Status.NowPlaying.Source
}

// playerButtons: the Now playing card's controls, for what plays.
func (m *Model) playerButtons() []sysButton {
	var b []sysButton
	switch m.playingSource() {
	case "usb":
		pause := "Pause"
		if m.Status.NowPlaying.Paused {
			pause = "Resume"
		}
		shuffle := map[bool]string{true: "Shuffle: on", false: "Shuffle: off"}[m.Status.UsbShuffle]
		rp := m.Status.UsbRepeat
		if rp == "" {
			rp = "off"
		}
		b = append(b, sysButton{"Previous", 'p'}, sysButton{pause, ' '}, sysButton{"Next", 'n'}, sysButton{"Stop", 'x'},
			sysButton{shuffle, 's'}, sysButton{"Repeat: " + rp, 'e'})
	case "fm":
		b = append(b, sysButton{"Previous station", 'p'}, sysButton{"Next station", 'n'}, sysButton{"Stop", 'x'})
	case "":
	default:
		b = append(b, sysButton{"Stop", 'x'})
	}
	if r := m.Play.Radio; r != nil && r.Found && !r.Searching {
		b = append(b, sysButton{"Find stations", 'F'})
	}
	return b
}

// nextStation: the listed station after (dir 1) or before (-1) the one
// playing, wrapping (the page's FM next/previous).
func (m *Model) nextStation(dir int) int {
	r := m.Play.Radio
	if r == nil || len(r.Stations) == 0 {
		return 0
	}
	hz := make([]int, 0, len(r.Stations))
	for _, s := range r.Stations {
		hz = append(hz, s.Hz)
	}
	sort.Ints(hz)
	cur := r.Playing
	if dir > 0 {
		for _, h := range hz {
			if h > cur {
				return h
			}
		}
		return hz[0]
	}
	for i := len(hz) - 1; i >= 0; i-- {
		if hz[i] < cur {
			return hz[i]
		}
	}
	return hz[len(hz)-1]
}

// entry is one line of the list: a song (usb) or a station (hz).
type entry struct {
	usb    bool
	path   string
	hz     int
	title  string
	artist string
	secs   int
}

// mhz words a frequency: 91.2 MHz.
func mhz(hz int) string {
	return strconv.FormatFloat(float64(hz)/1e6, 'f', 1, 64) + " MHz"
}

// entries is the list: USB songs, then favourites, then the other stations.
func (m *Model) entries() []entry {
	var out []entry
	pl := m.Play
	if pl.Lib != nil && pl.USB != nil && pl.USB.Mounted {
		q := strings.ToLower(pl.Filter)
		for _, t := range pl.Lib.Tracks {
			if q != "" && !strings.Contains(strings.ToLower(t.Title+" "+t.Artist+" "+t.Path), q) {
				continue
			}
			out = append(out, entry{usb: true, path: t.Path, title: t.Title, artist: t.Artist, secs: t.Secs})
		}
	}
	if r := pl.Radio; r != nil && r.Found {
		names := map[int]string{}
		for _, st := range r.Stations {
			names[st.Hz] = st.Name
		}
		for _, hz := range r.Favs {
			out = append(out, entry{hz: hz, title: mhz(hz), artist: names[hz]})
		}
		rest := []int{}
		for _, st := range r.Stations {
			if !contains(r.Favs, st.Hz) {
				rest = append(rest, st.Hz)
			}
		}
		sort.Ints(rest)
		for _, hz := range rest {
			out = append(out, entry{hz: hz, title: mhz(hz), artist: names[hz]})
		}
	}
	return out
}

func contains(xs []int, x int) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
}

// radioHz is where the tune cursor starts: what plays, else the last
// station, else the first favourite, else the band's start.
func (r *Radio) startHz() int {
	switch {
	case r.Playing != 0:
		return r.Playing
	case r.Last != 0:
		return r.Last
	case len(r.Favs) > 0:
		return r.Favs[0]
	case len(r.Band) == 2:
		return r.Band[0]
	}
	return 0
}

// keyPlayer handles a key on the player view.
func (m *Model) keyPlayer(e Event) {
	pl := &m.Play
	es := m.entries()
	if pl.Sel >= len(es) {
		pl.Sel = max(0, len(es)-1)
	}
	r := pl.Radio
	if pl.Typing { // the song filter
		switch e.Kind {
		case KeyRune:
			if e.R >= 0x20 && e.R != 0x7f && len([]rune(pl.Filter)) < 40 {
				pl.Filter += string(e.R)
				pl.Sel = 0
			}
		case KeyBackspace:
			if f := []rune(pl.Filter); len(f) > 0 {
				pl.Filter = string(f[:len(f)-1])
			}
		case KeyEnter:
			pl.Typing = false
		case KeyEsc:
			pl.Typing, pl.Filter = false, ""
		}
		return
	}
	bs := m.playerButtons()
	if pl.InBtns && len(bs) == 0 {
		pl.InBtns = false
	}
	if pl.InBtns { // the card's buttons: a row, Left/Right walk it
		pl.Btn = max(0, min(pl.Btn, len(bs)-1))
		switch e.Kind {
		case KeyLeft:
			pl.Btn = max(0, pl.Btn-1)
			return
		case KeyRight:
			pl.Btn = min(len(bs)-1, pl.Btn+1)
			return
		case KeyDown, KeyEsc:
			pl.InBtns = false
			return
		case KeyUp:
			return
		case KeyEnter:
			e = Event{Kind: KeyRune, R: bs[pl.Btn].key}
		}
	}
	switch e.Kind {
	case KeyUp:
		if pl.Sel == 0 && len(bs) > 0 {
			pl.InBtns = true
			return
		}
		pl.Sel = max(0, pl.Sel-1)
	case KeyDown:
		pl.Sel = min(max(0, len(es)-1), pl.Sel+1)
	case KeyEsc:
		if pl.Filter != "" {
			pl.Filter, pl.Sel = "", 0
		}
	case KeyLeft, KeyRight: // the other list: the songs (left), the stations (right)
		wantUSB := e.Kind == KeyLeft
		for i, en := range es {
			if en.usb == wantUSB {
				if pl.Sel >= len(es) || es[pl.Sel].usb != wantUSB {
					pl.Sel = i
				}
				break
			}
		}
	case KeyEnter:
		if pl.Sel < len(es) {
			en := es[pl.Sel]
			if en.usb {
				pl.Path = en.path
				pl.Queue = pl.Queue[:0]
				for _, x := range es[pl.Sel:] {
					if x.usb {
						pl.Queue = append(pl.Queue, x.path)
					}
				}
				m.Act = actUsbPlay
			} else {
				pl.Hz = en.hz
				m.Act = actRadioPlay
			}
		}
	case KeyRune:
		switch e.R {
		case 'k':
			pl.Sel = max(0, pl.Sel-1)
		case 'j':
			pl.Sel = min(max(0, len(es)-1), pl.Sel+1)
		case ' ':
			if m.playingSource() == "usb" { // the radio has no pause
				pl.Paused = !m.Status.NowPlaying.Paused
				m.Act = actUsbPause
			}
		case 'n', 'p':
			dir := map[rune]int{'n': 1, 'p': -1}[e.R]
			switch m.playingSource() {
			case "usb":
				pl.Steps = dir
				m.Act = actUsbSkip
			case "fm":
				if hz := m.nextStation(dir); hz != 0 {
					pl.Hz = hz
					m.Act = actRadioPlay
				}
			}
		case 's':
			if m.playingSource() == "usb" {
				m.Act, m.ActName = actUsbOpts, "shuffle:"+map[bool]string{true: "off", false: "on"}[m.Status.UsbShuffle]
			}
		case 'e':
			if m.playingSource() == "usb" {
				next := map[string]string{"off": "all", "all": "one", "one": "off"}[m.Status.UsbRepeat]
				if next == "" {
					next = "all"
				}
				m.Act, m.ActName = actUsbOpts, "repeat:"+next
			}
		case 'L':
			if r != nil && r.Stream != "" {
				m.ask("Make a new stream link? The old one stops working for whoever has it.", func(m *Model) { m.Act = actRadioLink })
			}
		case 'x':
			if m.playingSource() != "" {
				m.fire("stop_playing", 0)
			}
		case 'f':
			if r != nil && pl.Hz != 0 {
				favs := []int{}
				for _, hz := range r.Favs {
					if hz != pl.Hz {
						favs = append(favs, hz)
					}
				}
				if len(favs) == len(r.Favs) && len(favs) < 6 {
					favs = append(favs, pl.Hz)
				}
				pl.Favs, r.Favs = favs, favs // shown at once; the answer confirms
				m.Act = actRadioFavs
			}
		case '/':
			if pl.Lib != nil && len(pl.Lib.Tracks) > 0 {
				pl.Typing = true
			}
		case 'F':
			if r != nil && r.Found && !r.Searching {
				m.Act = actRadioSearch
			}
		case '-':
			m.tune(-1)
		case '+', '=':
			m.tune(1)
		}
	}
}

// tune steps the radio 0.1 MHz down (-1) or up (+1), wrapping at the band's
// ends. On - and +: an arrow never changes a value outside an edit.
func (m *Model) tune(dir int) {
	pl := &m.Play
	r := pl.Radio
	if r != nil && r.Found && pl.Hz != 0 {
		d := dir * 100000
		hz := pl.Hz + d
		if len(r.Band) == 2 {
			if hz < r.Band[0] {
				hz = r.Band[1]
			} else if hz > r.Band[1] {
				hz = r.Band[0]
			}
		}
		pl.Hz = hz
		m.Act = actRadioPlay
	}
}

// drawPlayer paints the Player tab: what plays (with the USB socket and the
// radio) over the USB songs, the stations beside them (wide) or under them.
func (m *Model) drawPlayer(s *Screen) {
	pl := m.Play
	es := m.entries()
	var usb, radio []int
	for i, en := range es {
		if en.usb {
			usb = append(usb, i)
		} else {
			radio = append(radio, i)
		}
	}
	wide := s.W >= 100
	np := panel{name: "Now playing", summary: m.playingText(), rows: m.nowPlayingRows(s.W), draw: m.drawNowPlaying}
	if np.summary == "" {
		np.summary = "nothing plays"
	}
	if !pl.Loaded {
		m.drawPanels(s, []panel{np}, 0, false, 0)
		return
	}
	ssum := strconv.Itoa(len(usb)) + " songs"
	if pl.Filter != "" || pl.Typing {
		ssum += " matching \"" + pl.Filter + "\""
	}
	songs := panel{name: "USB songs", summary: ssum, rows: -1,
		draw: func(s *Screen) {
			m.drawEntries(s, es, usb, "No songs: plug in a drive with music (USB socket in host mode)")
		}}
	stations := panel{name: "Stations", summary: strconv.Itoa(len(radio)) + " stations", rows: -1, col: 1,
		draw: func(s *Screen) {
			m.drawEntries(s, es, radio, "No stations: search them on the web page's FM radio card")
		}}
	if !wide {
		songs.rows, stations.rows = max(1, len(usb)), max(1, len(radio))
	}
	focus := 1
	if pl.Sel < len(es) && !es[pl.Sel].usb {
		focus = 2
	}
	m.drawPanels(s, []panel{np, songs, stations}, focus, wide, 0)
}

// drawNowPlaying: what plays, the USB socket, the radio, the tuner.
func (m *Model) drawNowPlaying(s *Screen) {
	p := m.palette()
	W := s.W
	pl := m.Play
	y := 0
	st := m.Status
	src := m.playingSource()
	line := func(t string, a Attr) {
		if y < s.H {
			s.Write(0, y, Cut(t, W), a)
		}
		y++
	}
	if src == "" {
		line("Nothing plays", p.dim)
	} else {
		np := st.NowPlaying
		t := np.Title
		if np.Paused {
			t += "  (paused)"
		}
		line(t, p.val|Bold)
		sub := []string{}
		if np.Detail != "" {
			sub = append(sub, np.Detail)
		}
		if n := npSources[src]; n != "" {
			sub = append(sub, n)
		} else {
			sub = append(sub, src)
		}
		if src == "usb" {
			if st.UsbTotal > 0 {
				sub = append(sub, strconv.Itoa(st.UsbTrack)+" of "+strconv.Itoa(st.UsbTotal))
			}
			if st.UsbDuration > 0 {
				sub = append(sub, secs(int(st.UsbElapsed))+" / "+secs(int(st.UsbDuration)))
			}
		}
		if r := pl.Radio; src == "fm" && r != nil {
			if r.Stereo {
				sub = append(sub, "stereo")
			} else {
				sub = append(sub, "mono")
			}
			if !r.Speaker {
				sub = append(sub, "only on the stream link")
			}
			if r.Listeners > 0 {
				sub = append(sub, strconv.Itoa(r.Listeners)+" listening")
			}
		}
		line(strings.Join(sub, " · "), p.dim)
	}
	if !pl.Loaded {
		line("Loading...", p.dim)
		return
	}
	// the card's controls, a row
	if bs := m.playerButtons(); len(bs) > 0 {
		x := 0
		for k, b := range bs {
			label := "[ " + b.label + " ]"
			if b.key != ' ' {
				label = "[ " + b.label + "  " + string(b.key) + " ]"
			}
			if x+runeLen(label) > W {
				y++
				x = 0
			}
			a := p.val
			if pl.InBtns && pl.Btn == k && m.View == ViewPlayer {
				a = p.sel
			}
			kk := k
			m.click(s, x, y, runeLen(label), func(m *Model) { m.Play.InBtns, m.Play.Btn = true, kk; m.Key(Event{Kind: KeyEnter}) })
			x = s.Write(x, y, label, a) + 1
		}
		y++
	}
	if r := pl.Radio; r != nil {
		text := ""
		switch {
		case r.Stick == "" && !r.Found:
			text = "FM: no radio stick (plug one in; System › USB: USB drive)"
		case r.Searching:
			text = "FM: searching… " + strconv.Itoa(pct(r.Progress)) + " %"
		case r.Found && pl.Hz != 0:
			text = "Tune " + mhz(pl.Hz) + "   - and + step 0.1 MHz"
		}
		if r.Error != "" {
			text += "  (" + r.Error + ")"
		}
		if text != "" {
			line(text, p.dim)
		}
		if r.Stream != "" && (r.Playing != 0 || src == "fm") {
			line("Stream link: http://"+m.Host+r.Stream+"   (L makes a new one)", p.dim)
		}
	}
	if pl.USB != nil && (pl.Lib == nil || pl.Lib.Count == 0) {
		t := usbText(pl.USB)
		if u := pl.USB; u.Mode == "host" && !u.Mounted && !u.Switching && pl.Radio != nil && pl.Radio.Found && len(u.Attached) <= 1 {
			t = "the radio stick, no drive" // the only thing in the socket
		}
		line("USB: "+t, p.dim)
	} else if pl.Lib != nil && pl.Lib.Scanning {
		line("USB: reading the drive…", p.dim)
	}
	if pl.Typing {
		line("Filter the songs: "+pl.Filter+"_   Enter: keep  Esc: clear", p.val)
	}
}

// nowPlayingRows: the card's height, its content drawn once off screen
// (the buttons wrap on a narrow card).
func (m *Model) nowPlayingRows(w int) int {
	if w >= 100 {
		w = w / 2
	}
	t := NewScreen(max(20, w-4), 12)
	hits := m.hits
	m.drawNowPlaying(t)
	m.hits = hits // the clicks recorded off screen are not real
	for y := t.H - 1; y >= 0; y-- {
		if !t.Blank(y) {
			return y + 1
		}
	}
	return 1
}

// drawEntries paints the entries idx of es (songs or stations); the window
// follows the chosen one.
func (m *Model) drawEntries(s *Screen, es []entry, idx []int, empty string) {
	p := m.palette()
	W := s.W
	if len(idx) == 0 {
		s.Write(0, 0, Cut(empty, W), p.dim)
		return
	}
	sel := 0
	for k, i := range idx {
		if i == m.Play.Sel {
			sel = k
		}
	}
	tw := max(10, min(36, W/2))
	first := window(sel, len(idx), s.H)
	for y, k := 0, first; k < len(idx) && y < s.H; y, k = y+1, k+1 {
		i := idx[k]
		en := es[i]
		if y == s.H-1 && k < len(idx)-1 {
			s.Write(0, y, Cut("... "+strconv.Itoa(len(idx)-k)+" more", W), p.dim)
			break
		}
		mark, a := "  ", Attr(0)
		if i == m.Play.Sel {
			mark, a = "> ", p.sel
		}
		ii := i
		m.click(s, 0, y, W, func(m *Model) { m.Play.Sel = ii })
		s.Write(0, y, mark, a)
		s.Write(2, y, Pad(Cut(en.title, tw), tw), a)
		x := tw + 4
		if en.usb {
			if W > x+8 {
				s.Write(x, y, Cut(en.artist, W-x-8), p.dim)
				s.WriteRight(y, secs(en.secs), p.dim)
			}
		} else if en.artist != "" && W > x {
			s.Write(x, y, Cut(en.artist, W-x), p.dim)
		}
	}
}

// usbText words the socket's state like the web UI's panel.
func usbText(u *USB) string {
	switch {
	case u.Switching:
		return "switching"
	case u.Mode == "host" && u.Mounted:
		return "drive on " + u.Device
	case u.Mode == "host":
		if len(u.Attached) > 0 {
			return "no drive on it: " + strings.Join(u.Attached, ", ") // the web panel's words
		}
		return "host mode, no drive"
	case u.Mode == "device":
		return "device mode"
	case u.Mode == "adb":
		return "adb mode"
	case u.Mode == "off":
		return "off"
	}
	return u.Mode
}

func secs(s int) string {
	if s <= 0 {
		return ""
	}
	return strconv.Itoa(s/60) + ":" + Pad(strconv.Itoa(s%60), 2)
}

var playerHints = "Enter play  space pause  n/p next/prev  x stop  Left/Right tune  f fav  Esc back"
