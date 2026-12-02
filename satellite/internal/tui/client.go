package tui

import (
	"lenovo-satellite/internal/faceimg"

	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

// Client talks to clockd's web API the way the web UI does: the same JSON
// calls and the same checks (an allowed Host; no Origin and no
// Sec-Fetch-Site, which the clock accepts from non-browsers; a clocktui
// User-Agent). Every call times out; the server's error message comes back
// in an *APIError.
const (
	timeout    = 5 * time.Second
	cookieName = "clockd_session"
	maxBody    = 4 << 20
	// pollEvery: how often the login waits for the button (the web UI: 1 s)
	pollEvery = time.Second
)

// Client is one clock.
type Client struct {
	base *url.URL
	http *http.Client
	slow *http.Client // a Wi-Fi scan takes longer than a call
	// updates: the clock downloads (up to 5 min) or checks a package before it answers
	updates *http.Client
	ua      string
	token   string // the session cookie's value: never printed
	sess    SessionStore
}

// NewClient prepares a client for base (http://<clock>[:port]). A stored
// session is loaded; Me tells whether it still works.
func NewClient(base, ua string, store SessionStore) (*Client, error) {
	if path, ok := strings.CutPrefix(base, "unix:"); ok { // clockd -tui: the clock's own socket
		return newSocketClient(path, ua), nil
	}
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return nil, fmt.Errorf("%q is not a clock address; use http://<clock-ip>[:port]", base)
	}
	u.Path = strings.TrimSuffix(u.Path, "/")
	u.RawQuery, u.Fragment = "", ""
	c := &Client{base: u, http: &http.Client{Timeout: timeout}, slow: &http.Client{Timeout: 30 * time.Second}, updates: &http.Client{Timeout: 6 * time.Minute}, ua: ua, sess: store}
	if store != nil {
		c.token, _ = store.Load(u.Host)
	}
	return c, nil
}

// newSocketClient talks to clockd over its local Unix socket (clockd -tui
// in a root shell on the clock): logged in by being root, no session kept.
func newSocketClient(path, ua string) *Client {
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", path)
	}}
	u := &url.URL{Scheme: "http", Host: "localhost"}
	mk := func(t time.Duration) *http.Client { return &http.Client{Timeout: t, Transport: tr} }
	return &Client{base: u, http: mk(timeout), slow: mk(30 * time.Second), updates: mk(6 * time.Minute), ua: ua}
}

// Host is the clock's host:port (the session file's name).
func (c *Client) Host() string { return c.base.Host }

// Token is the session token (tests; never shown).
func (c *Client) Token() string { return c.token }

// APIError is a refused call: the server's message with its status, or a
// transport error with Status 0.
type APIError struct {
	Status int
	Msg    string
}

func (e *APIError) Error() string { return e.Msg }

// ErrUnauthorized: the session is gone (logged out, revoked, expired).
var ErrUnauthorized = errors.New("login required")

// IsUnauthorized reports a 401.
func IsUnauthorized(err error) bool {
	var ae *APIError
	return errors.As(err, &ae) && ae.Status == http.StatusUnauthorized
}

func (c *Client) do(ctx context.Context, method, path string, body any, out any) (*http.Response, error) {
	return c.doWith(ctx, c.http, method, path, body, out)
}

