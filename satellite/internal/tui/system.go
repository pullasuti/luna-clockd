package tui

import (
	"os"
	"sort"
	"strconv"
	"strings"
)

// The system pages (key 6): a menu, then one page at a time, each reading
// its own endpoint when it opens (and, for the logs, every poll while
// "follow" is on). Nothing here changes the clock without a y/n answer:
// switching or forgetting a Wi-Fi network, revoking a login (the exact one
// chosen), going back to the previous version; installing an update needs
// the word "install" typed. Wi-Fi connections are the one change the web
// UI warns about: a wrong password or a network out of reach loses the
// clock until it is back on the old one.

const (
	sysMenu = iota
	sysLogs
	sysWake
	sysWifi
	sysUpdate
	sysSessions
	sysSSH
	sysProcs
	sysUSB
	sysHA
	sysModels
	sysBackup
)

var sysPages = []string{"Logs", "Wake word history", "Wi-Fi", "Update", "Login sessions", "SSH keys", "Processes", "USB", "Home Assistant", "Wake word models", "Settings backup"}

// SystemUI is the pages' state.
type SystemUI struct {
	Page, Sel   int  // the page shown (1-8; sysMenu 0 only before the tab opened) and the row in it
	In          bool // the focus is in the page (else on the menu, the page shown beside it)
	Loaded      bool
	Logs        []string
	Follow      bool
	Raw         bool   // the log as the lines are, not formatted
	ProcsAll    bool   // kernel threads and helpers listed too
	ProcsCmd    bool   // command lines instead of descriptions
	NewKey      string // typed text an action sends once (an SSH key, a password, a token), then dropped
	PwSet       bool   // a password login is set (GET /api/auth/methods)
	Pending     *PendingLogin
	HA          *HAInfo
	HATest      *HATest
	ESPKey      string // the ESPHome encryption key, shown on request only
	Models      []WakeModel
	Restore     *Restore // a read backup waiting for Apply
	Mic         *MicLevel
	Filter      string
	Typing      bool // a filter, a Wi-Fi password, the install word
	Text        string
	Confirm     string // what a y/n answer is waited for (revoke, forget, switch, revert)
	Wake        *WakeHistory
	Wifi        *WifiInfo
	Nets        []WifiNetwork
	Update      *UpdateInfo
	Sessions    []Session
	SSH         *SSHInfo
	Procs       *Procs
	USB         *USB
	Scanning    bool
	RevokeID    string // the login a y revokes
	ConnectSSID string
	Pw          string // a typed Wi-Fi password: used once, then dropped
}

// sysLoad asks the app to read the page that just opened.
func (m *Model) sysLoad() {
	m.Sys.Loaded = false
	m.Act = actSysLoad
}

// keySystem handles a key on the menu and the pages.
func (m *Model) keySystem(e Event) {
	s := &m.Sys
	if s.Typing {
		switch e.Kind {
		case KeyRune:
			limit := 64
			if s.Confirm == "sshkey" {
				limit = 2048 // a public key, pasted
			}
			if e.R >= 0x20 && e.R != 0x7f && len([]rune(s.Text)) < limit {
				s.Text += string(e.R)
			}
		case KeyBackspace:
			if r := []rune(s.Text); len(r) > 0 {
				s.Text = string(r[:len(r)-1])
			}
		case KeyEnter:
			m.sysTyped()
		case KeyEsc:
			s.Typing, s.Text = false, ""
			s.Confirm = ""
		}
		return
	}
	if !s.In { // the menu: moving shows the page at once
		page := max(sysLogs, s.Page)
		switch e.Kind {
		case KeyUp:
			page = max(sysLogs, page-1)
		case KeyDown:
			page = min(len(sysPages), page+1)
		case KeyEnter, KeyRight:
			s.Page, s.In, s.Sel = page, true, 0
			return
		case KeyRune:
			switch {
			case e.R == 'k':
				page = max(sysLogs, page-1)
			case e.R == 'j':
				page = min(len(sysPages), page+1)
			case e.R == ' ':
				s.Page, s.In, s.Sel = page, true, 0
				return
			}
		}
		if page != s.Page {
			s.Page, s.Sel = page, 0
			s.ESPKey, s.HATest = "", nil // a secret is shown only while its page is
			m.sysLoad()
		}
		return
	}
	switch e.Kind {
	case KeyEsc, KeyLeft: // back to the menu, the page stays shown
		s.In, s.Sel = false, 0
		return
	case KeyUp:
		s.Sel = max(0, s.Sel-1)
	case KeyDown:
		s.Sel = min(m.sysRows()-1, s.Sel+1)
	case KeyEnter:
		if b := s.Sel - m.sysCount(); b >= 0 && b < len(m.sysButtons()) {
			if k := m.sysButtons()[b].key; k != 0 {
				m.keySystem(Event{Kind: KeyRune, R: k}) // a button is its shortcut
			} else {
				m.Note, m.NoteUntil = "Not possible now: "+m.sysButtons()[b].label, m.Now.Add(4e9)
			}
			return
		}
		m.sysEnter()
	case KeyRune:
		if m.sysPageKey(e.R) {
			return
		}
		switch e.R {
		case 'k':
			s.Sel = max(0, s.Sel-1)
		case 'j':
			s.Sel = min(m.sysRows()-1, s.Sel+1)
		case 'f':
			if s.Page == sysLogs {
				s.Follow = !s.Follow
				if s.Follow {
					m.sysLoad()
				}
			}
		case 'r':
			if s.Page == sysLogs {
				s.Raw = !s.Raw
			}
		case 'm':
			if s.Page == sysUSB && m.sysHasButton('m') {
				host := s.USB.Mode != "host"
				q := "Switch the USB socket to USB drive? (adb over the USB cable stops until it switches back; adb over Wi-Fi is not affected)"
				if !host && s.USB.hasADB() {
					q = "Switch the USB socket back to adb? (a USB drive or the radio stick goes offline)"
				} else if !host {
					q = "Switch the USB socket off? (a USB drive or the radio stick goes offline)"
				}
				m.ask(q, func(m *Model) {
					m.Act, m.ActName = actSysOp, map[bool]string{true: "usb:host", false: "usb:adb"}[host]
				})
			}
		case 'a':
			if s.Page == sysSSH && s.SSH != nil && s.SSH.Available {
				s.Typing, s.Text, s.Confirm = true, "", "sshkey"
			}
		case 'o':
			if s.Page == sysSSH && s.SSH != nil && s.SSH.Available {
				on := !s.SSH.Enabled
				m.Act, m.ActName = actSysOp, map[bool]string{true: "ssh:on", false: "ssh:off"}[on]
			}
		case '/':
			if s.Page == sysLogs {
				s.Typing, s.Text = true, s.Filter
			}
		case 'c':
			if s.Page == sysLogs {
				s.Filter = ""
			} else if m.sysHasButton('c') {
				m.Act = actUpdateOp
				m.ActName = "check"
			}
		case 's':
			if s.Page == sysWifi {
				m.Act = actWifiScan
			}
		case 'e':
			if s.Page == sysProcs {
				s.ProcsAll, s.Sel = !s.ProcsAll, 0
			}
		case 'w':
			if s.Page == sysProcs {
				s.ProcsCmd = !s.ProcsCmd
			}
		case 'h':
			if s.Page == sysWifi {
				s.Typing, s.Text, s.Confirm = true, "", "hiddenssid"
			}
		case 't':
			if s.Page == sysWifi && m.sysHasButton('t') {
				su := m.Status.Setup
				if su.Active {
					m.fire("setup_mode", 0)
					break
				}
				kind := "an open network"
				if su.Secured {
					kind = "a network with a password"
				}
				m.ask("Start the setup hotspot? It is "+kind+" next to the clock, and its page works only after the action button on the clock was held. It turns off by itself after 10 minutes unused.", func(m *Model) {
					m.fire("setup_mode", 1)
				})
			}
		case 'd':
			if s.Page == sysWifi && s.Sel < len(s.Wifi.Saved) {
				id, name := s.Wifi.Saved[s.Sel].ID, s.Wifi.Saved[s.Sel].SSID
				m.ask("Forget the Wi-Fi network \""+name+"\"?", func(m *Model) {
					m.Act, m.ActName = actWifiOp, "forget:"+strconv.Itoa(id)
				})
			} else if s.Page == sysUpdate && m.sysHasButton('d') {
				m.Act = actUpdateOp
				m.ActName = "download"
			}
		case 'v':
			if s.Page == sysUpdate && m.sysHasButton('v') {
				m.ask("Go back to clockd "+s.Update.Prev+"? Settings that only the newer version knows may be lost. The clock restarts.", func(m *Model) {
					m.Act, m.ActName = actUpdateOp, "revert"
				})
			}
		case 'x':
			if s.Page == sysUpdate && m.sysHasButton('x') {
				m.Act = actUpdateOp
				m.ActName = "cancel"
			}
		case 'z':
			if s.Page == sysUpdate && m.sysHasButton('z') {
				m.Act, m.ActName = actUpdateOp, "dismiss"
			}
		case 'u':
			if s.Page == sysUpdate && m.sysHasButton('u') {
				s.Typing, s.Text, s.Confirm = true, "", "package"
			}
		case 'i':
			if s.Page == sysUpdate && m.sysHasButton('i') {
				s.Typing, s.Text = true, ""
				s.Confirm = "install" // Enter with "install" typed does it
			}
		}
	}
}

