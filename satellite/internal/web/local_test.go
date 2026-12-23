package web

import (
	"context"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// The local socket: root at the other end is logged in, anyone else meets
// the normal login; nothing over TCP is local, whatever its address.
func TestLocalSession(t *testing.T) {
	_, h, _ := newTestAuth(t)
	local := func(r *http.Request) { *r = *r.WithContext(context.WithValue(r.Context(), localKey{}, true)) }
	if w := do(h, "GET", "/api/secret", local); w.Code != 200 {
		t.Fatalf("root on the socket: %d", w.Code)
	}
	if w := do(h, "GET", "/api/auth/me", local); w.Code != 200 || !strings.Contains(w.Body.String(), "root shell") {
		t.Fatalf("me: %d %s", w.Code, w.Body)
	}
	loop := func(r *http.Request) { r.RemoteAddr = "127.0.0.1:5555" } // an adb forward or ssh tunnel
	if w := do(h, "GET", "/api/secret", loop); w.Code != 401 {
		t.Fatalf("127.0.0.1 over TCP is not local: %d", w.Code)
	}
	if w := do(h, "GET", "/api/auth/sessions", local); w.Code != 200 || strings.Contains(w.Body.String(), "root shell") {
		t.Fatalf("the local session is not stored or listed: %s", w.Body)
	}
}

// TestListenPrivate: the socket is root-only (0600) from the moment its name
// exists, and nothing is left beside it.
func TestListenPrivate(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "clockd-tui.sock")
	ln, err := listenPrivate(path)
	if err != nil {
		t.Skip("no unix sockets:", err)
	}
	defer ln.Close()
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	if fi.Mode()&fs.ModeSocket == 0 || fi.Mode().Perm() != 0o600 {
		t.Fatalf("%s: %v, want a socket 0600", path, fi.Mode())
	}
	if entries, _ := os.ReadDir(dir); len(entries) != 1 {
		t.Fatalf("beside the socket: %d entries, want 1", len(entries))
	}
	// a second listener on the same name is refused, not silently replaced
	if _, err := listenPrivate(path); err == nil {
		t.Fatal("a second socket took the name")
	}
}

// Over a real socket: the kernel's answer decides (this test's user is
// not root unless the tests run as root).
func TestLocalSocketPeer(t *testing.T) {
	path := filepath.Join(t.TempDir(), "s.sock")
	a := &Auth{Path: filepath.Join(t.TempDir(), "sessions.json")}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/secret", func(w http.ResponseWriter, r *http.Request) { w.Write([]byte("ok")) })
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Skip("no unix sockets:", err)
	}
	srv := &http.Server{Handler: a.Wrap(mux), ConnContext: func(ctx context.Context, c net.Conn) context.Context {
		if uc, ok := c.(*net.UnixConn); ok && peerIsRoot(uc) {
			return context.WithValue(ctx, localKey{}, true)
		}
		return ctx
	}}
	go srv.Serve(ln)
	defer srv.Close()
	cl := &http.Client{Timeout: 3 * time.Second, Transport: &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", path)
	}}}
	resp, err := cl.Get("http://localhost/api/secret")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	want := 401
	if os.Geteuid() == 0 {
		want = 200
	}
	if resp.StatusCode != want {
		t.Fatalf("uid %d on the socket: %d, want %d", os.Geteuid(), resp.StatusCode, want)
	}
}
