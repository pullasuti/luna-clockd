package tui

import (
	"lenovo-satellite/internal/faceimg"

	"context"
	"encoding/json"
	"errors"
	"io"
	"strconv"
	"strings"
	"time"
)

// App runs the model: keys, resizes, polls and the frame clock, and draws
// through the renderer. Network calls never run on the loop: their results
// arrive on a channel, so a clock that stopped answering cannot freeze the
// screen or a key press.
type App struct {
	Term  *Terminal
	Out   io.Writer
	Model *Model
	Base  string        // the clock's URL as given
	UA    string        // User-Agent: clocktui/<ver>
	Store SessionStore  // the session per clock (nil: none kept)
	Poll  time.Duration // status poll (2 s like the web UI)
	Log   func(string)  // diagnostics (nil: none)

	client    *Client
	ch        chan result
	pollOn    bool
	pollTick  int
	pollBusy  bool
	loginCtx  context.CancelFunc
	screen    *Screen
	rend      *Renderer
	w, h      int
	retryMe   bool      // the clock did not answer: keep checking
	pollAgain bool      // a full poll was asked for while one ran
	faceNext  time.Time // the next /api/face read
	faceBusy  bool
	pics      pictureCache // the face pictures kept in the terminal
}

// ErrInterrupted: a signal ended the session (the terminal is restored).
var ErrInterrupted = errors.New("interrupted")

// result kinds
const (
	rStatus = iota
	rPollDone
	rAlarms
	rClocks
	rConfig
	rWifi
	rLoginCode
	rLoginDone
	rPasswordDone
	rMe
	rMethods
	rAction      // an /api/action: s = its name
	rAlarmsSaved // the list after a save or a skip
	rPlayer      // the player view's data
	rRadio       // after a radio op
	rPlayerOp    // a USB op or a search: done
	rConfigSaved // the settings after a save
	rSys         // a system page's data: page says which
	rSleep       // the sleep sound and its timer
	rAlarmSounds // the alarm editor's uploads and stations
	rLoggedOut   // this TUI logged out: back to the login view
	rWxEntities  // Home Assistant's weather entities
	rFace        // the clock's display (the live face)
	rPlayerState // the radio's and the USB socket's state (the Player's poll)
)

type result struct {
	kind    int
	status  *Status
	alarms  *Alarms
	clocks  []Peer
	cfg     *Config
	cfgMap  map[string]any
	radio   *Radio
	usb     *USB
	lib     *Library
	ssid    string
	page    int
	logs    []string
	wake    *WakeHistory
	wifi    *WifiInfo
	nets    []WifiNetwork
	update  *UpdateInfo
	sess    []Session
	ssh     *SSHInfo
	sleep   *Sleep
	ups     []Upload
	pend    *PendingLogin
	pwSet   *bool
	ha      *HAInfo
	haTest  *HATest
	models  []WakeModel
	restore *Restore
	wx      []HAEntity
	face    *faceimg.Face
	ms      int
	mic     *MicLevel
	procs   *Procs
	s       string
	n       int
	err     error
	client  *Client
}

// NewApp prepares an app for one clock.
func NewApp(t *Terminal, out io.Writer, m *Model, base, ua string, store SessionStore) (*App, error) {
	a := &App{Term: t, Out: out, Model: m, Base: base, UA: ua, Store: store, Poll: 2 * time.Second, ch: make(chan result, 32)}
	if err := a.connect(base); err != nil {
		return nil, err
	}
	a.w, a.h = t.Size()
	a.rend = NewRenderer(out, m.Style, m.Pal)
	return a, nil
}

// connect makes the client for a clock and checks whether its stored
// session still works.
func (a *App) connect(base string) error {
	c, err := NewClient(base, a.UA, a.Store)
	if err != nil {
		return err
	}
	a.client = c
	a.pollOn, a.retryMe = false, false
	m := a.Model
	m.Host = c.Host()
	m.Status, m.Alarms, m.Clocks, m.Cfg, m.SSID, m.Err = nil, nil, nil, nil, "", ""
	m.Play, m.Pending, m.Alm.Edit, m.Alm.Delete = PlayerUI{}, nil, nil, -1
	m.CfgMap, m.CfgBase, m.CfgEdit = nil, nil, nil
	m.Sys = SystemUI{Follow: m.Sys.Follow}
	go a.me(c)
	return nil
}

// me checks the session of c (a stored one, or after a login).
func (a *App) me(c *Client) {
	_, err := c.Me(context.Background())
	a.ch <- result{kind: rMe, err: err, client: c}
}

// methods asks which logins the clock allows (for the login view).
func (a *App) methods() {
	c := a.client
	go func() {
		meth, err := c.Methods(context.Background())
		a.ch <- result{kind: rMethods, err: err, n: boolInt(meth.Password), client: c}
	}()
}