func (m *Model) sysOpen(page int) {
	m.Sys.ESPKey = ""
	m.Sys.Page, m.Sys.Sel, m.Sys.In = page, 0, true
	m.sysLoad()
}

// sysButton is an action of a page, drawn as a button inside it (Up/Down
// reach it, Enter presses it) with its letter as the shortcut.
type sysButton struct {
	label string
	key   rune
}

// sysButtons: the open page's actions, as its state allows them.
func (m *Model) sysButtons() []sysButton {
	s := m.Sys
	switch s.Page {
	case sysLogs:
		b := []sysButton{{"Follow", 'f'}, {"Filter…", '/'}, {"Raw lines", 'r'}}
		if s.Follow {
			b[0].label = "Stop following"
		}
		if s.Raw {
			b[2].label = "Formatted"
		}
		if s.Filter != "" {
			b = append(b, sysButton{"Clear the filter", 'c'})
		}
		return b
	case sysWifi:
		b := []sysButton{{"Scan for networks", 's'}, {"Other / hidden network…", 'h'}}
		if su := m.Status; su != nil && su.Setup != nil && su.Setup.Available {
			if su.Setup.Active {
				b = append(b, sysButton{"Turn the setup hotspot off", 't'})
			} else {
				b = append(b, sysButton{"Turn the setup hotspot on", 't'})
			}
		}
		return b
	case sysSessions:
		var b []sysButton
		if s.Pending != nil {
			b = append(b, sysButton{"Approve the login from " + s.Pending.Browser + " (" + s.Pending.IP + ")", 'A'}, sysButton{"Deny it", 'D'})
		}
		if s.PwSet {
			b = append(b, sysButton{"Change the password…", 'P'}, sysButton{"Remove the password login", 'X'})
		} else {
			b = append(b, sysButton{"Set a password login…", 'P'})
		}
		return append(b, sysButton{"Log out this TUI", 'L'})
	case sysHA:
		b := []sysButton{{"Show the ESPHome encryption key", 'K'}, {"Set the access token…", 'T'}}
		if h := s.HA; h != nil && h.TokenSet {
			b[1].label = "Replace the access token…"
			b = append(b, sysButton{"Remove the token", 'X'})
		}
		if h := s.HA; h != nil && h.Configured {
			b = append(b, sysButton{"Test the connection", 'C'})
		}
		if t := s.HATest; t != nil && t.Fingerprint != "" {
			b = append(b, sysButton{"Trust this certificate", 'U'})
		}
		return b
	case sysBackup:
		b := []sysButton{{"Save the settings to a file…", 'S'}, {"Restore from a file…", 'O'}}
		if r := s.Restore; r != nil {
			if len(r.Changed) > 0 {
				b = append(b, sysButton{"Apply the backup", 'Y'})
			}
			b = append(b, sysButton{"Cancel", 'N'})
		}
		return b
	case sysProcs:
		b := []sysButton{{"Show kernel threads and helpers", 'e'}, {"Show command lines", 'w'}, {"Restart clockd", 'R'}}
		if s.ProcsAll {
			b[0].label = "Hide kernel threads and helpers"
		}
		if s.ProcsCmd {
			b[1].label = "Show descriptions"
		}
		return b
	case sysUSB:
		if u := s.USB; u != nil && !u.Switching {
			if u.Mode != "host" {
				return []sysButton{{"Switch the socket to USB drive", 'm'}}
			}
			if len(u.Attached) > 0 { // adb or off only once nothing is plugged in (the page's rule): shown, greyed
				to := "back to adb"
				if !u.hasADB() {
					to = "off"
				}
				return []sysButton{{"Switch the socket " + to + " (unplug " + strings.Join(u.Attached, ", ") + " first)", 0}}
			}
			if u.hasADB() {
				return []sysButton{{"Switch the socket back to adb", 'm'}}
			}
			return []sysButton{{"Switch the socket off", 'm'}}
		}
	case sysSSH:
		if h := s.SSH; h != nil && h.Available {
			b := []sysButton{{"Add a key…", 'a'}, {"Turn SSH on", 'o'}}
			if h.Enabled {
				b[1].label = "Turn SSH off"
			}
			return b
		}
	case sysUpdate:
		u := s.Update
		if u == nil {
			return nil
		}
		var b []sysButton
		if p := u.Pending; p != nil {
			if len(p.Changed) > 0 {
				if p.Downgrade {
					b = append(b, sysButton{"Install the older version…", 'i'})
				} else {
					b = append(b, sysButton{"Install and restart…", 'i'})
				}
			}
			b = append(b, sysButton{"Cancel", 'x'})
		}
		if u.Online.Enabled {
			b = append(b, sysButton{"Check now", 'c'})
			if u.Online.Available && u.Pending == nil {
				l := "Download clockd " + u.Online.Latest
				if u.Online.Size > 0 {
					l += " (" + strconv.FormatFloat(u.Online.Size/1048576, 'f', 1, 64) + " MB)"
				}
				b = append(b, sysButton{l, 'd'})
			}
		}
		if u.Pending == nil {
			b = append(b, sysButton{"Install a package file…", 'u'})
		}
		if u.Prev != "" && u.Trial == "" {
			b = append(b, sysButton{"Go back to " + u.Prev, 'v'})
		}
		if u.Failed != "" {
			b = append(b, sysButton{"Dismiss", 'z'})
		}
		return b
	}
	return nil
}

