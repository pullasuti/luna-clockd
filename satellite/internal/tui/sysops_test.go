package tui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// The USB socket and SSH changes: what the keys and buttons ask for, and
// what the client sends for it.
func TestSystemOps(t *testing.T) {
	m := sysFixture()
	m.Sys.Page, m.Sys.In = sysUSB, true
	m.Sys.USB = &USB{Mode: "adb"}
	if b := m.sysButtons(); len(b) != 1 || b[0].label != "Switch the socket to USB drive" {
		t.Fatalf("USB in adb mode: %+v", b)
	}
	m.Key(Event{Kind: KeyEnter}) // the button
	if m.Dlg == nil || m.Act != actNone {
		t.Fatal("switching the socket asks first")
	}
	m.Key(Event{Kind: KeyRune, R: 'y'})
	if m.Act != actSysOp || m.ActName != "usb:host" {
		t.Fatalf("y switches to host: %d %q", m.Act, m.ActName)
	}
	m.Sys.USB = &USB{Mode: "host", Mounted: true}
	if b := m.sysButtons(); b[0].label != "Switch the socket back to adb" {
		t.Fatalf("USB in host mode: %+v", b)
	}

	m.Act = actNone
	m.Sys.Page, m.Sys.Sel = sysSSH, 0
	m.Sys.SSH = &SSHInfo{Available: true, Enabled: true, Max: 8}
	m.Sys.SSH.Keys = append(m.Sys.SSH.Keys, struct {
		Type        string `json:"type"`
		Fingerprint string `json:"fingerprint"`
		Comment     string `json:"comment"`
	}{"ed25519", "SHA256:abc", "timo@pc"})
	m.Key(Event{Kind: KeyEnter}) // the key row
	pick(t, m, "Remove this key")
	m.Key(Event{Kind: KeyRune, R: 'y'})
	if m.Act != actSysOp || m.ActName != "ssh:remove:SHA256:abc" {
		t.Fatalf("remove: %d %q", m.Act, m.ActName)
	}
	m.Act = actNone
	m.Key(Event{Kind: KeyRune, R: 'a'})
	for _, r := range "ssh-ed25519 AAAA timo@pc" {
		m.Key(Event{Kind: KeyRune, R: r})
	}
	m.Key(Event{Kind: KeyEnter})
	if m.Act != actSysOp || m.ActName != "ssh:add" || m.Sys.NewKey != "ssh-ed25519 AAAA timo@pc" {
		t.Fatalf("add: %d %q %q", m.Act, m.ActName, m.Sys.NewKey)
	}
	m.Act = actNone
	m.Key(Event{Kind: KeyRune, R: 'o'})
	if m.ActName != "ssh:off" {
		t.Fatalf("o turns it off: %q", m.ActName)
	}

	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		json.NewDecoder(r.Body).Decode(&b)
		j, _ := json.Marshal(b)
		got = append(got, r.Method+" "+r.URL.Path+" "+string(j))
		switch r.URL.Path {
		case "/api/usb/mode":
			w.Write([]byte(`{"mode":"host","mounted":true,"attached":["SanDisk"]}`))
		case "/api/ssh":
			w.Write([]byte(`{"available":true,"enabled":false,"keys":[]}`))
		}
	}))
	defer srv.Close()
	c, _ := NewClient(srv.URL, "clocktui/test", nil)
	ctx := context.Background()
	if u, err := c.USBMode(ctx, true); err != nil || u.Mode != "host" || len(u.Attached) != 1 {
		t.Fatalf("usb: %+v %v", u, err)
	}
	if s, err := c.SSHOp(ctx, map[string]any{"enabled": false}); err != nil || s.Enabled {
		t.Fatalf("ssh: %+v %v", s, err)
	}
	c.SSHOp(ctx, map[string]any{"remove": "SHA256:abc"})
	want := []string{`POST /api/usb/mode {"host":true}`, `POST /api/ssh {"enabled":false}`, `POST /api/ssh {"remove":"SHA256:abc"}`}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Fatalf("sent:\n%s", strings.Join(got, "\n"))
	}
}