// Run draws and reacts until the user quits, a signal arrives or the
// input ends.
func (a *App) Run(ctx context.Context) error {
	m, t := a.Model, a.Term
	defer a.forgetPictures()
	a.screen = NewScreen(a.w, a.h)
	events := t.Events()
	polls := time.NewTicker(a.Poll)
	defer polls.Stop()
	for {
		a.frame()
		// a slider change goes out once the user stopped changing it
		if m.Pending != nil && !time.Now().Before(m.Pending.due) {
			p := m.Pending
			m.Pending = nil
			if p.cfg {
				a.saveConfig()
			} else {
				a.sendAction(ctx, p.name, p.value)
			}
		}
		next := m.Next()
		if a.wantFace() {
			if !a.faceBusy && !time.Now().Before(a.faceNext) {
				a.faceBusy = true
				c := a.client
				go func() {
					ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
					defer cancel()
					f, ms, err := c.Face(ctx)
					a.ch <- result{kind: rFace, face: f, ms: ms, err: err, client: c}
				}()
			}
			if !a.faceBusy && (next.IsZero() || a.faceNext.Before(next)) {
				next = a.faceNext
			}
		}
		var timer *time.Timer
		var tick <-chan time.Time
		if !next.IsZero() {
			d := max(0, time.Until(next))
			timer = time.NewTimer(d)
			tick = timer.C
		}
		select {
		case <-ctx.Done():
			stop(timer)
			return ctx.Err()
		case ev := <-events:
			stop(timer)
			if a.event(ctx, ev) {
				if m.Act == actSignal {
					return ErrInterrupted
				}
				return nil
			}
		case r := <-a.ch:
			stop(timer)
			a.got(ctx, r)
			if m.Act != actNone { // a result that asked for more (a page reloaded after a change)
				a.act(ctx)
			}
		case <-tick:
			// the frame clock: the next frame is drawn at the top
		case <-polls.C:
			if a.pollOn && !a.pollBusy {
				a.poll(ctx)
			}
		}
	}
}

// event handles a key, a resize or a signal; it reports that the app ends.
func (a *App) event(ctx context.Context, ev Event) bool {
	m := a.Model
	switch ev.Kind {
	case EventResize:
		a.w, a.h = max(1, ev.W), max(1, ev.H)
		a.screen = NewScreen(a.w, a.h)
		a.rend.Reset()
		return false
	case EventSignal:
		m.Quit = true
		m.Act = actSignal
		return true
	case EventEOF:
		return true
	}
	if ev.Kind == EventMouse {
		m.Click(ev, a.w, a.h)
		if m.Quit {
			return true
		}
		a.act(ctx) // a click on a tab or a row asks for loads like a key does
		return false
	}
	// any key ends the intro
	if m.teaser != nil && ev.Kind != KeyCtrl {
		m.teaser = nil
	}
	m.Key(ev)
	if m.Quit {
		return true
	}
	a.act(ctx)
	return false
}

func stop(t *time.Timer) {
	if t != nil {
		t.Stop()
	}
}