// sysPageKey: the letters of the pages added last (each page its own;
// a letter does only what one of its buttons would). True: handled.
func (m *Model) sysPageKey(r rune) bool {
	s := &m.Sys
	if !m.sysHasButton(r) {
		return false
	}
	switch s.Page {
	case sysSessions:
		switch r {
		case 'A':
			code := s.Pending.Code
			m.ask("Approve the login from "+s.Pending.Browser+" ("+s.Pending.IP+")? Its code is "+code+": check it is the one that browser shows.", func(m *Model) {
				m.Act, m.ActName = actSysOp, "auth:approve:"+code
			})
		case 'D':
			m.Act, m.ActName = actSysOp, "auth:deny"
		case 'P':
			s.Typing, s.Text, s.Confirm = true, "", "newpw"
		case 'X':
			m.ask("Remove the password login? Logging in then needs the button on the clock again.", func(m *Model) {
				m.Act, m.ActName = actSysOp, "auth:nopassword"
			})
		case 'L':
			m.ask("Log this TUI out of the clock?", func(m *Model) { m.Act, m.ActName = actSysOp, "auth:logout" })
		}
	case sysHA:
		switch r {
		case 'K':
			m.Act, m.ActName = actSysOp, "ha:key"
		case 'T':
			s.Typing, s.Text, s.Confirm = true, "", "hatoken"
		case 'X':
			m.ask("Remove the Home Assistant access token? Weather and the other things the clock asks Home Assistant for stop.", func(m *Model) {
				m.Act, m.ActName = actSysOp, "ha:notoken"
			})
		case 'C':
			s.HATest = nil
			m.Act, m.ActName = actSysOp, "ha:test"
		case 'U':
			fp := s.HATest.Fingerprint
			m.ask("Trust the certificate "+fp+" ("+s.HATest.Subject+")? Only if it is your Home Assistant's.", func(m *Model) {
				m.cfgSet("ha_api.tls_fingerprint", fp)
				m.Sys.HATest = nil
				m.Note, m.NoteUntil = "Trusted: test the connection again once it is saved", m.Now.Add(5e9)
			})
		}
	case sysBackup:
		switch r {
		case 'S':
			name := "lenovo-clock"
			if m.Status != nil && m.Status.EsphomeName != "" {
				name = m.Status.EsphomeName
			}
			s.Typing, s.Confirm = true, "backupsave"
			s.Text = "~/" + name + "-settings-" + m.Now.Format("2006-01-02") + ".json"
		case 'O':
			s.Typing, s.Text, s.Confirm = true, "", "backupread"
		case 'Y':
			n := len(s.Restore.Changed)
			m.ask("Apply the backup? "+strconv.Itoa(n)+" settings change.", func(m *Model) { m.Act, m.ActName = actSysOp, "backup:apply" })
		case 'N':
			s.Restore = nil
		}
	case sysProcs:
		if r == 'R' {
			m.ask("Restart clockd? The face, the voice and this page pause for a few seconds.", func(m *Model) { m.fire("restart", 0) })
		}
	default:
		return false
	}
	return true
}

// sysProcList: the processes shown, busiest first, and how many kernel
// threads and helpers the list hides.
func (m *Model) sysProcList() (list []Proc, hidden int) {
	if m.Sys.Procs == nil {
		return nil, 0
	}
	for _, e := range m.Sys.Procs.Processes {
		if e.Kernel || e.Helper {
			hidden++
			if !m.Sys.ProcsAll {
				continue
			}
		}
		list = append(list, e)
	}
	sort.SliceStable(list, func(i, j int) bool { return list[i].CPU > list[j].CPU })
	return list, hidden
}

// sysHasButton: the open page offers this action now (a letter key does
// only what a button would).
func (m *Model) sysHasButton(k rune) bool {
	for _, b := range m.sysButtons() {
		if b.key == k {
			return true
		}
	}
	return false
}

// sysRows: the rows Up/Down walk on a page: its list, then its buttons.
func (m *Model) sysRows() int { return m.sysCount() + len(m.sysButtons()) }

// sysCount: the rows a page's Up/Down walk.
func (m *Model) sysCount() int {
	s := m.Sys
	switch s.Page {
	case sysWifi:
		if s.Wifi == nil {
			return 0
		}
		return len(s.Wifi.Saved) + len(s.Nets)
	case sysSessions:
		return len(s.Sessions)
	case sysProcs:
		l, _ := m.sysProcList()
		return len(l)
	case sysWake:
		if s.Wake == nil {
			return 0
		}
		return len(s.Wake.Events)
	case sysSSH:
		if s.SSH == nil {
			return 0
		}
		return len(s.SSH.Keys)
	case sysModels:
		return len(s.Models)
	}
	return 0
}

