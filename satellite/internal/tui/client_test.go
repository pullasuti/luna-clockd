package tui

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"
)

// fakeClock holds what the test handlers below share.
type fakeClock struct {
	mu       sync.Mutex
	token    string // "" until a login is approved
	polls    int    // polls before the login is approved
	pollErr  int    // an HTTP status the next polls answer with instead
	pollErrN int
	password string
	requests int
	cancels  int
	meHits   int
}

// The button login: a code, polls until approved, the cookie kept in the store.
func TestClientLogin(t *testing.T) {
	f := &fakeClock{}
	var code string
	var left int
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "POST" && r.URL.Path == "/api/auth/request":
			if r.Header.Get("User-Agent") != "clocktui/test" {
				t.Errorf("User-Agent %q", r.Header.Get("User-Agent"))
			}
			f.requests++
			http.SetCookie(w, &http.Cookie{Name: "other", Value: "x"})
			json.NewEncoder(w).Encode(map[string]any{"id": "req1", "code": "1234", "expires_in": 60})
		case r.URL.Path == "/api/auth/poll":
			if r.URL.Query().Get("id") != "req1" {
				t.Errorf("poll id %q", r.URL.Query().Get("id"))
			}
			f.mu.Lock()
			defer f.mu.Unlock()
			f.polls++
			switch {
			case f.polls == 1:
				json.NewEncoder(w).Encode(map[string]any{"state": "pending", "expires_in": 59})
			case f.polls == 2:
				w.WriteHeader(http.StatusBadGateway) // the clock restarting
			default:
				f.token = strings.Repeat("a", 64)
				http.SetCookie(w, &http.Cookie{Name: cookieName, Value: f.token, HttpOnly: true})
				json.NewEncoder(w).Encode(map[string]any{"state": "approved"})
			}
		case r.URL.Path == "/api/auth/me":
			f.mu.Lock()
			defer f.mu.Unlock()
			c, err := r.Cookie(cookieName)
			if err != nil || c.Value != f.token || f.token == "" {
				w.WriteHeader(http.StatusUnauthorized)
				json.NewEncoder(w).Encode(map[string]string{"error": ErrUnauthorized.Error()})
				return
			}
			f.meHits++
			json.NewEncoder(w).Encode(map[string]string{"session": "s1", "label": "Browser"})
		default:
			t.Errorf("unexpected call %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	store := MemoryStore{}
	c, err := NewClient(srv.URL, "clocktui/test", store)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c.Me(context.Background()); !IsUnauthorized(err) {
		t.Fatalf("without a session Me must be 401, got %v", err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var codes []string
	err = c.Login(ctx, func(cd string, l int) {
		codes = append(codes, cd)
		code, left = cd, l
	})
	if err != nil {
		t.Fatal(err)
	}
	if code != "1234" || left != 58 { // 60, 59 (pending), 58 (the failed poll counts on)
		t.Fatalf("code %q left %d", code, left)
	}
	if len(codes) < 2 {
		t.Fatalf("the code and the countdown must be shown more than once: %v", codes)
	}
	if c.Token() != f.token {
		t.Fatal("the session cookie was not kept")
	}
	if got, _ := store.Load(c.Host()); got != f.token {
		t.Fatal("the session was not stored")
	}
	if label, err := c.Me(ctx); err != nil || label != "Browser" {
		t.Fatalf("Me after login: %q %v", label, err)
	}
	// a new client finds the stored session
	c2, err := NewClient(srv.URL, "clocktui/test", store)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := c2.Me(ctx); err != nil {
		t.Fatalf("stored session: %v", err)
	}
}

// A denied login says so; a cancelled one stops polling and withdraws the
// request on the clock.
func TestClientLoginDeniedAndCancel(t *testing.T) {
	f := &fakeClock{}
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/auth/request":
			json.NewEncoder(w).Encode(map[string]any{"id": "req1", "code": "0000", "expires_in": 60})
		case "/api/auth/poll":
			f.mu.Lock()
			defer f.mu.Unlock()
			f.polls++
			if f.password == "deny" {
				json.NewEncoder(w).Encode(map[string]any{"state": "denied"})
				return
			}
			if f.pollErrN > 0 {
				f.pollErrN--
				w.WriteHeader(f.pollErr)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"state": "pending", "expires_in": 58})
		case "/api/auth/cancel":
			f.mu.Lock()
			defer f.mu.Unlock()
			f.cancels++
			if r.URL.Query().Get("id") != "req1" {
				t.Errorf("cancel id %q", r.URL.Query().Get("id"))
			}
			json.NewEncoder(w).Encode(map[string]bool{"ok": true})
		default:
			t.Errorf("unexpected call %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()

	c, _ := NewClient(srv.URL, "clocktui/test", nil)
	f.password = "deny"
	if err := c.Login(context.Background(), nil); err == nil || !strings.Contains(err.Error(), "denied") {
		t.Fatalf("denied: %v", err)
	}

	// a 4xx while polling (not the clock restarting) ends the wait
	f.password, f.pollErr, f.pollErrN = "", http.StatusBadRequest, 1
	err := c.Login(context.Background(), nil)
	var ae *APIError
	if !errors.As(err, &ae) || ae.Status != http.StatusBadRequest {
		t.Fatalf("a 400 while polling must come back as APIError, got %v", err)
	}

	// cancelling the context withdraws the request
	f.pollErr, f.pollErrN = 0, 0
	ctx, cancel := context.WithCancel(context.Background())
	go func() {
		time.Sleep(1200 * time.Millisecond) // one poll at 1 s, then the sleep
		cancel()
	}()
	err = c.Login(ctx, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancelled: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		f.mu.Lock()
		n := f.cancels
		f.mu.Unlock()
		if n == 1 {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.cancels != 1 {
		t.Fatalf("the request was cancelled %d times on the clock", f.cancels)
	}
}

// The password login keeps the cookie; a wrong password is the clock's
// message; the reads decode their JSON and a server error is an APIError.
func TestClientPasswordAndReads(t *testing.T) {
	dbm := -50
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/auth/password/login" {
			var b map[string]string
			json.NewDecoder(r.Body).Decode(&b)
			if b["password"] != "sekret" {
				w.WriteHeader(http.StatusUnauthorized)
				json.NewEncoder(w).Encode(map[string]string{"error": "wrong password"})
				return
			}
			http.SetCookie(w, &http.Cookie{Name: cookieName, Value: strings.Repeat("b", 64)})
			json.NewEncoder(w).Encode(map[string]bool{"ok": true})
			return
		}
		if c, err := r.Cookie(cookieName); err != nil || c.Value != strings.Repeat("b", 64) {
			w.WriteHeader(http.StatusUnauthorized)
			json.NewEncoder(w).Encode(map[string]string{"error": ErrUnauthorized.Error()})
			return
		}
		switch r.URL.Path {
		case "/api/status":
			io.WriteString(w, `{"version":"1.7.5","local_time":"2026-11-30 01:41:05 EET","state":"idle","volume":0.43,"wifi_dbm":`+itoa(dbm)+`,"ip":["192.0.2.10"],"wake_words":["okay nabu"]}`)
		case "/api/alarms":
			io.WriteString(w, `{"alarms":[{"id":"a1","time":"07:00","days":[1,2,3,4,5],"on":true}],"next":{"at":"2026-11-30T07:00:00+02:00","id":"a1","label":""}}`)
		case "/api/clocks":
			io.WriteString(w, `{"clocks":[{"id":"x","name":"Kitchen","version":"1.7.5","url":"http://192.0.2.10/","self":true,"online":true}]}`)
		case "/api/config":
			io.WriteString(w, `{"config":{"display":{"clock_24h":true,"colon_blink":true,"eyes":true}}}`)
		case "/api/wifi":
			io.WriteString(w, `{"status":{"state":"connected","ssid":"home"},"saved":[]}`)
		case "/api/auth/logout":
			http.SetCookie(w, &http.Cookie{Name: cookieName, Value: "", MaxAge: -1})
			json.NewEncoder(w).Encode(map[string]bool{"ok": true})
		case "/api/boom":
			w.WriteHeader(http.StatusInternalServerError)
			json.NewEncoder(w).Encode(map[string]string{"error": "the clock is busy"})
		case "/api/badjson":
			io.WriteString(w, `{"alarms": [`)
		default:
			t.Errorf("unexpected call %s %s", r.Method, r.URL.Path)
		}
	}))
	defer srv.Close()
	// the reads need the cookie: set it through a password login first
	c, _ := NewClient(srv.URL, "clocktui/test", MemoryStore{})
	if err := c.PasswordLogin(context.Background(), "nope"); err == nil || err.Error() != "wrong password" {
		t.Fatalf("wrong password: %v", err)
	}
	if err := c.PasswordLogin(context.Background(), "sekret"); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	st, err := c.Status(ctx)
	if err != nil || st.Version != "1.7.5" || st.Volume != 0.43 || st.WifiDbm == nil || *st.WifiDbm != -50 || len(st.IP) != 1 {
		t.Fatalf("status: %+v %v", st, err)
	}
	if t2, ok := clock(st.LocalTime, st.UTCOffset); !ok || t2.Hour() != 1 || t2.Minute() != 41 {
		t.Fatalf("local_time %q -> %v %v", st.LocalTime, t2, ok)
	}
	al, err := c.Alarms(ctx)
	if err != nil || len(al.Alarms) != 1 || al.Next == nil || al.Next.ID != "a1" {
		t.Fatalf("alarms: %+v %v", al, err)
	}
	cl, err := c.Clocks(ctx)
	if err != nil || len(cl) != 1 || !cl[0].Self || cl[0].URL != "http://192.0.2.10/" {
		t.Fatalf("clocks: %+v %v", cl, err)
	}
	cfg, err := c.Config(ctx)
	if err != nil || !cfg.Config.Display.Clock24h || !cfg.Config.Display.Eyes {
		t.Fatalf("config: %+v %v", cfg, err)
	}
	ssid, err := c.Wifi(ctx)
	if err != nil || ssid != "home" {
		t.Fatalf("wifi: %q %v", ssid, err)
	}
	// a server error: the clock's message with the status
	_, err = c.do(ctx, "GET", "/api/boom", nil, nil)
	var ae *APIError
	if !errors.As(err, &ae) || ae.Status != 500 || ae.Msg != "the clock is busy" {
		t.Fatalf("boom: %v", err)
	}
	// a JSON answer that does not fit
	_, err = c.do(ctx, "GET", "/api/badjson", nil, &Alarms{})
	if err == nil || !strings.Contains(err.Error(), "bad answer") {
		t.Fatalf("bad json: %v", err)
	}
	// logout ends the session here and on the clock
	c.Logout(ctx)
	if c.Token() != "" {
		t.Fatal("logout kept the token")
	}
	if _, err := c.Me(ctx); !IsUnauthorized(err) {
		t.Fatalf("after logout Me must be 401: %v", err)
	}
}

func itoa(v int) string { return strconv.Itoa(v) }

// The changing calls go to the web UI's endpoints with the web UI's bodies.
func TestClientChanges(t *testing.T) {
	type call struct{ method, path, body string }
	var calls []call
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		b, _ := io.ReadAll(r.Body)
		calls = append(calls, call{r.Method, r.URL.RequestURI(), string(b)})
		switch r.URL.Path {
		case "/api/action/volume", "/api/action/sync_time":
			if r.URL.Query().Get("value") == "" {
				w.WriteHeader(http.StatusBadRequest)
			}
			json.NewEncoder(w).Encode(map[string]bool{"ok": true})
		case "/api/action/set_time":
			w.WriteHeader(http.StatusBadRequest)
			json.NewEncoder(w).Encode(map[string]string{"error": "set_time: too far off"})
		case "/api/alarms":
			var l []Alarm
			json.Unmarshal(b, &l)
			l[0].ID = "given" // the clock names a new alarm
			json.NewEncoder(w).Encode(map[string]any{"alarms": l, "today": ""})
		case "/api/alarms/skip":
			json.NewEncoder(w).Encode(map[string]any{"alarms": []map[string]any{{"id": "a1", "skip": "2026-12-01"}}})
		case "/api/radio":
			json.NewEncoder(w).Encode(map[string]any{"stick": "RTL2838UHIDIR", "found": true, "playing": 91200000, "favs": []int{91200000}})
		case "/api/radio/play":
			if r.Method != "POST" {
				w.WriteHeader(http.StatusMethodNotAllowed)
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"stick": "RTL2838UHIDIR", "found": true, "playing": 91300000})
		case "/api/usb":
			// host mode as cmd/clockd/usb.go Status sends it: attached is an
			// ARRAY of what is plugged in (a bool decode failed the whole call)
			io.WriteString(w, `{"mode":"host","device":"/dev/sda1","fs":"vfat","options":"rw,relatime","mounted":true,"switching":false,"adb":true,"attached":["Acme USB Disk"],"drive":"/dev/sda1#3","size_bytes":31166438400,"free_bytes":15001231360}`)
		case "/api/usb/library", "/api/usb/play", "/api/usb/pause", "/api/usb/skip":
			json.NewEncoder(w).Encode(map[string]any{"ok": true, "mode": "host", "mounted": true, "tracks": []map[string]any{{"p": "a.mp3", "t": "A", "s": 12}}})
		default:
			t.Errorf("unexpected call %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c, _ := NewClient(srv.URL, "clocktui/test", MemoryStore{})
	ctx := context.Background()
	if err := c.Action(ctx, "volume", 0.48); err != nil {
		t.Fatal(err)
	}
	if calls[0].path != "/api/action/volume?value=0.48" || calls[0].method != "POST" {
		t.Errorf("volume: %+v", calls[0])
	}
	if err := c.Action(ctx, "sync_time", 0); err != nil {
		t.Fatal(err)
	}
	if calls[1].path != "/api/action/sync_time?value=0" {
		t.Errorf("sync_time: %+v", calls[1])
	}
	al, err := c.SaveAlarms(ctx, []Alarm{{Time: "07:00", On: true}})
	if err != nil || len(al.Alarms) != 1 || al.Alarms[0].ID != "given" {
		t.Fatalf("save alarms: %+v %v", al, err)
	}
	if calls[2].path != "/api/alarms" || calls[2].body != `[{"id":"","time":"07:00","on":true,"label":""}]` {
		t.Errorf("alarms body is the bare list: %+v", calls[2])
	}
	al, err = c.SkipAlarm(ctx, "a1", true)
	if err != nil || al.Alarms[0].Skip != "2026-12-01" || calls[3].body != `{"id":"a1","skip":true}` {
		t.Fatalf("skip: %+v %v %s", al, err, calls[3].body)
	}
	r, err := c.Radio(ctx)
	if err != nil || !r.Found || r.Playing != 91200000 || len(r.Favs) != 1 || r.startHz() != 91200000 {
		t.Fatalf("radio: %+v %v", r, err)
	}
	if calls[4].method != "GET" || calls[4].path != "/api/radio" {
		t.Errorf("radio is a GET: %+v", calls[4])
	}
	r, err = c.RadioOp(ctx, "play", map[string]int{"hz": 91300000})
	if err != nil || r.Playing != 91300000 || calls[5].body != `{"hz":91300000}` {
		t.Fatalf("radio play: %+v %v %s", r, err, calls[5].body)
	}
	u, err := c.USB(ctx)
	if err != nil || !u.Mounted || u.Mode != "host" || u.Device != "/dev/sda1" || len(u.Attached) != 1 || u.Attached[0] != "Acme USB Disk" {
		t.Fatalf("usb: %+v %v", u, err)
	}
	l, err := c.Library(ctx)
	if err != nil || len(l.Tracks) != 1 || l.Tracks[0].Path != "a.mp3" || l.Tracks[0].Secs != 12 {
		t.Fatalf("library: %+v %v", l, err)
	}
	if err := c.USBPlay(ctx, "a.mp3", []string{"a.mp3", "b.mp3"}); err != nil || calls[8].body != `{"path":"a.mp3","queue":["a.mp3","b.mp3"]}` {
		t.Fatalf("usb play: %v %s", err, calls[8].body)
	}
	if err := c.USBPause(ctx, true); err != nil || calls[9].body != `{"paused":true}` {
		t.Fatalf("usb pause: %v %s", err, calls[9].body)
	}
	if err := c.USBSkip(ctx, -1); err != nil || calls[10].body != `{"steps":-1}` {
		t.Fatalf("usb skip: %v %s", err, calls[10].body)
	}
	// the clock's refusal comes back with its message
	if err := c.Action(ctx, "set_time", 1<<40); err != nil {
		var ae *APIError
		if !errors.As(err, &ae) || ae.Status != 400 {
			t.Fatalf("a refused action is an APIError: %v", err)
		}
	}
}

// The settings: read as the clock keeps them, posted whole.
func TestClientConfig(t *testing.T) {
	var posted map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case "GET":
			io.WriteString(w, `{"config":{"display":{"eyes":true,"brightness":16},"voice":{"snooze_minutes":10},"ntp_server":"","wake_words":[{"id":"okay_nabu"}]},"wake_words":[{"id":"okay_nabu","name":"Okay Nabu"}]}`)
		case "POST":
			body, _ := io.ReadAll(r.Body)
			// the clock decodes into its typed config: a string where it keeps
			// an int (voice.snooze_minutes) fails the whole request
			var typed struct {
				Voice struct {
					SnoozeMinutes int `json:"snooze_minutes"`
				} `json:"voice"`
			}
			if err := json.Unmarshal(body, &typed); err != nil {
				w.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(w).Encode(map[string]string{"error": err.Error()})
				return
			}
			var nested map[string]any
			json.Unmarshal(body, &nested)
			posted = flatten(nested) // what the clock would answer, flat
			if posted["display.brightness"] != 9.0 {
				w.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(w).Encode(map[string]string{"error": "display.brightness: 9 is not a step"})
				return
			}
			json.NewEncoder(w).Encode(map[string]any{"config": posted})
		}
	}))
	defer srv.Close()
	c, _ := NewClient(srv.URL, "clocktui/test", MemoryStore{})
	ctx := context.Background()
	cfg, words, err := c.ConfigMap(ctx)
	if err != nil || cfg["display.eyes"] != true || cfg["display.brightness"] != 16.0 || cfg["voice.snooze_minutes"] != 10.0 || len(words) != 1 {
		t.Fatalf("config: %v %v %v", cfg, words, err)
	}
	// the web UI's merge: fresh settings, the changed key on top, whole object
	fresh, _, _ := c.ConfigMap(ctx)
	fresh["display.brightness"] = 9.0
	kept, err := c.SaveConfig(ctx, fresh)
	if err != nil || kept["display.brightness"] != 9.0 || kept["display.eyes"] != true || posted["ntp_server"] != "" {
		t.Fatalf("save: %v %v", kept, err)
	}
	if len(posted["wake_words"].([]any)) != 1 { // the clock's own list travels along
		t.Fatalf("wake words: %v", posted["wake_words"])
	}
	fresh["display.brightness"] = 7.0
	_, err = c.SaveConfig(ctx, fresh)
	var ae *APIError
	if !errors.As(err, &ae) || ae.Status != 400 || ae.Msg != "display.brightness: 9 is not a step" {
		t.Fatalf("a refusal keeps the clock's message: %v", err)
	}
	// the snooze goes as a number; as text the clock refuses everything
	fresh["display.brightness"] = 9.0
	fresh["voice.snooze_minutes"] = 15.0
	if kept, err = c.SaveConfig(ctx, fresh); err != nil || kept["voice.snooze_minutes"] != 15.0 {
		t.Fatalf("snooze as a number: %v %v", kept, err)
	}
	fresh["voice.snooze_minutes"] = "20"
	_, err = c.SaveConfig(ctx, fresh)
	if !errors.As(err, &ae) || ae.Status != 400 || !strings.Contains(ae.Msg, "snooze_minutes") {
		t.Fatalf("the clock refuses a text snooze: %v", err)
	}
	if typed := cfgTyped(kept); typed == nil || !typed.Config.Display.Eyes || typed.Config.Display.Clock24h {
		t.Fatalf("the face's settings: %+v", typed)
	}
	if cfgTyped(map[string]any{"display.colon_blink": false}).Config.Display.ColonBlink {
		t.Fatal("colon blink off read")
	}
}