// act does what the last key asked for.
func (a *App) act(ctx context.Context) {
	m := a.Model
	switch m.Act {
	case actRedraw:
		a.rend.Reset()
	case actRefresh:
		a.pollOn = true
		a.pollNow(ctx)
	case actStartLogin:
		a.startLogin(ctx)
	case actCancelLogin:
		if a.loginCtx != nil {
			a.loginCtx()
			a.loginCtx = nil
			m.Login.Running = false
			m.Login.Info = ""
		}
	case actPasswordLogin:
		pw := m.Login.Text
		m.Login.Text, m.Login.Typing, m.Login.Info = "", false, ""
		c := a.client
		go func() {
			err := c.PasswordLogin(context.Background(), pw)
			a.ch <- result{kind: rPasswordDone, err: err, client: c}
		}()
	case actSwitchClock:
		if c := m.Clocks[m.Pick]; !c.Self && c.URL != "" {
			m.View = ViewDash
			if err := a.connect(c.URL); err != nil {
				m.Err = err.Error()
			}
		}
	case actAction:
		a.sendAction(ctx, m.ActName, m.ActValue)
	case actSaveAlarms:
		list := m.alarmRows()
		c := a.client
		go func() {
			al, err := c.SaveAlarms(context.Background(), list)
			a.ch <- result{kind: rAlarmsSaved, alarms: al, err: err, client: c}
		}()
	case actSkipAlarm:
		rows := m.alarmRows()
		if m.Alm.Sel < len(rows) {
			id, skip := rows[m.Alm.Sel].ID, rows[m.Alm.Sel].Skip == ""
			c := a.client
			go func() {
				al, err := c.SkipAlarm(context.Background(), id, skip)
				a.ch <- result{kind: rAlarmsSaved, alarms: al, err: err, client: c}
			}()
		}
	case actLoadPlayer:
		a.loadPlayer(ctx)
	case actSaveConfig:
		a.saveConfig()
	case actSysLoad:
		a.sysLoad(ctx)
	case actWifiScan:
		a.sysWifiScan(ctx)
	case actWifiOp:
		a.sysWifiOp(ctx, m.ActName)
	case actWifiConnect:
		a.sysWifiConnect(ctx, m.Sys.ConnectSSID, m.Sys.Pw)
		m.Sys.Pw = ""
	case actUpdateOp:
		a.updateOp(ctx, m.ActName)
	case actRevoke:
		a.revoke(ctx, m.Sys.RevokeID)
		m.Sys.RevokeID = ""
	case actSysOp:
		a.sysOp(m.ActName, m.Sys.NewKey)
		m.Sys.NewKey = ""
	case actWxEntities:
		c := a.client
		go func() {
			l, err := c.HAEntities(context.Background(), "weather")
			if err != nil || l == nil {
				l = []HAEntity{} // no HA API: the field stays typed, quietly
			}
			a.ch <- result{kind: rWxEntities, wx: l, client: c}
		}()
	case actUsbOpts:
		c, op := a.client, m.ActName
		go func() {
			k, v, _ := strings.Cut(op, ":")
			body := map[string]any{k: v}
			if k == "shuffle" {
				body[k] = v == "on"
			}
			err := c.USBOpts(context.Background(), body)
			a.ch <- result{kind: rPlayerOp, err: err, client: c}
		}()
	case actRadioLink:
		c := a.client
		go func() {
			r, err := c.RadioOp(context.Background(), "newlink", nil)
			a.ch <- result{kind: rRadio, radio: r, err: err, client: c}
		}()
	case actAlarmSounds:
		c := a.client
		go func() {
			ups, err := c.Uploads(context.Background())
			r, rerr := c.Radio(context.Background())
			if err == nil {
				err = rerr
			}
			a.ch <- result{kind: rAlarmSounds, ups: ups, radio: r, err: err, client: c}
		}()
	case actText:
		c, t := a.client, m.ActName
		go func() {
			err := c.ShowText(context.Background(), t, 1)
			a.ch <- result{kind: rAction, err: err, client: c, s: "text"}
		}()
	case actSleep:
		c, op := a.client, m.ActName
		go func() {
			var sl *Sleep
			var err error
			switch {
			case op == "load":
				sl, err = c.Sleep(context.Background())
			case strings.HasPrefix(op, "sound:"):
				sl, err = c.SleepSet(context.Background(), map[string]any{"sound": strings.TrimPrefix(op, "sound:")})
			default:
				n, _ := strconv.Atoi(strings.TrimPrefix(op, "timer:"))
				sl, err = c.SleepSet(context.Background(), map[string]any{"timer": n})
			}
			a.ch <- result{kind: rSleep, sleep: sl, err: err, client: c}
		}()
	case actUsbPlay, actUsbPause, actUsbSkip, actRadioSearch:
		a.playerOp(ctx, m.Act)
	case actRadioPlay:
		c := a.client
		hz := m.Play.Hz
		go func() {
			r, err := c.RadioOp(context.Background(), "play", map[string]int{"hz": hz})
			a.ch <- result{kind: rRadio, radio: r, err: err, client: c}
		}()
	case actRadioFavs:
		c := a.client
		favs := append([]int{}, m.Play.Favs...)
		go func() {
			r, err := c.RadioOp(context.Background(), "favs", map[string][]int{"favs": favs})
			a.ch <- result{kind: rRadio, radio: r, err: err, client: c}
		}()
	}
	m.Act = actNone
}

// saveConfig posts the changed settings the way the web UI does: the clock's
// current settings fetched fresh, the changed keys on top, the whole object.
func (a *App) saveConfig() {
	m, c := a.Model, a.client
	changed := m.cfgChanged()
	if len(changed) == 0 {
		return
	}
	go func() {
		fresh, _, err := c.ConfigMap(context.Background())
		if err == nil {
			for k, v := range changed {
				fresh[k] = v
			}
			var kept map[string]any
			if kept, err = c.SaveConfig(context.Background(), fresh); err == nil {
				a.ch <- result{kind: rConfigSaved, cfgMap: kept, client: c}
				return
			}
		}
		a.ch <- result{kind: rConfigSaved, err: err, client: c}
	}()
}

// actionNotes: what the status row says after a button worked.
var actionNotes = map[string]string{
	"sync_time":     "Time synced",
	"set_time":      "Time set",
	"snooze_cancel": "Snooze cancelled",
	"stop_playing":  "Stopped",
	"text":          "Showing",
	"clear_text":    "Cleared",
	"setup_mode":    "Setup hotspot changed",
}