// sysEnter: what Enter does on the chosen row.
func (m *Model) sysEnter() {
	s := &m.Sys
	switch s.Page {
	case sysWifi:
		if s.Sel < len(s.Wifi.Saved) { // a saved network: what to do with it
			n := s.Wifi.Saved[s.Sel]
			id, name := n.ID, n.SSID
			var opts []string
			var do []func(m *Model)
			if !n.Current {
				opts = append(opts, "Switch to it")
				do = append(do, func(m *Model) {
					m.ask("Switch to the Wi-Fi network \""+name+"\"? (a wrong one loses the clock until it is back on the old one)", func(m *Model) {
						m.Act, m.ActName = actWifiOp, "switch:"+strconv.Itoa(id)
					})
				})
			}
			opts = append(opts, "Forget it")
			do = append(do, func(m *Model) {
				m.ask("Forget the Wi-Fi network \""+name+"\"?", func(m *Model) {
					m.Act, m.ActName = actWifiOp, "forget:"+strconv.Itoa(id)
				})
			})
			m.dropdown(name, opts, -1, func(m *Model, i int) { do[i](m) })
			return
		}
		_, nets := m.sysWifiRows() // the scanned ones that are not saved, as drawn
		if n := s.Sel - len(s.Wifi.Saved); n < len(nets) {
			if nets[n].Security == "open" {
				ssid := nets[n].SSID
				m.ask("Join the open Wi-Fi network \""+ssid+"\"?", func(m *Model) {
					m.Sys.ConnectSSID = ssid
					m.Act = actWifiConnect
				})
			} else {
				s.Typing, s.Text = true, ""
				s.Confirm = "password"
			}
		}
	case sysModels:
		if s.Sel >= 0 && s.Sel < len(s.Models) {
			md := s.Models[s.Sel]
			on := m.wakeActive()
			has := false
			for _, id := range on {
				has = has || id == md.ID
			}
			verbs := []string{"Switch on"}
			if has {
				verbs[0] = "Switch off"
			} else if !md.HA && md.Source != "" {
				verbs = append(verbs, "Remove from the clock…")
			}
			m.dropdown(md.Phrase, verbs, -1, func(m *Model, i int) {
				switch {
				case i == 1:
					m.ask("Remove \""+md.Phrase+"\" from the clock?", func(m *Model) { m.Act, m.ActName = actSysOp, "wake:remove:"+md.ID })
				case has && len(on) == 1:
					m.Note, m.NoteUntil = "At least one wake word must stay on", m.Now.Add(4e9)
				case has:
					var next []any
					for _, id := range on {
						if id != md.ID {
							next = append(next, id)
						}
					}
					m.cfgSet("wake_words", next)
				case len(on) >= 2:
					m.Note, m.NoteUntil = "Up to two wake words at a time; switch one off first", m.Now.Add(4e9)
				default:
					next := []any{}
					for _, id := range on {
						next = append(next, id)
					}
					m.cfgSet("wake_words", append(next, md.ID))
				}
			})
		}
	case sysSSH:
		if s.SSH != nil && s.Sel >= 0 && s.Sel < len(s.SSH.Keys) {
			k := s.SSH.Keys[s.Sel]
			m.dropdown(k.Type+" "+k.Comment, []string{"Remove this key"}, -1, func(m *Model, _ int) {
				m.ask("Remove this key? It can no longer log in.", func(m *Model) {
					m.Act, m.ActName = actSysOp, "ssh:remove:"+k.Fingerprint
				})
			})
		}
	case sysSessions:
		if s.Sel < len(s.Sessions) && !s.Sessions[s.Sel].Current {
			se := s.Sessions[s.Sel]
			m.ask("Revoke the login \""+se.Label+"\" from "+se.IP+"?", func(m *Model) {
				m.Sys.RevokeID = se.ID
				m.Act = actRevoke
			})
		}
	}
}

// sysTyped: Enter in a typing field.
func (m *Model) sysTyped() {
	s := &m.Sys
	text := strings.TrimSpace(s.Text)
	s.Typing, s.Text = false, ""
	switch s.Confirm {
	case "hiddenssid":
		s.Confirm = ""
		if text != "" {
			s.ConnectSSID = "\x00hidden:" + text
			s.Typing, s.Confirm = true, "hiddenpw"
		}
	case "hiddenpw":
		s.Confirm = ""
		s.Pw = text
		ssid := s.ConnectSSID
		name := strings.TrimPrefix(ssid, "\x00hidden:")
		m.ask("Join the hidden Wi-Fi network \""+name+"\"? (a wrong name or password loses the clock until it is back on the old one)", func(m *Model) {
			m.Sys.ConnectSSID = ssid
			m.Act = actWifiConnect
		})
	case "password":
		s.Confirm = ""
		s.Pw = text
		n := s.Sel - len(s.Wifi.Saved)
		_, nets := m.sysWifiRows()
		if n < len(nets) {
			ssid := nets[n].SSID
			m.ask("Join the Wi-Fi network \""+ssid+"\" with the typed password?", func(m *Model) {
				m.Sys.ConnectSSID = ssid
				m.Act = actWifiConnect
			})
		}
	case "newpw":
		s.Confirm = ""
		if len([]rune(text)) < 8 {
			m.Note, m.NoteUntil = "A password has at least 8 characters", m.Now.Add(4e9)
			break
		}
		s.NewKey = text
		m.Act, m.ActName = actSysOp, "auth:password"
	case "backupsave", "backupread":
		op := map[string]string{"backupsave": "backup:save:", "backupread": "backup:read:"}[s.Confirm]
		s.Confirm = ""
		if text != "" {
			m.Act, m.ActName = actSysOp, op+homePath(text)
		}
	case "hatoken":
		s.Confirm = ""
		if text != "" {
			s.NewKey = text
			m.Act, m.ActName = actSysOp, "ha:token"
		}
	case "sshkey":
		s.Confirm = ""
		if text != "" {
			s.NewKey = text
			m.Act, m.ActName = actSysOp, "ssh:add"
		}
	case "package":
		s.Confirm = ""
		if text != "" {
			m.Act, m.ActName = actUpdateOp, "upload:"+homePath(text)
		}
	case "install":
		if text == "install" {
			s.Confirm = ""
			m.Act = actUpdateOp
			m.ActName = "install"
			if p := s.Update.Pending; p != nil && p.Downgrade {
				m.ActName = "install-older"
			}
		} else {
			m.Note, m.NoteUntil = "Type \"install\" to install", m.Now.Add(3e9)
			s.Confirm = ""
		}
	default:
		if s.Page == sysLogs {
			s.Filter = text
		}
	}
}

// sysWifiRows: the saved networks, then the scanned ones that are not saved.
func (m *Model) sysWifiRows() (rows []string, nets []WifiNetwork) {
	s := m.Sys
	for _, n := range s.Wifi.Saved {
		mark := ""
		if n.Current {
			mark = "  (in use)"
		}
		rows = append(rows, strconv.Itoa(n.ID)+"  "+n.SSID+mark)
	}
	for _, n := range s.Nets {
		if n.Saved {
			continue
		}
		mark := ""
		if n.Current {
			mark = "  (in use)"
		}
		rows = append(rows, "   "+n.SSID+"  "+strconv.Itoa(n.Signal)+" dBm "+m.wifiBars(n.Signal)+"  "+channel(n.Freq)+"  "+n.Security+mark)
		nets = append(nets, n)
	}
	return rows, nets
}

// ---- drawing ----

func (m *Model) drawSystem(s *Screen) {
	chosen := max(0, m.Sys.Page-1)
	menu := panel{name: "System", summary: sysPages[chosen], rows: len(sysPages), draw: m.drawSysMenu}
	page := panel{name: sysPages[chosen], rows: -1, col: 1, draw: m.drawSysPage}
	focus := 0
	if m.Sys.In {
		focus = 1
	}
	wide := s.W >= 60
	leftW := max(22, min(26, s.W/4))
	if !wide && focus == 1 {
		menu.fold = true // the page gets the room; the menu stays as its title
	}
	m.drawPanels(s, []panel{menu, page}, focus, wide, leftW)
}

