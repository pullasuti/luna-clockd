package main

import (
	"bytes"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

// statusServer is a clockd stand-in on a Unix socket: /api/status and
// /api/config as the real ones answer (JSON), recording what was asked.
type statusServer struct {
	mu  sync.Mutex
	got []string
}

func newStatusServer(t *testing.T, status, config string) (*statusServer, string) {
	t.Helper()
	s := &statusServer{}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		s.asked(r)
		w.Write([]byte(status))
	})
	mux.HandleFunc("GET /api/config", func(w http.ResponseWriter, r *http.Request) {
		s.asked(r)
		w.Write([]byte(config))
	})
	mux.HandleFunc("/", func(w http.ResponseWriter, r *http.Request) { // anything else: as clockd's mux
		s.asked(r)
		http.Error(w, "not found", http.StatusNotFound)
	})
	path := filepath.Join(t.TempDir(), "clockd-tui.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Skip("no unix sockets:", err)
	}
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	t.Cleanup(func() { srv.Close() })
	return s, path
}

func (s *statusServer) asked(r *http.Request) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.got = append(s.got, r.Method+" "+r.URL.RequestURI()+" host="+r.Host)
}

func (s *statusServer) requests() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]string(nil), s.got...)
}

// statusStderr runs f with os.Stderr captured: its exit code and the text.
func statusStderr(f func() int) (int, string) {
	saved := os.Stderr
	r, w, _ := os.Pipe()
	os.Stderr = w
	code := f()
	w.Close()
	os.Stderr = saved
	var stderr bytes.Buffer
	io.Copy(&stderr, r)
	return code, stderr.String()
}

func TestStatusCmd(t *testing.T) {
	s, path := newStatusServer(t, `{"esphome_name":"halo-5e6f","up":12}`, `{"volume":0.5}`)
	var out bytes.Buffer
	if code := statusCmd(nil, path, &out); code != 0 {
		t.Fatalf("no args: code %d, want 0", code)
	}
	// the body as it came, and a newline after it
	if want := `{"esphome_name":"halo-5e6f","up":12}` + "\n"; out.String() != want {
		t.Fatalf("/api/status printed %q, want %q", out.String(), want)
	}
	out.Reset()
	if code := statusCmd([]string{"-config"}, path, &out); code != 0 {
		t.Fatalf("-config: code %d, want 0", code)
	}
	wantCfg := `{"volume":0.5}` + "\n"
	if out.String() != wantCfg {
		t.Fatalf("/api/config printed %q, want %q", out.String(), wantCfg)
	}
	out.Reset()
	if code := statusCmd([]string{"-config=true"}, path, &out); code != 0 || out.String() != wantCfg {
		t.Fatalf("-config=true: code %d, %q", code, out.String())
	}
	out.Reset()
	if code := statusCmd([]string{"-config=false"}, path, &out); code != 0 || !strings.Contains(out.String(), "halo-5e6f") {
		t.Fatalf("-config=false: code %d, %q", code, out.String())
	}
	// one GET each, to the path, with a Host the server's check lets through
	want := []string{"GET /api/status host=localhost", "GET /api/config host=localhost", "GET /api/config host=localhost", "GET /api/status host=localhost"}
	if got := s.requests(); strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("asked %q, want %q", got, want)
	}
}

func TestStatusCmdUsage(t *testing.T) {
	_, path := newStatusServer(t, `{}`, `{}`)
	var out bytes.Buffer
	for _, args := range [][]string{{"-nope"}, {"extra"}, {"-config", "x"}, {"status"}} {
		code, _ := statusStderr(func() int { return statusCmd(args, path, &out) })
		if code != 2 || out.Len() != 0 {
			t.Fatalf("%q: code %d, stdout %q; want 2 and nothing", args, code, out.String())
		}
	}
}

func TestStatusCmdNoClockd(t *testing.T) {
	var out bytes.Buffer
	missing := filepath.Join(t.TempDir(), "clockd-tui.sock")
	code, stderr := statusStderr(func() int { return statusCmd(nil, missing, &out) })
	if code != 1 || out.Len() != 0 {
		t.Fatalf("nothing on the socket: code %d, stdout %q; want 1 and nothing", code, out.String())
	}
	if !strings.Contains(stderr, missing) || !strings.HasPrefix(stderr, "clockd -status: ") {
		t.Fatalf("stderr %q, want the reason from clockd -status naming %s", stderr, missing)
	}
	// a file in the way that is not a socket: refused too, with the reason
	inTheWay := filepath.Join(t.TempDir(), "clockd-tui.sock")
	os.WriteFile(inTheWay, []byte("x"), 0o600)
	code, stderr = statusStderr(func() int { return statusCmd(nil, inTheWay, &out) })
	if code != 1 || !strings.Contains(stderr, inTheWay) {
		t.Fatalf("a file in the way: code %d, stderr %q", code, stderr)
	}
	// the socket of an earlier run, nothing listening: said so
	left := filepath.Join(t.TempDir(), "clockd-tui.sock")
	ln, err := net.Listen("unix", left)
	if err != nil {
		t.Skip("no unix sockets:", err)
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false) // as after a clockd that was killed
	ln.Close()
	code, stderr = statusStderr(func() int { return statusCmd(nil, left, &out) })
	if code != 1 || !strings.Contains(stderr, "no clockd listening on "+left) {
		t.Fatalf("a leftover socket: code %d, stderr %q", code, stderr)
	}
}

func TestStatusCmdRefused(t *testing.T) {
	// the server says no (a login rule, an error): the status and its reason, exit 1
	mux := http.NewServeMux()
	mux.HandleFunc("GET /api/status", func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
		w.Write([]byte(`{"error":"login required"}`))
	})
	path := filepath.Join(t.TempDir(), "s.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Skip("no unix sockets:", err)
	}
	srv := &http.Server{Handler: mux}
	go srv.Serve(ln)
	defer srv.Close()
	var out bytes.Buffer
	code, stderr := statusStderr(func() int { return statusCmd(nil, path, &out) })
	if code != 1 || out.Len() != 0 {
		t.Fatalf("401: code %d, stdout %q; want 1 and nothing", code, out.String())
	}
	for _, want := range []string{"/api/status", "401", "login required"} {
		if !strings.Contains(stderr, want) {
			t.Errorf("stderr %q lacks %q", stderr, want)
		}
	}
}

func TestStatusCmdBodyUntouched(t *testing.T) {
	// what the server sent is what is printed: no re-encoding, no re-ordering,
	// no second newline
	body := " \n{\"b\":1,\"a\":[1,2]}\n\n"
	_, path := newStatusServer(t, body, "{}")
	var out bytes.Buffer
	if code := statusCmd(nil, path, &out); code != 0 {
		t.Fatalf("code %d", code)
	}
	if out.String() != body {
		t.Fatalf("printed %q, want the body as it came: %q", out.String(), body)
	}
}