// sendAction posts an action in the background.
func (a *App) sendAction(ctx context.Context, name string, value float64) {
	c := a.client
	go func() {
		err := c.Action(context.Background(), name, value)
		a.ch <- result{kind: rAction, s: name, err: err, client: c}
	}()
}

// loadPlayer reads what the player view lists. A call that fails is said
// on the status row: a decode error of /api/usb used to empty the USB
// line and the songs silently.
func (a *App) loadPlayer(ctx context.Context) {
	c := a.client
	// a reload keeps the page as it is until the answer comes (no flash of
	// Loading...)
	go func() {
		var errs []string
		r, err := c.Radio(context.Background())
		if err != nil {
			errs = append(errs, "radio: "+shortErr(err))
		}
		u, err := c.USB(context.Background())
		if err != nil {
			errs = append(errs, "USB: "+shortErr(err))
		}
		l, err := c.Library(context.Background())
		if err != nil {
			errs = append(errs, "USB songs: "+shortErr(err))
		}
		var loadErr error
		if len(errs) > 0 {
			loadErr = errors.New(strings.Join(errs, "; "))
		}
		a.ch <- result{kind: rPlayer, radio: r, usb: u, lib: l, err: loadErr, client: c}
	}()
}

// playerOp runs a USB key or a station search.
func (a *App) playerOp(ctx context.Context, kind int) {
	m, c := a.Model, a.client
	// what the call needs, taken now: the model belongs to the loop
	path, queue, paused, steps := m.Play.Path, append([]string{}, m.Play.Queue...), m.Play.Paused, m.Play.Steps
	go func() {
		var err error
		switch kind {
		case actUsbPlay:
			err = c.USBPlay(context.Background(), path, queue)
		case actUsbPause:
			err = c.USBPause(context.Background(), paused)
		case actUsbSkip:
			err = c.USBSkip(context.Background(), steps)
		case actRadioSearch:
			var r *Radio
			r, err = c.RadioOp(context.Background(), "search", nil)
			if err == nil {
				a.ch <- result{kind: rRadio, radio: r, client: c}
			}
		}
		a.ch <- result{kind: rPlayerOp, err: err, client: c}
	}()
}

// loginNeeded shows the login view and asks which ways the clock allows.
func (a *App) loginNeeded(info string, bad bool) {
	m := a.Model
	a.pollOn = false
	m.View = ViewLogin
	m.Login = Login{Host: a.client.Host(), Info: info, Err: bad}
	a.methods()
}

// startLogin runs the button login in the background; the code and the
// seconds left arrive as results.
func (a *App) startLogin(ctx context.Context) {
	m := a.Model
	lctx, cancel := context.WithCancel(ctx)
	a.loginCtx = cancel
	m.Login.Running, m.Login.Info, m.Login.Text, m.Login.Typing = true, "", "", false
	c := a.client
	go func() {
		err := c.Login(lctx, func(code string, left int) {
			a.ch <- result{kind: rLoginCode, s: code, n: left, client: c}
		})
		a.ch <- result{kind: rLoginDone, err: err, client: c}
	}()
}

// poll fetches the status, and now and then the rest, in the background.
func (a *App) poll(ctx context.Context) {
	a.pollBusy = true
	a.pollTick++
	c, tick := a.client, a.pollTick
	controls := a.Model.View == ViewControls
	follow := a.Model.View == ViewSystem && a.Model.Sys.Page == sysLogs && a.Model.Sys.Follow
	micPage := a.Model.View == ViewSystem && a.Model.Sys.Page == sysModels // the meter moves
	player := a.Model.View == ViewPlayer
	// System pages whose content changes by itself, while they show (the
	// processes as top does; the others now and then)
	sysPage := -1
	if a.Model.View == ViewSystem && a.Model.Sys.In && a.Model.Sys.Loaded && !a.Model.Sys.Typing && a.Model.Dlg == nil {
		switch p := a.Model.Sys.Page; {
		case p == sysProcs:
			sysPage = p
		case (p == sysWake || p == sysUSB || p == sysSessions || p == sysHA) && tick%5 == 0:
			sysPage = p
		}
	}
	go func() {
		defer func() { a.ch <- result{kind: rPollDone} }()
		s, err := c.Status(ctx)
		a.ch <- result{kind: rStatus, status: s, err: err, client: c}
		if IsUnauthorized(err) {
			return
		}
		if tick%5 == 0 {
			al, err := c.Alarms(ctx)
			a.ch <- result{kind: rAlarms, alarms: al, err: err, client: c}
		}
		if tick%10 == 0 {
			cl, err := c.Clocks(ctx)
			a.ch <- result{kind: rClocks, clocks: cl, err: err, client: c}
		}
		if sysPage >= 0 {
			a.sysRefresh(ctx, c, sysPage)
		}
		if player && tick%3 == 0 { // the radio stick and the socket, while the page shows
			r, err1 := c.Radio(ctx)
			u, err2 := c.USB(ctx)
			if err1 == nil && err2 == nil {
				a.ch <- result{kind: rPlayerState, radio: r, usb: u, client: c}
			}
		}
		if controls && tick%3 == 0 { // the sleep card: the timer counts down
			sl, err := c.Sleep(ctx)
			a.ch <- result{kind: rSleep, sleep: sl, err: err, client: c}
		}
		if tick%15 == 0 {
			ssid, err := c.Wifi(ctx)
			a.ch <- result{kind: rWifi, ssid: ssid, err: err, client: c}
		}
		if follow {
			logs, err := c.Logs(ctx, 300)
			a.ch <- result{kind: rSys, page: sysLogs, logs: logs, err: err, client: c}
		}
		if micPage {
			mic, err := c.Mic(ctx)
			if err == nil {
				a.ch <- result{kind: rSys, page: sysModels, mic: mic, client: c}
			}
		}
		if tick%30 == 0 {
			cfgMap, _, err := c.ConfigMap(ctx)
			a.ch <- result{kind: rConfig, cfg: cfgTyped(cfgMap), cfgMap: cfgMap, err: err, client: c}
		}
	}()
}