// drawSysMenu: the pages; the open one (or the chosen one) marked.
func (m *Model) drawSysMenu(s *Screen) {
	p := m.palette()
	chosen := max(0, m.Sys.Page-1)
	for i, name := range sysPages {
		if i >= s.H {
			break
		}
		mark, a := "  ", Attr(0)
		if i == chosen {
			mark, a = "> ", p.sel
			if m.Sys.In {
				a = p.val // shown: marked, the focus is on the page
			}
		}
		ii := i
		m.click(s, 0, i, s.W, func(m *Model) { m.sysOpen(ii + 1) })
		s.Write(0, i, mark, a)
		s.Write(2, i, Cut(Pad(strconv.Itoa(i+1), 2)+"  "+name, s.W-2), a) // 1-11 in one column
	}
}

// drawSysPage paints the page shown, its buttons at the bottom of the card;
// with the focus on the menu nothing in it is marked.
func (m *Model) drawSysPage(full *Screen) {
	p := m.palette()
	if m.Sys.Typing && m.Sys.Page != sysLogs && full.H > 4 { // the logs have their own filter line
		full.Write(0, full.H-1, Cut(m.sysPrompt(), full.W), p.val)
		full = full.Sub(Rect{0, 0, full.W, full.H - 2})
	}
	bs := m.sysButtons()
	s := full
	if len(bs) > 0 && full.H > len(bs)+2 {
		s = full.Sub(Rect{0, 0, full.W, full.H - len(bs) - 1})
		// the buttons go under the page's content (drawn first, below)
		defer func() {
			y := 0
			for r := s.H - 1; r >= 0; r-- {
				if !s.Blank(r) {
					y = r + 2
					break
				}
			}
			y = min(y, full.H-len(bs))
			n := m.sysCount()
			for i, b := range bs {
				sel := m.Sys.In && m.Sys.Sel == n+i
				a, mark := p.val, "  "
				if sel {
					a, mark = p.sel, "> "
				}
				lbl := "[ " + b.label + "  " + string(b.key) + " ]"
				if b.key == 0 { // not possible now: greyed, no shortcut
					lbl = "[ " + b.label + " ]"
					if !sel {
						a = p.dim
					}
				}
				full.Write(0, y+i, mark, a)
				full.Write(2, y+i, Cut(lbl, full.W-2), a)
				ii := n + i
				m.click(full, 0, y+i, full.W, func(m *Model) { m.Sys.In, m.Sys.Sel = true, ii; m.Key(Event{Kind: KeyEnter}) })
			}
		}()
	}
	if !m.Sys.In { // nothing marked in a page the focus is not in
		sel := m.Sys.Sel
		m.Sys.Sel = -1
		defer func() { m.Sys.Sel = sel }()
	}
	W, H := s.W, s.H
	y := 0
	switch m.Sys.Page {
	case sysMenu:
	case sysLogs:
		m.drawLogs(s, p, y)
	case sysWake:
		if !m.Sys.Loaded {
			s.Write(1, y, "Loading...", p.dim)
			break
		}
		w := m.Sys.Wake
		if w == nil {
			break
		}
		s.Write(1, y, "Sensitivity "+w.Sens+"   "+strconv.Itoa(len(w.Events))+" recent attempts", p.dim)
		y += 2
		events := append([]WakeEvent{}, w.Events...)
		for i, j := 0, len(events)-1; i < j; i, j = i+1, j-1 {
			events[i], events[j] = events[j], events[i] // newest first
		}
		for i, ev := range events {
			if y >= H-1 {
				s.Write(1, H-1, Cut("... "+strconv.Itoa(len(events)-i)+" more", W-2), p.dim)
				break
			}
			mark, a := "  ", Attr(0)
			if i == m.Sys.Sel {
				mark, a = "> ", p.sel
			}
			kind, la := "heard", p.lit
			switch ev.Kind {
			case "detected":
			case "too_quiet": // at the threshold, but below voice.wake_min_level_db
				kind, la = "quiet", p.dim
			default:
				kind, la = "near ", p.dim
			}
			when := ev.At
			if len(when) > 19 {
				when = when[11:19]
			}
			s.Write(1, y, mark, a)
			s.Write(3, y, "["+kind+"]", la)
			s.Write(11, y, when, p.dim)
			word := ev.Word
			if ev.Stop {
				word += " (stop word)"
			}
			if ev.Test {
				word += " test"
			}
			if ev.Playing { // the clock played sound then (the page's ♪)
				word += map[bool]string{true: " ♪", false: " (playing)"}[m.U()]
			}
			s.Write(21, y, Pad(Cut(word, 24), 24), a)
			if W-46 > 0 {
				s.Write(46, y, Cut("score "+strconv.FormatFloat(ev.Score, 'f', 2, 64)+"  needs "+strconv.FormatFloat(ev.Threshold, 'f', 2, 64)+"  "+strconv.FormatFloat(ev.LevelDB, 'f', 0, 64)+" dB", W-46), p.dim)
			}
			y++
		}
	case sysWifi:
		m.drawWifi(s, p, y)
	case sysUpdate:
		m.drawUpdate(s, p, y)
	case sysSessions:
		if !m.Sys.Loaded {
			s.Write(1, y, "Loading...", p.dim)
			break
		}
		for i, se := range m.Sys.Sessions {
			if y >= H-1 {
				break
			}
			mark, a := "  ", Attr(0)
			if i == m.Sys.Sel {
				mark, a = "> ", p.sel
			}
			s.Write(1, y, mark, a)
			s.Write(3, y, Pad(Cut(se.Label, 28), 28), a)
			s.Write(32, y, Pad(Cut(se.IP, 15), 15), p.dim)
			seen := se.LastSeen
			if len(seen) > 19 {
				seen = seen[11:19]
			}
			s.Write(48, y, Cut(se.Method+"  last "+seen+(map[bool]string{true: "  (this TUI)", false: ""})[se.Current], max(0, W-48)), p.dim)
			y++
		}
	case sysSSH:
		if !m.Sys.Loaded {
			s.Write(1, y, "Loading...", p.dim)
			break
		}
		ssh := m.Sys.SSH
		state := "off"
		switch {
		case !ssh.Available:
			state = "not available on this clock"
		case ssh.Running:
			state = "running"
		case ssh.Enabled:
			state = "enabled, waiting for keys"
		}
		s.Write(1, y, "SSH server: "+state+"   (keys only, port 22, when authorized_keys exists)", p.val)
		y += 2
		s.Write(1, y, "Host key: "+Cut(ssh.HostKey, W-4), p.dim)
		y += 2
		s.Write(1, y, strconv.Itoa(len(ssh.Keys))+" of "+strconv.Itoa(ssh.Max)+" authorized keys", p.dim)
		y++
		for i, k := range ssh.Keys {
			if y >= H-1 {
				break
			}
			mark, a := "  ", Attr(0)
			if i == m.Sys.Sel {
				mark, a = "> ", p.sel
			}
			s.Write(1, y, mark, a)
			s.Write(3, y, Pad(Cut(k.Type, 8), 8)+Cut(k.Comment+"  "+k.Fingerprint, W-12), a)
			y++
		}
	case sysProcs:
		if !m.Sys.Loaded {
			s.Write(1, y, "Loading...", p.dim)
			break
		}
		pr := m.Sys.Procs
		list, hidden := m.sysProcList()
		sum := strconv.FormatFloat(pr.CPUBusy, 'f', 1, 64) + " % CPU busy (" + strconv.Itoa(pr.Cores) + " cores) · " +
			strconv.Itoa(pr.MemTotal-pr.MemAvail) + " of " + strconv.Itoa(pr.MemTotal) + " MB memory in use · " +
			strconv.Itoa(len(pr.Processes)-hidden) + " processes"
		if !m.Sys.ProcsAll && hidden > 0 {
			sum += ", " + strconv.Itoa(hidden) + " kernel threads and helpers hidden"
		}
		for _, l := range wrap(sum, W-2) {
			s.Write(1, y, l, p.val)
			y++
		}
		y++
		nw := max(16, W-34)
		s.Write(3, y, Pad("Process", nw)+Pad("CPU", 9)+Pad("Memory", 10)+"Up", p.dim)
		y++
		top := 5.0
		for _, e := range list {
			top = max(top, e.CPU)
		}
		start := window(m.Sys.Sel, len(list), H-1-y)
		for i := start; i < len(list) && y < H-1; i++ {
			e := list[i]
			mark, a := "  ", Attr(0)
			if i == m.Sys.Sel {
				mark, a = "> ", p.sel
			}
			name := e.Name
			s.Write(1, y, mark, a)
			x := s.Write(3, y, Cut(name, nw-1), a|Bold)
			extra := e.Desc
			if m.Sys.ProcsCmd && e.Cmd != "" {
				extra = e.Cmd
			}
			if extra != "" && nw-1-(x-3) > 3 {
				s.Write(x+1, y, Cut(extra, nw-2-(x-3)), p.dim)
			}
			ca := a
			if pr.Cores > 0 && e.CPU >= 100/float64(pr.Cores) {
				ca = p.err
			}
			s.Write(3+nw, y, Pad(strconv.FormatFloat(e.CPU, 'f', 1, 64)+" %", 9), ca)
			mem := ""
			switch {
			case e.MemMB >= 10:
				mem = strconv.FormatFloat(e.MemMB, 'f', 0, 64) + " MB"
			case e.MemMB >= 1:
				mem = strconv.FormatFloat(e.MemMB, 'f', 1, 64) + " MB"
			case !e.Kernel:
				mem = "<1 MB"
			}
			s.Write(12+nw, y, Pad(mem, 10), a)
			s.Write(22+nw, y, Cut(dur(float64(e.UpS)), max(0, W-22-nw)), p.dim)
			y++
		}
	case sysHA:
		m.drawHA(s, p, y)
	case sysModels:
		m.drawModels(s, p, y)
	case sysBackup:
		m.drawBackup(s, p, y)
	case sysUSB:
		if !m.Sys.Loaded {
			s.Write(1, y, "Loading...", p.dim)
			break
		}
		u := m.Sys.USB
		if u == nil {
			break
		}
		// worded as the web page's USB card
		host, adb := u.Mode == "host", u.hasADB()
		att := []string{}
		if host {
			att = u.Attached
		}
		pill, pa, sub := "", p.val, ""
		switch {
		case u.Switching:
			pill = "switching…"
		case host && u.Mounted:
			pill, pa = "USB drive mounted", C(COk)
			sub = u.Device
			if u.SizeBytes != nil && u.FreeBytes != nil {
				sub += " · " + sizeText(*u.SizeBytes-*u.FreeBytes) + " of " + sizeText(*u.SizeBytes) + " used"
			}
		case host:
			switch {
			case u.Error != "":
				pill, pa, sub = "drive not readable", p.err, "A drive is plugged in, but there is "+u.Error
			case len(att) > 0:
				pill, sub = "no drive on it", strings.Join(att, ", ")+" is plugged in"
			default:
				pill, sub = "no drive found", "Plug a drive into the socket; it appears within a few seconds"
			}
		default:
			pill, sub = "off", "Switch to USB drive to play music from a drive"
			if adb {
				pill, sub = "adb", "For adb over a cable and burn mode"
			}
			if u.Error != "" {
				sub = u.Error
			}
		}
		s.Write(1, y, Cut("USB socket: "+pill, W-2), pa|Bold)
		y++
		if sub != "" {
			s.Write(1, y, Cut(sub, W-2), p.dim)
			y++
		}
		y++
		hint := "The socket is unused (a restart switches it back to USB drive)"
		switch {
		case len(att) > 0:
			what := "device"
			if u.Mounted {
				what = "drive"
			}
			hint = "Pull the " + what + " out to switch " + map[bool]string{true: "back to adb", false: "the socket off"}[adb]
		case host:
			hint = "The socket powers a USB drive"
		case adb:
			hint = "The socket is adb over a USB cable (the default after every restart)"
		}
		for _, l := range wrap(hint, W-2) {
			s.Write(1, y, l, p.dim)
			y++
		}
		help := "One socket: a USB drive and adb over a cable exclude each other. A restart always returns to adb."
		if !adb {
			help = "This clock is locked (no adb), so the socket powers a USB drive, also after every restart. Off leaves it unused."
		}
		for _, l := range wrap(help, W-2) {
			s.Write(1, y, l, p.dim)
			y++
		}

	}
}

