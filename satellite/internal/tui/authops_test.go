package tui

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// What the login and Home Assistant calls send, and what they read back.
func TestClientAuthAndHA(t *testing.T) {
	var got []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var b map[string]any
		json.NewDecoder(r.Body).Decode(&b)
		j, _ := json.Marshal(b)
		got = append(got, r.Method+" "+r.URL.RequestURI()+" "+string(j))
		switch r.URL.Path {
		case "/api/auth/methods":
			w.Write([]byte(`{"password":true,"https":false,"first":false}`))
		case "/api/auth/pending":
			w.Write([]byte(`{"pending":{"code":"4711","browser":"Firefox","ip":"192.0.2.7","age_s":12}}`))
		case "/api/ha":
			w.Write([]byte(`{"token_set":true,"configured":false}`))
		case "/api/ha/test":
			w.Write([]byte(`{"ok":false,"error":"x509","fingerprint":"AB","subject":"ha"}`))
		case "/api/esphome/key":
			w.Write([]byte(`{"key":"k3y"}`))
		default:
			w.Write([]byte(`{"ok":true}`))
		}
	}))
	defer srv.Close()
	c, _ := NewClient(srv.URL, "clocktui/test", nil)
	ctx := context.Background()
	if set, err := c.PasswordSet(ctx); err != nil || !set {
		t.Fatalf("methods: %v %v", set, err)
	}
	if p, err := c.Pending(ctx); err != nil || p.Code != "4711" || p.Age != 12 {
		t.Fatalf("pending: %+v %v", p, err)
	}
	c.AuthOp(ctx, "approve", "4711")
	c.AuthOp(ctx, "password", "longenough")
	c.AuthOp(ctx, "nopassword", "")
	if h, _ := c.HA(ctx); !h.TokenSet || h.Configured {
		t.Fatalf("ha: %+v", h)
	}
	c.HAToken(ctx, "")
	if tr, _ := c.HATest(ctx); tr.OK || tr.Fingerprint != "AB" {
		t.Fatalf("test: %+v", tr)
	}
	if k, _ := c.ESPHomeKey(ctx); k != "k3y" {
		t.Fatal("key")
	}
	all := strings.Join(got, "\n")
	for _, want := range []string{"POST /api/auth/approve?code=4711 {}", `POST /api/auth/password {"password":"longenough"}`, "DELETE /api/auth/password null", `POST /api/ha/token {"token":""}`} {
		if !strings.Contains(all, want) {
			t.Errorf("missing %q in\n%s", want, all)
		}
	}
}