// pollNow fetches everything at once (r, and after a login): the next poll
// lands on a multiple of every interval.
func (a *App) pollNow(ctx context.Context) {
	a.pollTick = a.pollTick/30*30 + 29
	if a.pollBusy {
		a.pollAgain = true // right after the one running
		return
	}
	a.poll(ctx)
}

// got applies a result from a goroutine.
func (a *App) got(ctx context.Context, r result) {
	m := a.Model
	if r.kind == rFace {
		a.faceBusy = false // also when it came from a clock we left
	}
	if r.kind != rPollDone && r.client != nil && r.client != a.client {
		return // from a clock we left
	}
	switch r.kind {
	case rPollDone:
		a.pollBusy = false
		if a.pollAgain && a.pollOn {
			a.pollAgain = false
			a.pollNow(context.Background())
		}
	case rStatus:
		if r.err != nil {
			m.Err = r.err.Error()
			if IsUnauthorized(r.err) {
				a.loginNeeded("The session ended: log in again.", true)
			}
			return
		}
		if m.ErrUntil.IsZero() {
			m.Err = ""
		}
		m.SetStatus(r.status, time.Now())
	case rAlarms:
		if r.err == nil {
			m.Alarms = r.alarms
		}
	case rClocks:
		if r.err == nil && len(r.clocks) > 0 {
			m.Clocks = r.clocks
			a.Term.SetTitle(r.clocks[0].Name + " - clocktui")
		}
	case rConfig:
		if r.err == nil {
			m.setConfig(r.cfgMap)
		}
	case rWxEntities:
		m.WxEntities = r.wx
	case rPlayerState:
		if r.radio != nil {
			m.Play.Radio = r.radio
		}
		if r.usb != nil {
			m.Play.USB = r.usb
		}
	case rFace:
		now := time.Now()
		if r.err != nil || r.face == nil {
			a.faceNext = now.Add(5 * time.Second) // an older clockd or a hiccup: the card draws the time
			m.LiveFace = nil
			break
		}
		m.LiveFace, m.LiveFaceAt = r.face, now
		// as the web page: 4 a second while it moves, else twice, just after
		// the clock's half-second blink (it reports its ms)
		d := 250 * time.Millisecond
		if !r.face.Moving {
			ms := (150 - r.ms%500 + 500) % 500
			if ms < 120 {
				ms += 500
			}
			d = time.Duration(ms) * time.Millisecond
		}
		a.faceNext = now.Add(d)
	case rLoggedOut:
		a.loginNeeded("Logged out of the clock", false)
	case rAlarmSounds: // a clock without uploads or radio keeps the built-in list quietly
		if r.ups != nil {
			m.Uploads = r.ups
		}
		if r.radio != nil {
			m.Play.Radio = r.radio
		}
	case rSleep:
		if r.err == nil && r.sleep != nil {
			m.Sleep, m.SleepAt = r.sleep, m.Now
		} else if r.err != nil && m.Sleep != nil {
			m.fail(r.err.Error()) // a refused change; a clock without sleep sounds stays quiet
		}
	case rSys:
		if r.err != nil {
			m.fail(r.err.Error())
			m.Sys.Loaded = true
			if r.page == sysSessions {
				m.sysLoad() // the list again, whatever happened
			}
			return
		}
		m.Sys.Loaded = true
		if r.page != m.Sys.Page {
			return // the user left the page
		}
		switch r.page {
		case sysLogs:
			m.Sys.Logs = r.logs
		case sysWake:
			m.Sys.Wake = r.wake
		case sysWifi:
			if r.wifi != nil {
				m.Sys.Wifi = r.wifi
			}
			if r.nets != nil {
				m.Sys.Nets = r.nets
			}
		case sysUpdate:
			m.Sys.Update = r.update
			if u := r.update; u != nil && u.Restarting {
				to := u.To
				if to == "" && u.Pending != nil {
					to = u.Pending.Version
				}
				m.Note, m.NoteUntil = "Restarting into clockd "+to+"…", time.Now().Add(15*time.Second)
			}
		case sysSessions:
			if r.sess != nil {
				m.Sys.Sessions = r.sess
				if r.pwSet != nil {
					m.Sys.PwSet = *r.pwSet
				}
				m.Sys.Pending = r.pend
			} else {
				if n := map[string]string{"approve": "Login approved", "deny": "Login denied", "password": "Password set", "nopassword": "Password login removed"}[r.s]; n != "" {
					m.Note, m.NoteUntil = n, time.Now().Add(4*time.Second)
				}
				m.sysLoad() // a revoke or a login change went through: the page as it is now
			}
		case sysBackup:
			if r.restore != nil {
				m.Sys.Restore = r.restore
			}
			if n, ok := strings.CutPrefix(r.s, "note:"); ok && n != "" {
				m.Note, m.NoteUntil = n, time.Now().Add(5*time.Second)
			}
			if r.s == "applied" {
				m.Sys.Restore = nil
				m.Note, m.NoteUntil = "Settings restored", time.Now().Add(4*time.Second)
				a.pollNow(context.Background())
			}
		case sysModels:
			if r.models != nil {
				m.Sys.Models = r.models
			}
			if r.mic != nil {
				m.Sys.Mic = r.mic
			}
		case sysHA:
			if r.ha != nil {
				m.Sys.HA = r.ha
			}
			if r.haTest != nil {
				m.Sys.HATest = r.haTest
			}
			if k, ok := strings.CutPrefix(r.s, "key:"); ok {
				m.Sys.ESPKey = k
			}
		case sysSSH:
			if r.ssh != nil {
				m.Sys.SSH = r.ssh
			}
		case sysProcs:
			m.Sys.Procs = r.procs
		case sysUSB:
			if r.usb != nil {
				m.Sys.USB = r.usb
			}
		}
	case rConfigSaved:
		if r.err != nil {
			m.fail("Not saved: " + r.err.Error())
			// the clock's settings are the truth again
			m.CfgEdit = map[string]any{}
			a.pollNow(context.Background())
			return
		}
		m.dismissError()
		m.Note, m.NoteUntil = "Saved", time.Now().Add(3*time.Second)
		m.CfgEdit = map[string]any{}
		m.setConfig(r.cfgMap)
		a.pollNow(context.Background())
	case rWifi:
		if r.err == nil {
			m.SSID = r.ssid
		}
	case rLoginCode:
		m.Login.Code, m.Login.Left = r.s, r.n
	case rLoginDone:
		m.Login.Running = false
		a.loginCtx = nil
		if r.err != nil {
			if !errors.Is(r.err, context.Canceled) {
				m.Login.Info, m.Login.Err = r.err.Error(), true
			}
			return
		}
		a.entered()
	case rPasswordDone:
		if r.err != nil {
			m.Login.Info, m.Login.Err = r.err.Error(), true
			return
		}
		a.entered()
	case rMe:
		switch {
		case r.err == nil:
			a.retryMe = false
			a.entered()
		case IsUnauthorized(r.err):
			a.retryMe = false
			a.loginNeeded("", false)
		default:
			// not answering (off, starting): say so and keep trying
			m.View = ViewLogin
			m.Login.Host = a.client.Host()
			m.Login.Info, m.Login.Err = "No answer from "+a.client.Host()+": "+shortErr(r.err), true
			if !a.retryMe {
				a.retryMe = true
				go a.retry()
			}
		}
	case rMethods:
		if r.err == nil {
			m.Login.Pw = r.n > 0
		}
	case rAction:
		if r.err != nil {
			m.fail(r.err.Error())
			return
		}
		m.dismissError()
		if note := actionNotes[r.s]; note != "" {
			m.Note, m.NoteUntil = note, time.Now().Add(4*time.Second)
		}
		a.pollNow(context.Background())
	case rAlarmsSaved:
		if r.err != nil {
			m.fail("Not saved: " + r.err.Error())
			return
		}
		m.Alarms = r.alarms
		m.Alm.Delete = -1
	case rPlayer:
		if r.err != nil {
			m.fail("Player not loaded: " + r.err.Error())
		} else {
			m.dismissError()
		}
		if r.radio != nil {
			m.Play.Radio = r.radio
			if m.Play.Hz == 0 {
				m.Play.Hz = r.radio.startHz()
			}
		}
		m.Play.USB, m.Play.Lib, m.Play.Loaded = r.usb, r.lib, true
	case rRadio:
		if r.err != nil {
			m.fail(r.err.Error())
			return
		}
		m.Play.Radio = r.radio
		a.pollNow(context.Background())
	case rPlayerOp:
		if r.err != nil {
			m.fail(r.err.Error())
			return
		}
		a.pollNow(context.Background())
	}
}