func (m *Model) drawLogs(s *Screen, p palette, y int) {
	W, H := s.W, s.H
	if !m.Sys.Loaded {
		s.Write(1, y, "Loading...", p.dim)
		return
	}
	// newest last, like a terminal; the last lines fill the screen upwards
	shown := m.Sys.Logs
	if f := strings.ToLower(m.Sys.Filter); f != "" {
		shown = nil
		for _, l := range m.Sys.Logs {
			if strings.Contains(strings.ToLower(l), f) {
				shown = append(shown, l)
			}
		}
	}
	rows := H - 1 - y // the last row: the filter
	if m.Sys.Raw {
		start := max(0, len(shown)-rows)
		for i, l := range shown[start:] {
			a := Attr(0)
			switch {
			case strings.Contains(l, "level=ERROR"):
				a = p.err
			case strings.Contains(l, "level=WARN"):
				a = p.dim
			}
			s.Write(0, y+i, Cut(l, W), a)
		}
	} else {
		lines := logRows(shown)
		start := max(0, len(lines)-rows)
		for i, ll := range lines[start:] {
			m.drawLogLine(s, y+i, ll, p)
		}
	}
	if m.Sys.Typing {
		s.Write(0, H-1, Cut("/"+m.Sys.Text+"_", W), p.val)
	} else if m.Sys.Filter != "" {
		s.Write(0, H-1, Cut("filter: "+m.Sys.Filter+"   c clears", W), p.dim)
	}
}

