package web

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// The local socket: the same web API on a Unix socket in RAM, for
// `clockd -tui` run in a shell on the clock. A request on it counts as
// logged in when the kernel says the program at the other end runs as root
// (SO_PEERCRED): whoever has a root shell on the clock controls it anyway,
// so a button press would only be in the way. Anyone else on the socket
// (a vendor daemon's user) gets the normal login rules. The TCP side is
// unchanged: nothing from the network is ever "local", whatever its
// address (adb forward and ssh tunnels arrive over TCP from 127.0.0.1).

// LocalSocket is where `clockd -tui` finds the running clockd.
const LocalSocket = "/tmp/clockd-tui.sock"

type localKey struct{}

// isLocal: the request came over the local socket from root.
func isLocal(r *http.Request) bool {
	v, _ := r.Context().Value(localKey{}).(bool)
	return v
}

// localSession stands for a root shell's TUI (not stored, not listed).
func localSession() *Session {
	return &Session{ID: "local", Label: "clocktui on the clock (root shell)", IP: "local", Method: "local"}
}

// listenPrivate makes the socket root-only before anyone can reach it: it is
// bound in a fresh 0700 directory, set to 0600 there and only then renamed
// to path (a Listen straight at path is open to all for the moment before a
// chmod; the peer check would still decide, but the socket shouldn't be).
func listenPrivate(path string) (net.Listener, error) {
	if _, err := os.Lstat(path); err == nil {
		return nil, fmt.Errorf("%s: in the way (not a socket of an earlier run)", path)
	}
	dir, err := os.MkdirTemp(filepath.Dir(path), ".clockd-sock-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	tmp := filepath.Join(dir, "s")
	ln, err := net.Listen("unix", tmp)
	if err != nil {
		return nil, err
	}
	ln.(*net.UnixListener).SetUnlinkOnClose(false) // the name moves below
	if err := os.Chmod(tmp, 0o600); err != nil {
		ln.Close()
		return nil, err
	}
	if err := os.Rename(tmp, path); err != nil {
		ln.Close()
		return nil, err
	}
	return ln, nil
}

// RunLocal serves the API on path until the listener fails.
func (s *Server) RunLocal(path string) error {
	if fi, err := os.Lstat(path); err == nil && fi.Mode()&fs.ModeSocket != 0 {
		os.Remove(path) // left by an earlier run
	}
	ln, err := listenPrivate(path)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: s.Handler(), ReadHeaderTimeout: 10 * time.Second, IdleTimeout: 2 * time.Minute,
		ConnContext: func(ctx context.Context, c net.Conn) context.Context {
			if uc, ok := c.(*net.UnixConn); ok && peerIsRoot(uc) {
				return context.WithValue(ctx, localKey{}, true)
			}
			return ctx
		}}
	s.Log.Info("web UI on the local socket", "path", path)
	err = srv.Serve(ln)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}