// sysLoad reads the open system page.
func (a *App) sysLoad(ctx context.Context) {
	c, page := a.client, a.Model.Sys.Page
	go func() { a.ch <- sysFetch(ctx, c, page) }()
}

// sysRefresh reads a showing page again (in the poll's goroutine); a failed
// read stays quiet: the page keeps what it had, the next one tries again.
func (a *App) sysRefresh(ctx context.Context, c *Client, page int) {
	if r := sysFetch(ctx, c, page); r.err == nil {
		a.ch <- r
	}
}

// sysFetch reads what a System page shows.
func sysFetch(ctx context.Context, c *Client, page int) result {
	{
		r := result{kind: rSys, page: page, client: c}
		switch page {
		case sysLogs:
			r.logs, r.err = c.Logs(ctx, 300)
		case sysWake:
			r.wake, r.err = c.WakeHistory(ctx)
		case sysWifi:
			r.wifi, r.err = c.WifiInfo(ctx)
		case sysUpdate:
			r.update, r.err = c.Update(ctx)
		case sysSessions:
			r.sess, r.err = c.Sessions(ctx)
			if r.err == nil {
				set, err := c.PasswordSet(ctx)
				if err == nil {
					r.pwSet = &set
				}
				r.pend, _ = c.Pending(ctx)
			}
		case sysHA:
			r.ha, r.err = c.HA(ctx)
		case sysModels:
			r.models, r.err = c.WakeModels(ctx)
			r.mic, _ = c.Mic(ctx)
		case sysSSH:
			r.ssh, r.err = c.SSH(ctx)
		case sysProcs:
			r.procs, r.err = c.Procs(ctx)
		case sysUSB:
			r.usb, r.err = c.USB(ctx)
		}
		return r
	}
}