// The system pages' calls.
func TestClientSystem(t *testing.T) {
	var deleted []string
	var dmu sync.Mutex
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == "GET" && r.URL.Path == "/api/logs":
			json.NewEncoder(w).Encode(map[string]any{"lines": []string{"a " + r.URL.Query().Get("n")}})
		case r.Method == "GET" && r.URL.Path == "/api/wake/history":
			io.WriteString(w, `{"events":[{"at":"2026-11-30T02:05:00+02:00","kind":"detected","word":"Okay Nabu","score":0.98,"threshold":0.97}],"sensitivity":"slight","thresholds":{"Okay Nabu":{"slight":0.97}}}`)
		case r.Method == "GET" && r.URL.Path == "/api/wifi":
			io.WriteString(w, `{"status":{"state":"COMPLETED","ssid":"home","ip":"192.0.2.10"},"saved":[{"id":0,"ssid":"home","current":true}]}`)
		case r.Method == "POST" && r.URL.Path == "/api/wifi/scan":
			io.WriteString(w, `{"networks":[{"ssid":"cafe","signal":-70,"freq":2437,"security":"open"}]}`)
		case r.Method == "POST" && r.URL.Path == "/api/wifi/switch":
			if r.URL.Query().Get("id") != "1" {
				w.WriteHeader(http.StatusBadRequest)
			}
			json.NewEncoder(w).Encode(map[string]bool{"ok": true})
		case r.Method == "POST" && r.URL.Path == "/api/wifi/forget":
			json.NewEncoder(w).Encode(map[string]bool{"ok": r.URL.Query().Get("id") == "2"})
		case r.Method == "POST" && r.URL.Path == "/api/wifi/connect":
			var m map[string]string
			json.NewDecoder(r.Body).Decode(&m)
			if m["password"] != "pw" || m["ssid"] != "cafe" {
				w.WriteHeader(http.StatusBadRequest)
				json.NewEncoder(w).Encode(map[string]string{"error": "wrong password"})
			} else {
				json.NewEncoder(w).Encode(map[string]bool{"ok": true})
			}
		case r.Method == "GET" && r.URL.Path == "/api/update":
			io.WriteString(w, `{"version":"1.7.5","go":"go1.27.3","online":{"enabled":false}}`)
		case r.Method == "POST" && r.URL.Path == "/api/update/check":
			io.WriteString(w, `{"version":"1.7.5","online":{"enabled":true,"checking":true}}`)
		case r.Method == "GET" && r.URL.Path == "/api/auth/sessions":
			io.WriteString(w, `{"sessions":[{"id":"s1","label":"Browser","current":true},{"id":"s2","label":"Firefox","ip":"192.0.2.5"}]}`)
		case r.Method == "DELETE" && strings.HasPrefix(r.URL.Path, "/api/auth/sessions/"):
			dmu.Lock()
			deleted = append(deleted, strings.TrimPrefix(r.URL.Path, "/api/auth/sessions/")) // a plain handler has no PathValue
			dmu.Unlock()
			json.NewEncoder(w).Encode(map[string]bool{"ok": true})
		case r.Method == "GET" && r.URL.Path == "/api/ssh":
			io.WriteString(w, `{"available":true,"enabled":true,"running":true,"host_key":"SHA256:x","max":20,"keys":[{"type":"ssh-ed25519","fingerprint":"SHA256:y","comment":"a@b"}]}`)
		case r.Method == "GET" && r.URL.Path == "/api/procs":
			io.WriteString(w, `{"cores":4,"cpu_busy":11.5,"mem_avail_mb":400,"mem_total_mb":480,"procs":[{"pid":8325,"name":"clockd","cpu":8.7,"mem_mb":28.3,"threads":15,"up_s":6600}]}`)
		default:
			t.Errorf("unexpected call %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()
	c, _ := NewClient(srv.URL, "clocktui/test", MemoryStore{})
	ctx := context.Background()
	if l, err := c.Logs(ctx, 50); err != nil || len(l) != 1 || l[0] != "a 50" {
		t.Fatalf("logs: %v %v", l, err)
	}
	if w, err := c.WakeHistory(ctx); err != nil || len(w.Events) != 1 || w.Events[0].Word != "Okay Nabu" || w.Events[0].Threshold != 0.97 || w.Thresholds["Okay Nabu"] == nil {
		t.Fatalf("wake: %+v %v", w, err)
	}
	if wi, err := c.WifiInfo(ctx); err != nil || wi.Status.State != "COMPLETED" || len(wi.Saved) != 1 || !wi.Saved[0].Current {
		t.Fatalf("wifi: %+v %v", wi, err)
	}
	if n, err := c.WifiScan(ctx); err != nil || len(n) != 1 || n[0].Security != "open" {
		t.Fatalf("scan: %+v %v", n, err)
	}
	if err := c.WifiSwitch(ctx, 1); err != nil {
		t.Fatalf("switch: %v", err)
	}
	if err := c.WifiForget(ctx, 2); err != nil {
		t.Fatalf("forget: %v", err)
	}
	if err := c.WifiConnect(ctx, "cafe", "pw", false); err != nil {
		t.Fatalf("connect: %v", err)
	}
	if err := c.WifiConnect(ctx, "cafe", "no", false); err == nil || err.Error() != "wrong password" {
		t.Fatalf("a refused connection keeps the clock's message: %v", err)
	}
	if u, err := c.Update(ctx); err != nil || u.Version != "1.7.5" || u.Online.Enabled {
		t.Fatalf("update: %+v %v", u, err)
	}
	if u, err := c.UpdateOp(ctx, "check", nil); err != nil || !u.Online.Checking {
		t.Fatalf("check: %+v %v", u, err)
	}
	if l, err := c.Sessions(ctx); err != nil || len(l) != 2 || !l[0].Current || l[1].IP != "192.0.2.5" {
		t.Fatalf("sessions: %+v %v", l, err)
	}
	err := c.RevokeSession(ctx, "s2")
	dmu.Lock()
	defer dmu.Unlock()
	if err != nil || len(deleted) != 1 || deleted[0] != "s2" {
		t.Fatalf("revoke: %v %v", err, deleted)
	}
	if sh, err := c.SSH(ctx); err != nil || !sh.Running || sh.HostKey != "SHA256:x" || len(sh.Keys) != 1 {
		t.Fatalf("ssh: %+v %v", sh, err)
	}
	if p, err := c.Procs(ctx); err != nil || p.Cores != 4 || len(p.Processes) != 1 || p.Processes[0].UpS != 6600 {
		t.Fatalf("procs: %+v %v", p, err)
	}
}

// NewClient refuses what is not an http clock address.
func TestNewClientAddress(t *testing.T) {
	for _, bad := range []string{"", "192.0.2.10", "ftp://192.0.2.10", "http://", "clock"} {
		if _, err := NewClient(bad, "ua", nil); err == nil {
			t.Errorf("%q accepted", bad)
		}
	}
	c, err := NewClient("http://192.0.2.10:8080/setup/", "ua", nil)
	if err != nil || c.Host() != "192.0.2.10:8080" {
		t.Fatalf("%v %v", c, err)
	}
}

// The session file: 0600 in a 0700 directory, per clock, cleared on demand.
func TestFileStore(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "clocktui")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	f := &FileStore{dir: dir}
	if _, err := f.Load("192.0.2.10:18080"); !errors.Is(err, ErrNoSession) {
		t.Fatalf("no session yet: %v", err)
	}
	if err := f.Save("192.0.2.10:18080", "tok1"); err != nil {
		t.Fatal(err)
	}
	if err := f.Save("192.0.2.11", "tok2"); err != nil {
		t.Fatal(err)
	}
	if got, err := f.Load("192.0.2.10:18080"); err != nil || got != "tok1" {
		t.Fatalf("load: %q %v", got, err)
	}
	if got, _ := f.Load("192.0.2.11"); got != "tok2" {
		t.Fatalf("load 2: %q", got)
	}
	entries, _ := os.ReadDir(dir)
	if len(entries) != 2 {
		t.Fatalf("files: %d", len(entries))
	}
	for _, e := range entries {
		if e.Type().IsDir() || !strings.HasSuffix(e.Name(), ".session") {
			t.Errorf("entry %q", e.Name())
		}
		info, _ := e.Info()
		if perm := info.Mode().Perm(); perm != 0o600 {
			t.Errorf("%s is %o, must be 0600", e.Name(), perm)
		}
	}
	if st, err := os.Stat(dir); err != nil || st.Mode().Perm() != 0o700 {
		t.Errorf("dir mode %v %v", st.Mode().Perm(), err)
	}
	// a strange host cannot escape the directory
	if err := f.Save("../../etc/passwd", "x"); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "..", "..", "passwd")); err == nil {
		t.Fatal("a host with slashes wrote outside the directory")
	}
	if err := f.Clear("192.0.2.10:18080"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.Load("192.0.2.10:18080"); !errors.Is(err, ErrNoSession) {
		t.Fatalf("cleared: %v", err)
	}
}