// sysPrompt: what a typing field on a System page asks for, and the text
// as shown (a password as dots).
func (m *Model) sysPrompt() string {
	t := m.Sys.Text
	q := map[string]string{
		"password":   "Wi-Fi password: ",
		"hiddenssid": "Hidden network's name: ",
		"hiddenpw":   "Password (empty for an open network): ",
		"sshkey":     "Paste the public key: ",
		"package":    "Package file on this computer: ",
		"install":    "Type install to install: ",
		"newpw":      "New password for logging in (8 or more characters): ",
		"hatoken":    "Home Assistant access token (paste it): ",
		"backupsave": "Save to (a file on this computer): ",
		"backupread": "Backup file on this computer: ",
	}[m.Sys.Confirm]
	if m.Sys.Confirm == "password" || m.Sys.Confirm == "hiddenpw" || m.Sys.Confirm == "newpw" || m.Sys.Confirm == "hatoken" {
		t = strings.Repeat("•", len([]rune(t)))
		if !m.U() {
			t = strings.Repeat("*", len([]rune(t)))
		}
	}
	return q + t + "_   Enter: done  Esc: cancel"
}

func (m *Model) drawWifi(s *Screen, p palette, y int) {
	W, H := s.W, s.H
	if !m.Sys.Loaded {
		s.Write(1, y, "Loading...", p.dim)
		return
	}
	st := m.Sys.Wifi.Status
	if st.Job.State != "" {
		s.Write(1, y, Cut("Last change: "+st.Job.State+" "+st.Job.SSID+" "+st.Job.Message, W-2), p.dim)
		y++
	}
	if st.SSID != "" {
		s.Write(1, y, Cut("Network "+st.SSID+"   "+strconv.Itoa(st.Signal)+" dBm "+m.wifiBars(st.Signal)+"   "+channel(st.Freq)+"   "+st.IP, W-2), p.val)
	} else {
		s.Write(1, y, Cut("Not connected ("+st.State+")", W-2), p.err)
	}
	y++
	if su := m.Status; su != nil && su.Setup != nil {
		h := su.Setup
		t := "Setup hotspot: not installed on this clock"
		switch {
		case !h.Available:
		case h.Active:
			t = "Setup hotspot \"" + h.Hotspot + "\": on (" + h.Reason + ")"
		case h.Error != "":
			t = "Setup hotspot: off. Last try: " + h.Error
		default:
			t = "Setup hotspot \"" + h.Hotspot + "\": off"
		}
		s.Write(1, y, Cut(t, W-2), p.dim)
		y++
	}
	y++
	rows, _ := m.sysWifiRows()
	s.Write(1, y, "Saved networks, then nearby ones (Enter on one: what to do)", p.dim)
	y++
	for i, r := range rows {
		if y >= H-1 {
			s.Write(1, H-1, Cut("... "+strconv.Itoa(len(rows)-i)+" more", W-2), p.dim)
			break
		}
		mark, a := "  ", Attr(0)
		if i == m.Sys.Sel {
			mark, a = "> ", p.sel
		}
		s.Write(1, y, mark, a)
		s.Write(3, y, Cut(r, W-3), a)
		y++
	}
}

func (m *Model) drawUpdate(s *Screen, p palette, y int) {
	W := s.W
	if !m.Sys.Loaded {
		s.Write(1, y, "Loading...", p.dim)
		return
	}
	u := m.Sys.Update
	if u == nil {
		return
	}
	line := func(t string, a Attr) {
		for _, l := range wrap(t, W-2) {
			if y < s.H {
				s.Write(1, y, l, a)
			}
			y++
		}
	}
	// the state, worded as the web page's
	switch {
	case u.Trial != "":
		from := strings.Fields(u.Trial)[0]
		t := "Updated from " + from + ". Kept once it has run a minute"
		if u.ConfirmIn > 0 {
			t += " (" + strconv.Itoa(u.ConfirmIn) + " s left)"
		}
		line("clockd "+u.Version+" · trying it out", p.val|Bold)
		line(t+"; otherwise the clock goes back.", p.dim)
	case u.Failed != "":
		f := strings.SplitN(u.Failed, " ", 3)
		for len(f) < 3 {
			f = append(f, "")
		}
		why := map[string]string{"clockd exited 3 times": "it stopped or hung three times before it was confirmed", "interrupted": "installing was interrupted"}[f[2]]
		if why == "" {
			why = f[2]
		}
		line("Update to "+f[0]+" failed · back on "+u.Version, p.err)
		line(day(f[1])+": "+why+".", p.dim)
	default:
		line("clockd "+u.Version+"   built with "+u.Go, p.val|Bold)
		l := strings.Fields(u.Last)
		switch {
		case len(l) >= 3 && l[1] == u.Version && len(l) >= 4 && l[3] == "back":
			line("Went back from "+l[0]+" on "+day(l[2])+".", p.dim)
		case len(l) >= 3 && l[1] == u.Version:
			line("Updated from "+l[0]+" on "+day(l[2])+".", p.dim)
		default:
			line("Installed without a package (adb).", p.dim)
		}
	}
	if len(u.Notes) > 0 && u.Trial == "" && u.Failed == "" {
		y++
		line("What's new in this version", 0)
		for _, n := range u.Notes {
			line("· "+n.Version+": "+n.Text, p.dim)
		}
	}
	if len(u.Keys) > 0 {
		line("Accepts updates signed by "+strings.Join(u.Keys, ", "), p.dim)
	}
	// online
	y++
	if o := u.Online; o.Enabled {
		when := ""
		if o.Checked != "" {
			when = day(o.Checked)
		}
		var t string
		switch {
		case o.Checking:
			t = "Checking…"
		case o.Error != "":
			t = "Last check " + when + ": " + o.Error
		case o.Checked == "":
			t = "Not checked yet: the first check runs a few minutes after switching this on."
		case o.Available:
			t = "clockd " + o.Latest + " is available (checked " + when + ")."
		default:
			t = "Up to date (checked " + when + ")."
		}
		line("Online: "+t, map[bool]Attr{true: p.val, false: p.dim}[o.Available])
	} else {
		line("Checking online is off (Settings › Update).", p.dim)
	}
	// a package waiting to be installed
	if pk := u.Pending; pk != nil {
		y++
		if len(pk.Changed) == 0 {
			line("clockd "+pk.Version+": already installed. Nothing would change.", p.val)
		} else {
			line("clockd "+u.Version+" → "+pk.Version, p.val|Bold)
			for _, n := range pk.Notes {
				line("· "+n.Version+": "+n.Text, p.dim)
			}
			line("Built "+day(pk.Created)+". Changes: "+strings.Join(pk.Changed, ", ")+".", p.dim)
			if pk.Downgrade {
				line("This is an older version than the running one ("+u.Version+"). Settings that only newer versions know may be lost.", p.err)
			}
			line("Install asks you to type \"install\" first.", p.dim)
		}
	}
}