func (a *App) sysWifiScan(ctx context.Context) {
	c := a.client
	a.Model.Sys.Scanning = true
	go func() {
		nets, err := c.WifiScan(ctx)
		a.ch <- result{kind: rSys, page: sysWifi, nets: nets, err: err, client: c}
	}()
}

func (a *App) sysWifiOp(ctx context.Context, what string) {
	op, id, _ := strings.Cut(what, ":")
	c := a.client
	go func() {
		var err error
		n, _ := strconv.Atoi(id)
		if op == "switch" {
			err = c.WifiSwitch(ctx, n)
		} else {
			err = c.WifiForget(ctx, n)
		}
		a.ch <- result{kind: rSys, page: sysWifi, err: err, client: c}
		if err == nil {
			w, _ := c.WifiInfo(context.Background())
			a.ch <- result{kind: rSys, page: sysWifi, wifi: w, client: c}
		}
	}()
}

func (a *App) sysWifiConnect(ctx context.Context, ssid, pw string) {
	c := a.client
	go func() {
		hidden := strings.HasPrefix(ssid, "\x00hidden:")
		ssid = strings.TrimPrefix(ssid, "\x00hidden:")
		err := c.WifiConnect(ctx, ssid, pw, hidden)
		a.ch <- result{kind: rSys, page: sysWifi, err: err, client: c}
	}()
}

func (a *App) updateOp(ctx context.Context, op string) {
	c := a.client
	go func() {
		var u *UpdateInfo
		var err error
		switch {
		case strings.HasPrefix(op, "upload:"):
			u, err = c.UpdateUpload(context.Background(), strings.TrimPrefix(op, "upload:"))
		case op == "install", op == "install-older":
			u, err = c.UpdateOp(context.Background(), "install", map[string]bool{"allow_downgrade": op == "install-older"})
		default:
			u, err = c.UpdateOp(context.Background(), op, nil)
		}
		a.ch <- result{kind: rSys, page: sysUpdate, update: u, err: err, client: c}
	}()
}