func (c *Client) doWith(ctx context.Context, cl *http.Client, method, path string, body any, out any) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return nil, err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base.String()+path, rd)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", c.ua)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	if c.token != "" {
		req.AddCookie(&http.Cookie{Name: cookieName, Value: c.token})
	}
	resp, err := cl.Do(req)
	if err != nil {
		msg := err.Error()
		if errors.Is(err, context.Canceled) {
			msg = "cancelled"
		} else if errors.Is(err, context.DeadlineExceeded) {
			msg = "no answer in time"
		}
		return nil, &APIError{Msg: fmt.Sprintf("%s: %s", c.Host(), msg)}
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		var e struct {
			Error string `json:"error"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&e) != nil || e.Error == "" {
			e.Error = resp.Status
		}
		if resp.StatusCode == http.StatusUnauthorized && e.Error == "" {
			e.Error = ErrUnauthorized.Error()
		}
		return resp, &APIError{Status: resp.StatusCode, Msg: e.Error}
	}
	if out != nil {
		if err := json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(out); err != nil {
			return resp, &APIError{Msg: "bad answer from the clock: " + err.Error()}
		}
	}
	return resp, nil
}

// keep stores the session cookie an answer set ("" = cleared).
func (c *Client) keep(resp *http.Response) {
	for _, k := range resp.Cookies() {
		if k.Name != cookieName {
			continue
		}
		c.token = k.Value
		if c.sess != nil {
			if k.Value == "" {
				c.sess.Clear(c.Host())
			} else if err := c.sess.Save(c.Host(), k.Value); err != nil {
				c.token = "" // a token that cannot be kept is not used
			}
		}
	}
}

// ---- login (internal/web/auth.go) ----

// Methods says which logins the clock allows.
func (c *Client) Methods(ctx context.Context) (m Methods, err error) {
	_, err = c.do(ctx, "GET", "/api/auth/methods", nil, &m)
	return m, err
}

type loginRequest struct {
	ID        string `json:"id"`
	Code      string `json:"code"`
	ExpiresIn int    `json:"expires_in"`
}

// requestLogin asks for a code; "too soon" after a finished request is
// retried like the web UI does (three times, 2 s apart).
func (c *Client) requestLogin(ctx context.Context) (loginRequest, error) {
	for i := 0; ; i++ {
		var r loginRequest
		_, err := c.do(ctx, "POST", "/api/auth/request", struct{}{}, &r)
		if err == nil {
			return r, nil
		}
		var ae *APIError
		if i < 3 && errors.As(err, &ae) && ae.Status == http.StatusTooManyRequests && strings.Contains(ae.Msg, "too soon") {
			if !sleep(ctx, 2*time.Second) {
				return r, ctx.Err()
			}
			continue
		}
		return r, err
	}
}

// LoginState is where a button login stands.
type LoginState int

const (
	LoginPending LoginState = iota
	LoginApproved
	LoginDenied
	LoginExpired
)

// pollLogin asks once; an approved login's cookie is kept.
func (c *Client) pollLogin(ctx context.Context, id string) (LoginState, int, error) {
	var r struct {
		State     string `json:"state"`
		ExpiresIn int    `json:"expires_in"`
	}
	resp, err := c.do(ctx, "GET", "/api/auth/poll?id="+url.QueryEscape(id), nil, &r)
	if err != nil {
		if ctx.Err() != nil {
			return LoginPending, 0, ctx.Err()
		}
		// the clock restarting drops the answer or fails: keep waiting like
		// the web UI does
		var ae *APIError
		if errors.As(err, &ae) && (ae.Status == 0 || ae.Status >= 500) {
			return LoginPending, 0, nil
		}
		return LoginPending, 0, err
	}
	switch r.State {
	case "approved":
		c.keep(resp)
		return LoginApproved, 0, nil
	case "denied":
		return LoginDenied, 0, nil
	case "pending":
		return LoginPending, r.ExpiresIn, nil
	}
	return LoginExpired, 0, nil
}

// Login runs the button login: asks for a code (shown on the clock), then
// polls once a second until the button approved it, it was denied or the
// code expired. show gets the code and the seconds left. Cancel the context
// to give up (the request is cancelled on the clock too).
func (c *Client) Login(ctx context.Context, show func(code string, left int)) error {
	req, err := c.requestLogin(ctx)
	if err != nil {
		return err
	}
	if show != nil {
		show(req.Code, req.ExpiresIn)
	}
	left := req.ExpiresIn
	for {
		st, l, err := c.pollLogin(ctx, req.ID)
		if err != nil {
			return err
		}
		if st != LoginPending {
			switch st {
			case LoginApproved:
				return nil
			case LoginDenied:
				return errors.New("the login was denied on the clock")
			default:
				return errors.New("the code expired")
			}
		}
		// the countdown runs on here between polls (a poll that failed
		// has no answer of its own)
		if l > 0 {
			left = l
		} else if left > 0 {
			left--
		}
		if show != nil {
			show(req.Code, left)
		}
		if !sleep(ctx, pollEvery) {
			c.CancelLogin(context.Background(), req.ID)
			return ctx.Err()
		}
	}
}

// CancelLogin withdraws a waiting request.
func (c *Client) CancelLogin(ctx context.Context, id string) {
	c.do(ctx, "POST", "/api/auth/cancel?id="+url.QueryEscape(id), nil, nil)
}

// PasswordLogin logs in with the web UI's password (when one is set).
func (c *Client) PasswordLogin(ctx context.Context, password string) error {
	resp, err := c.do(ctx, "POST", "/api/auth/password/login", map[string]string{"password": password}, nil)
	if err != nil {
		return err
	}
	c.keep(resp)
	if c.token == "" {
		return errors.New("the clock set no session")
	}
	return nil
}

// Me validates the session; it returns the label the clock lists it under.
func (c *Client) Me(ctx context.Context) (label string, err error) {
	var m struct {
		Session string `json:"session"`
		Label   string `json:"label"`
	}
	_, err = c.do(ctx, "GET", "/api/auth/me", nil, &m)
	if IsUnauthorized(err) {
		c.token = ""
		if c.sess != nil {
			c.sess.Clear(c.Host())
		}
	}
	return m.Label, err
}

// Logout ends the session on the clock and here.
func (c *Client) Logout(ctx context.Context) {
	resp, err := c.do(ctx, "POST", "/api/auth/logout", nil, nil)
	if err == nil {
		c.keep(resp)
	}
	c.token = ""
	if c.sess != nil {
		c.sess.Clear(c.Host())
	}
}

// ---- reading ----

func (c *Client) Status(ctx context.Context) (s *Status, err error) {
	s = &Status{}
	_, err = c.do(ctx, "GET", "/api/status", nil, s)
	return s, err
}

func (c *Client) Alarms(ctx context.Context) (a *Alarms, err error) {
	a = &Alarms{}
	_, err = c.do(ctx, "GET", "/api/alarms", nil, a)
	return a, err
}

// Clocks lists this clock first, then the others found on the network.
func (c *Client) Clocks(ctx context.Context) ([]Peer, error) {
	var r struct {
		Clocks []Peer `json:"clocks"`
	}
	if _, err := c.do(ctx, "GET", "/api/clocks", nil, &r); err != nil {
		return nil, err
	}
	return r.Clocks, nil
}

func (c *Client) Config(ctx context.Context) (cfg *Config, err error) {
	cfg = &Config{}
	_, err = c.do(ctx, "GET", "/api/config", nil, cfg)
	return cfg, err
}

// WifiStatus is the connected network's name (GET /api/wifi, status part).
func (c *Client) Wifi(ctx context.Context) (ssid string, err error) {
	var r struct {
		Status struct {
			SSID string `json:"ssid"`
		} `json:"status"`
	}
	if _, err = c.do(ctx, "GET", "/api/wifi", nil, &r); err != nil {
		return "", err
	}
	return r.Status.SSID, nil
}

// ConfigMap is GET /api/config as the clock keeps it: one object with
// dotted keys ("display.eyes"), plus the enabled wake words (objects: id,
// name...). The words are only carried along: saving posts the settings
// object, which holds its own wake_words list.
func (c *Client) ConfigMap(ctx context.Context) (cfg map[string]any, words []map[string]any, err error) {
	var r struct {
		Config   map[string]any   `json:"config"`
		WakeWord []map[string]any `json:"wake_words"`
	}
	if _, err = c.do(ctx, "GET", "/api/config", nil, &r); err != nil {
		return nil, nil, err
	}
	return flatten(r.Config), r.WakeWord, nil
}

// flatten turns the clock's nested settings object into dotted keys
// ({"display":{"eyes":true}} -> {"display.eyes":true}), the way the web UI
// names its fields; nest() is the way back.
func flatten(m map[string]any) map[string]any {
	out := map[string]any{}
	var walk func(p string, m map[string]any)
	walk = func(p string, m map[string]any) {
		for k, v := range m {
			key := k
			if p != "" {
				key = p + "." + k
			}
			if sub, ok := v.(map[string]any); ok {
				walk(key, sub)
			} else {
				out[key] = v
			}
		}
	}
	walk("", m)
	return out
}

func nest(flat map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range flat {
		parts := strings.Split(k, ".")
		m := out
		for _, p := range parts[:len(parts)-1] {
			sub, ok := m[p].(map[string]any)
			if !ok {
				sub = map[string]any{}
				m[p] = sub
			}
			m = sub
		}
		m[parts[len(parts)-1]] = v
	}
	return out
}

// SaveConfig posts the whole settings object; the answer is what the clock
// kept (it validates first and refuses what it does not take).
func (c *Client) SaveConfig(ctx context.Context, cfg map[string]any) (kept map[string]any, err error) {
	var r struct {
		Config map[string]any `json:"config"`
	}
	if _, err = c.do(ctx, "POST", "/api/config", nest(cfg), &r); err != nil {
		return nil, err
	}
	return flatten(r.Config), nil
}

// ---- changing ----

// Action posts /api/action/{name}?value=v (volume 0-1, night_light 0-255,
// mute/dnd/night_mode 0 or 1, stop_playing, sync_time, set_time = Unix
// seconds, snooze_cancel, ...: webBackend.Action in cmd/clockd/webui.go).
func (c *Client) Action(ctx context.Context, name string, value float64) error {
	_, err := c.do(ctx, "POST", "/api/action/"+url.PathEscape(name)+"?value="+strconv.FormatFloat(value, 'f', -1, 64), struct{}{}, nil)
	return err
}

// SaveAlarms stores the whole list (the web UI's alSave) and returns what
// the clock kept.
func (c *Client) SaveAlarms(ctx context.Context, list []Alarm) (*Alarms, error) {
	var al Alarms
	_, err := c.do(ctx, "POST", "/api/alarms", list, &al)
	if err != nil {
		return nil, err
	}
	return &al, nil
}

// SkipAlarm skips (or stops skipping) an alarm's next ring.
func (c *Client) SkipAlarm(ctx context.Context, id string, skip bool) (*Alarms, error) {
	var al Alarms
	_, err := c.do(ctx, "POST", "/api/alarms/skip", map[string]any{"id": id, "skip": skip}, &al)
	if err != nil {
		return nil, err
	}
	return &al, nil
}

// Radio is GET /api/radio.
func (c *Client) Radio(ctx context.Context) (r *Radio, err error) {
	r = &Radio{}
	_, err = c.do(ctx, "GET", "/api/radio", nil, r)
	return r, err
}

// RadioOp is POST /api/radio/{op} with body; every answer is the radio's
// state (play {hz}, stop, search, favs {favs: [hz...]}).
func (c *Client) RadioOp(ctx context.Context, op string, body any) (*Radio, error) {
	var r Radio
	if body == nil {
		body = struct{}{}
	}
	_, err := c.do(ctx, "POST", "/api/radio/"+op, body, &r)
	if err != nil {
		return nil, err
	}
	return &r, nil
}

// USBPlay plays a file from the drive; queue is the order to play in (paths).
func (c *Client) USBPlay(ctx context.Context, path string, queue []string) error {
	body := map[string]any{"path": path}
	if len(queue) > 0 {
		body["queue"] = queue
	}
	_, err := c.do(ctx, "POST", "/api/usb/play", body, nil)
	return err
}

// USBPause pauses or resumes the USB player.
func (c *Client) USBPause(ctx context.Context, paused bool) error {
	_, err := c.do(ctx, "POST", "/api/usb/pause", map[string]bool{"paused": paused}, nil)
	return err
}

// USBSkip moves one track forward (1) or back (-1).
func (c *Client) USBSkip(ctx context.Context, steps int) error {
	_, err := c.do(ctx, "POST", "/api/usb/skip", map[string]int{"steps": steps}, nil)
	return err
}

func (c *Client) USB(ctx context.Context) (u *USB, err error) {
	u = &USB{}
	_, err = c.do(ctx, "GET", "/api/usb", nil, u)
	return u, err
}

func (c *Client) Library(ctx context.Context) (l *Library, err error) {
	l = &Library{}
	_, err = c.do(ctx, "GET", "/api/usb/library", nil, l)
	return l, err
}

// ---- system pages ----

// Logs is the last n lines of the clock's log (GET /api/logs?n=).
func (c *Client) Logs(ctx context.Context, n int) ([]string, error) {
	var r struct {
		Lines []string `json:"lines"`
	}
	_, err := c.do(ctx, "GET", "/api/logs?n="+strconv.Itoa(n), nil, &r)
	return r.Lines, err
}

func (c *Client) WakeHistory(ctx context.Context) (w *WakeHistory, err error) {
	w = &WakeHistory{}
	_, err = c.do(ctx, "GET", "/api/wake/history", nil, w)
	return w, err
}

func (c *Client) WifiInfo(ctx context.Context) (w *WifiInfo, err error) {
	w = &WifiInfo{}
	_, err = c.do(ctx, "GET", "/api/wifi", nil, w)
	return w, err
}

func (c *Client) WifiScan(ctx context.Context) ([]WifiNetwork, error) {
	var r struct {
		Networks []WifiNetwork `json:"networks"`
	}
	_, err := c.doWith(ctx, c.slow, "POST", "/api/wifi/scan", struct{}{}, &r)
	return r.Networks, err
}

// WifiSwitch connects to a saved network; WifiForget removes it.
func (c *Client) WifiSwitch(ctx context.Context, id int) error {
	_, err := c.do(ctx, "POST", "/api/wifi/switch?id="+strconv.Itoa(id), struct{}{}, nil)
	return err
}

func (c *Client) WifiForget(ctx context.Context, id int) error {
	_, err := c.do(ctx, "POST", "/api/wifi/forget?id="+strconv.Itoa(id), struct{}{}, nil)
	return err
}

// WifiConnect joins a network with its password (the password is sent once
// and never kept here).
func (c *Client) WifiConnect(ctx context.Context, ssid, password string, hidden bool) error {
	_, err := c.do(ctx, "POST", "/api/wifi/connect", map[string]any{"ssid": ssid, "password": password, "hidden": hidden}, nil)
	return err
}

func (c *Client) Update(ctx context.Context) (u *UpdateInfo, err error) {
	u = &UpdateInfo{}
	_, err = c.do(ctx, "GET", "/api/update", nil, u)
	return u, err
}

// UpdateOp is POST /api/update/{op}: check, download, install {allow_
// downgrade}, cancel, revert, dismiss.
func (c *Client) UpdateOp(ctx context.Context, op string, body any) (u *UpdateInfo, err error) {
	u = &UpdateInfo{}
	if body == nil {
		body = struct{}{}
	}
	cl := c.http
	switch op {
	case "check", "download", "install": // the clock fetches or unpacks a package first
		cl = c.updates
	}
	_, err = c.doWith(ctx, cl, "POST", "/api/update/"+op, body, u)
	return u, err
}

// UpdateUpload sends a package file from this computer (POST
// /api/update/upload, the raw file as the body); the answer shows what it
// would install.
func (c *Client) UpdateUpload(ctx context.Context, path string) (u *UpdateInfo, err error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	req, err := http.NewRequestWithContext(ctx, "POST", c.base.String()+"/api/update/upload", f)
	if err != nil {
		return nil, err
	}
	if st, err := f.Stat(); err == nil {
		req.ContentLength = st.Size()
	}
	req.Header.Set("User-Agent", c.ua)
	req.Header.Set("Content-Type", "application/octet-stream")
	if c.token != "" {
		req.AddCookie(&http.Cookie{Name: cookieName, Value: c.token})
	}
	resp, err := c.updates.Do(req)
	if err != nil {
		return nil, &APIError{Msg: c.Host() + ": " + err.Error()}
	}
	defer resp.Body.Close()
	u = &UpdateInfo{}
	if resp.StatusCode/100 != 2 {
		var e struct {
			Error string `json:"error"`
		}
		if json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(&e) != nil || e.Error == "" {
			e.Error = resp.Status
		}
		return nil, &APIError{Status: resp.StatusCode, Msg: e.Error}
	}
	return u, json.NewDecoder(io.LimitReader(resp.Body, maxBody)).Decode(u)
}

func (c *Client) Sessions(ctx context.Context) (l []Session, err error) {
	var r struct {
		Sessions []Session `json:"sessions"`
	}
	_, err = c.do(ctx, "GET", "/api/auth/sessions", nil, &r)
	return r.Sessions, err
}

// RevokeSession ends one login on the clock: the exact id, never "all but
// mine" (the list holds the user's browsers).
func (c *Client) RevokeSession(ctx context.Context, id string) error {
	_, err := c.do(ctx, "DELETE", "/api/auth/sessions/"+url.PathEscape(id), nil, nil)
	return err
}

func (c *Client) SSH(ctx context.Context) (s *SSHInfo, err error) {
	s = &SSHInfo{}
	_, err = c.do(ctx, "GET", "/api/ssh", nil, s)
	return s, err
}

// Face reads what the clock's display shows now, and its half-second phase
// (ms) for timing the next read on the colon's blink.
func (c *Client) Face(ctx context.Context) (*faceimg.Face, int, error) {
	var r struct {
		faceimg.Face
		MS int `json:"ms"`
	}
	_, err := c.do(ctx, "GET", "/api/face", nil, &r)
	if err != nil {
		return nil, 0, err
	}
	f := r.Face
	return &f, r.MS, nil
}

// WakeModels lists the wake word models on the clock.
func (c *Client) WakeModels(ctx context.Context) ([]WakeModel, error) {
	var r struct {
		Models []WakeModel `json:"models"`
	}
	_, err := c.do(ctx, "GET", "/api/wake/models", nil, &r)
	return r.Models, err
}

// DeleteWakeModel removes an added model (not an active one).
func (c *Client) DeleteWakeModel(ctx context.Context, id string) error {
	_, err := c.do(ctx, "DELETE", "/api/wake/models/"+url.PathEscape(id), nil, nil)
	return err
}

// Mic reads the microphone meter.
func (c *Client) Mic(ctx context.Context) (*MicLevel, error) {
	l := &MicLevel{}
	_, err := c.do(ctx, "GET", "/api/mic", nil, l)
	return l, err
}

// Methods: whether a password login is set (GET /api/auth/methods).
func (c *Client) PasswordSet(ctx context.Context) (bool, error) {
	var r struct {
		Password bool `json:"password"`
	}
	_, err := c.do(ctx, "GET", "/api/auth/methods", nil, &r)
	return r.Password, err
}

// Pending: a login another browser waits for, nil none.
func (c *Client) Pending(ctx context.Context) (*PendingLogin, error) {
	var r struct {
		Pending *PendingLogin `json:"pending"`
	}
	_, err := c.do(ctx, "GET", "/api/auth/pending", nil, &r)
	return r.Pending, err
}

// AuthOp approves or denies a waiting login, sets or removes the password.
func (c *Client) AuthOp(ctx context.Context, op, arg string) error {
	var err error
	switch op {
	case "approve":
		_, err = c.do(ctx, "POST", "/api/auth/approve?code="+url.QueryEscape(arg), struct{}{}, nil)
	case "deny":
		_, err = c.do(ctx, "POST", "/api/auth/deny", struct{}{}, nil)
	case "password":
		_, err = c.do(ctx, "POST", "/api/auth/password", map[string]string{"password": arg}, nil)
	case "nopassword":
		_, err = c.do(ctx, "DELETE", "/api/auth/password", nil, nil)
	}
	return err
}

// HAEntities lists Home Assistant's entities of a domain (weather).
func (c *Client) HAEntities(ctx context.Context, domain string) ([]HAEntity, error) {
	var r struct {
		Entities []HAEntity `json:"entities"`
	}
	_, err := c.doWith(ctx, c.slow, "GET", "/api/ha/entities?domain="+url.QueryEscape(domain), nil, &r)
	return r.Entities, err
}

// HA reads the Home Assistant API's state (GET /api/ha).
func (c *Client) HA(ctx context.Context) (*HAInfo, error) {
	h := &HAInfo{}
	_, err := c.do(ctx, "GET", "/api/ha", nil, h)
	return h, err
}

// HAToken sets the access token ("" removes it).
func (c *Client) HAToken(ctx context.Context, token string) error {
	_, err := c.do(ctx, "POST", "/api/ha/token", map[string]string{"token": token}, nil)
	return err
}

// HATest tries the Home Assistant API with the saved URL and token.
func (c *Client) HATest(ctx context.Context) (*HATest, error) {
	t := &HATest{}
	_, err := c.doWith(ctx, c.slow, "POST", "/api/ha/test", struct{}{}, t)
	return t, err
}

// ESPHomeKey reads the ESPHome encryption key (the clock logs that it was shown).
func (c *Client) ESPHomeKey(ctx context.Context) (string, error) {
	var r struct {
		Key string `json:"key"`
	}
	_, err := c.do(ctx, "GET", "/api/esphome/key", nil, &r)
	return r.Key, err
}

// USBOpts sets the USB player's shuffle or repeat (POST /api/usb/opts).
func (c *Client) USBOpts(ctx context.Context, body map[string]any) error {
	_, err := c.do(ctx, "POST", "/api/usb/opts", body, nil)
	return err
}

// Uploads lists the uploaded sounds (GET /api/sounds).
func (c *Client) Uploads(ctx context.Context) ([]Upload, error) {
	var r struct {
		Sounds []Upload `json:"sounds"`
	}
	_, err := c.do(ctx, "GET", "/api/sounds", nil, &r)
	return r.Sounds, err
}

// ShowText scrolls a message across the face (POST /api/text).
func (c *Client) ShowText(ctx context.Context, text string, repeat int) error {
	_, err := c.do(ctx, "POST", "/api/text", map[string]any{"text": text, "repeat": repeat}, nil)
	return err
}

// Sleep reads the sleep sound and its timer.
func (c *Client) Sleep(ctx context.Context) (s *Sleep, err error) {
	s = &Sleep{}
	_, err = c.do(ctx, "GET", "/api/sleep", nil, s)
	return s, err
}

// SleepSet starts or stops a sleep sound ({"sound": id}, "" stops) or sets
// its timer ({"timer": minutes}, 0 off); the answer is the new state.
func (c *Client) SleepSet(ctx context.Context, body map[string]any) (s *Sleep, err error) {
	s = &Sleep{}
	_, err = c.do(ctx, "POST", "/api/sleep", body, s)
	return s, err
}

// USBMode switches the USB socket: host (a USB drive, the radio stick) or
// back to adb; the answer is the socket's state.
func (c *Client) USBMode(ctx context.Context, host bool) (u *USB, err error) {
	u = &USB{}
	_, err = c.do(ctx, "POST", "/api/usb/mode", map[string]bool{"host": host}, u)
	return u, err
}

// SSHOp changes the SSH server: {"enabled": bool}, {"key": "<public key>"}
// or {"remove": "<fingerprint>"}; the answer is its state.
func (c *Client) SSHOp(ctx context.Context, body map[string]any) (s *SSHInfo, err error) {
	s = &SSHInfo{}
	_, err = c.do(ctx, "POST", "/api/ssh", body, s)
	return s, err
}

func (c *Client) Procs(ctx context.Context) (p *Procs, err error) {
	p = &Procs{}
	_, err = c.do(ctx, "GET", "/api/procs", nil, p)
	return p, err
}

func sleep(ctx context.Context, d time.Duration) bool {
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-t.C:
		return true
	}
}