// day: the date of an RFC 3339 time, as the web page shows it.
func day(t string) string {
	if len(t) >= 10 {
		return t[:10]
	}
	return t
}

// drawHA: the Home Assistant page: the ESPHome connection (how Home
// Assistant reaches the clock), the optional HA API (the clock asking Home
// Assistant), the Bluetooth proxy.
func (m *Model) drawHA(s *Screen, p palette, y int) {
	W := s.W
	line := func(t string, a Attr) {
		for _, l := range wrap(t, W-2) {
			if y < s.H {
				s.Write(1, y, l, a)
			}
			y++
		}
	}
	if st := m.Status; st != nil {
		if st.HaConnected {
			c := "Connected"
			if st.HaClient != "" {
				c += " (" + st.HaClient + ")"
			}
			line("ESPHome: "+c, C(COk)|Bold)
		} else {
			line("ESPHome: Home Assistant is not connected", p.err|Bold)
		}
		name := st.EsphomeName
		if st.EsphomeFriendly != "" {
			name += " (" + st.EsphomeFriendly + ")"
		}
		line("Device "+name+" · API port 6053", p.dim)
	}
	if k := m.Sys.ESPKey; k != "" {
		line("Encryption key: "+k, p.val)
	}
	y++
	if h := m.Sys.HA; h != nil {
		url, _ := m.cfgGet("ha_api.url").(string)
		t := "Home Assistant API: not in use"
		switch {
		case h.Configured && url != "":
			t = "Home Assistant API: in use · " + url
		case h.TokenSet:
			t = "Home Assistant API: a token is set; the URL is in Settings › Home Assistant API"
		}
		line(t, p.val)
		if !h.TokenSet {
			line("Optional: weather, time and the spoken messages come through it. Make a long-lived access token in Home Assistant (your profile, Security) and set it here.", p.dim)
		}
	}
	if t := m.Sys.HATest; t != nil {
		if t.OK {
			line("Test: connected", C(COk))
		} else {
			line("Test: "+t.Error, p.err)
			if t.Fingerprint != "" {
				line("Its certificate: "+t.Subject+" · "+t.Fingerprint, p.dim)
			}
		}
	}
	y++
	if st := m.Status; st != nil {
		bt := "Bluetooth proxy: off (Settings › Bluetooth proxy)"
		if st.BTEnabled {
			bt = "Bluetooth proxy: " + st.BTState
			if st.BTState == "ready" || st.BTState == "scanning" {
				bt += " · " + strconv.Itoa(int(st.BTAdvMin)) + " adverts/min"
			}
			if st.BTError != "" {
				bt += " · " + st.BTError
			}
		}
		line(bt, p.dim)
	}
}

// wakeActive: the wake words switched on, with this screen's edits.
func (m *Model) wakeActive() []string {
	var out []string
	l, _ := m.cfgGet("wake_words").([]any)
	for _, v := range l {
		if id, ok := v.(string); ok {
			out = append(out, id)
		}
	}
	return out
}

// drawModels: the microphone meter, then the wake word models.
func (m *Model) drawModels(s *Screen, p palette, y int) {
	W := s.W
	if mic := m.Sys.Mic; mic != nil {
		t := "Microphone: "
		switch {
		case mic.Muted:
			t += "muted"
		case !mic.Fresh:
			t += "no level (the microphone is not running)"
		default:
			t += strconv.Itoa(int(mic.RMSDB)) + " dBFS average, " + strconv.Itoa(int(mic.PeakDB)) + " peak"
			if mic.Clipped {
				t += ", clipping"
			}
		}
		s.Write(1, y, Cut(t, W-2), p.val)
		y++
		if mic.Fresh && !mic.Muted && W > 12 {
			// -60..0 dBFS as a bar
			n := int((mic.RMSDB + 60) / 60 * float64(W-4))
			n = max(0, min(W-4, n))
			bar, empty := "█", "░"
			if !m.U() {
				bar, empty = "#", "-"
			}
			a := C(COk)
			if mic.Clipped {
				a = p.err
			}
			x := s.Write(1, y, strings.Repeat(bar, n), a)
			s.Write(x, y, strings.Repeat(empty, W-4-n), p.dim)
			y++
		}
	}
	y++
	on := m.wakeActive()
	s.Write(1, y, Cut("Wake words (one or two on; Enter: switch or remove)", W-2), p.dim)
	y++
	for i, md := range m.Sys.Models {
		if y >= s.H {
			break
		}
		mark, a := "  ", Attr(0)
		if i == m.Sys.Sel {
			mark, a = "> ", p.sel
		}
		act := false
		for _, id := range on {
			act = act || id == md.ID
		}
		src := "built in"
		switch {
		case md.HA:
			src = "Home Assistant"
		case strings.Contains(md.Source, "esphome/micro-wake-word-models"):
			src = "ESPHome"
		case md.Source != "":
			src = "added"
		}
		s.Write(1, y, mark, a)
		x := s.Write(3, y, m.switchGlyph(act), map[bool]Attr{true: p.val, false: p.dim}[act]) + 1
		x = s.Write(x, y, Cut(md.Phrase, max(0, W-x-2)), a|Bold)
		if W-x > 4 {
			s.Write(x+2, y, Cut(md.ID+" · "+src+" · cutoff "+strconv.FormatFloat(md.Cutoff, 'f', 2, 64), W-x-3), p.dim)
		}
		y++
	}
}

// homePath: a typed path with ~/ for the home directory.
func homePath(p string) string {
	if strings.HasPrefix(p, "~/") {
		if h, err := os.UserHomeDir(); err == nil {
			return h + p[1:]
		}
	}
	return p
}

// drawBackup: what the card does, then a read backup's changes.
func (m *Model) drawBackup(s *Screen, p palette, y int) {
	W := s.W
	line := func(t string, a Attr) {
		for _, l := range wrap(t, W-2) {
			if y < s.H {
				s.Write(1, y, l, a)
			}
			y++
		}
	}
	line("The clock's settings as a file on this computer (wake word models, sounds and logins are not in it).", p.dim)
	r := m.Sys.Restore
	if r == nil {
		return
	}
	y++
	t := "The backup matches the current settings"
	if n := len(r.Changed); n > 0 {
		t = strconv.Itoa(n) + " settings would change"
		if n == 1 {
			t = "1 setting would change"
		}
	}
	if r.From != "" {
		t += " (" + r.From + ")"
	}
	line(t, p.val|Bold)
	for _, c := range r.Changed {
		if y >= s.H-1 {
			line("…", p.dim)
			break
		}
		line("· "+c, 0)
	}
	for _, n := range r.Notes {
		line(n, C(CWarn))
	}
}