// sysOp runs a System page's change (USB socket, SSH) and shows the answer.
func (a *App) sysOp(op, key string) {
	c := a.client
	var next map[string]any // a backup to apply, taken on the loop
	if r := a.Model.Sys.Restore; r != nil && op == "backup:apply" {
		next = r.Next
	}
	go func() {
		ctx := context.Background()
		switch {
		case strings.HasPrefix(op, "usb:"):
			u, err := c.USBMode(ctx, op == "usb:host")
			a.ch <- result{kind: rSys, page: sysUSB, usb: u, err: err, client: c}
		case strings.HasPrefix(op, "auth:"):
			what, arg, _ := strings.Cut(strings.TrimPrefix(op, "auth:"), ":")
			if what == "password" {
				arg = key
			}
			if what == "logout" {
				c.Logout(ctx)
				a.ch <- result{kind: rLoggedOut, client: c}
				return
			}
			err := c.AuthOp(ctx, what, arg)
			a.ch <- result{kind: rSys, page: sysSessions, err: err, client: c, s: what}
		case strings.HasPrefix(op, "wake:remove:"):
			err := c.DeleteWakeModel(ctx, strings.TrimPrefix(op, "wake:remove:"))
			ms, _ := c.WakeModels(ctx)
			a.ch <- result{kind: rSys, page: sysModels, models: ms, err: err, client: c}
		case strings.HasPrefix(op, "backup:"):
			what, path, _ := strings.Cut(strings.TrimPrefix(op, "backup:"), ":")
			switch what {
			case "save":
				err := backupSave(ctx, c, path)
				note := ""
				if err == nil {
					note = "Saved to " + path
				}
				a.ch <- result{kind: rSys, page: sysBackup, err: err, client: c, s: "note:" + note}
			case "read":
				r, err := backupRead(ctx, c, path)
				a.ch <- result{kind: rSys, page: sysBackup, restore: r, err: err, client: c}
			case "apply":
				_, err := c.SaveConfig(ctx, next)
				a.ch <- result{kind: rSys, page: sysBackup, err: err, client: c, s: "applied"}
			}
		case op == "ha:key":
			k, err := c.ESPHomeKey(ctx)
			a.ch <- result{kind: rSys, page: sysHA, err: err, client: c, s: "key:" + k}
		case op == "ha:token", op == "ha:notoken":
			tok := ""
			if op == "ha:token" {
				tok = key
			}
			err := c.HAToken(ctx, tok)
			h, _ := c.HA(ctx)
			a.ch <- result{kind: rSys, page: sysHA, ha: h, err: err, client: c}
		case op == "ha:test":
			t, err := c.HATest(ctx)
			a.ch <- result{kind: rSys, page: sysHA, haTest: t, err: err, client: c}
		case strings.HasPrefix(op, "ssh:"):
			body := map[string]any{}
			switch op {
			case "ssh:on", "ssh:off":
				body["enabled"] = op == "ssh:on"
			case "ssh:add":
				body["key"] = key
			default:
				body["remove"] = strings.TrimPrefix(op, "ssh:remove:")
			}
			s, err := c.SSHOp(ctx, body)
			a.ch <- result{kind: rSys, page: sysSSH, ssh: s, err: err, client: c}
		}
	}()
}

func (a *App) revoke(ctx context.Context, id string) {
	c := a.client
	go func() {
		err := c.RevokeSession(ctx, id)
		a.ch <- result{kind: rSys, page: sysSessions, err: err, client: c}
	}()
}

// cfgTyped reads the face's few settings out of the flat settings object
// ("display.eyes": true becomes config.display.eyes for the struct).
func cfgTyped(cfgMap map[string]any) *Config {
	nested := map[string]any{}
	for k, v := range cfgMap {
		sec, key, _ := strings.Cut(k, ".")
		if _, ok := nested[sec]; !ok {
			nested[sec] = map[string]any{}
		}
		if key == "" {
			nested[sec] = v
			continue
		}
		nested[sec].(map[string]any)[key] = v
	}
	b, err := json.Marshal(map[string]any{"config": nested})
	if err != nil {
		return nil
	}
	var c Config
	if json.Unmarshal(b, &c) != nil {
		return nil
	}
	return &c
}

// retry checks the clock every three seconds while it does not answer.
func (a *App) retry() {
	for a.retryMe {
		time.Sleep(3 * time.Second)
		if !a.retryMe {
			return
		}
		c := a.client
		if _, err := c.Me(context.Background()); err == nil || IsUnauthorized(err) {
			a.retryMe = false
		}
	}
	a.me(a.client)
}

// entered: we are in; the dashboard starts, with all values read at once.
func (a *App) entered() {
	m := a.Model
	m.View = ViewDash
	m.Login.Running = false
	a.pollOn = true
	a.pollNow(context.Background())
}

// frame draws the model.
func (a *App) frame() {
	m := a.Model
	m.Now = time.Now()
	m.Draw(a.screen)
	if err := a.rend.Flush(a.screen); err != nil && a.Log != nil {
		a.Log("draw: " + err.Error())
	}
	if a.Out != nil {
		a.showPicture()
	}
}

// shortErr makes a transport error one line for the status row.
func shortErr(err error) string {
	s := err.Error()
	if len(s) > 100 {
		s = s[:100]
	}
	return s
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// wantFace: Home is on screen with the live face on (and a client).
func (a *App) wantFace() bool {
	m := a.Model
	return a.client != nil && a.pollOn && m.View == ViewDash && m.FaceMode != FaceTime && m.Dlg == nil
}
