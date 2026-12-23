package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"net"
	"net/http"
	"os"
	"strings"
	"syscall"
	"time"
)

// clockd -status [-config]: what the clockd running on this device says, as
// JSON, and exit: GET /api/status (or /api/config with -config) over its
// local socket (web.LocalSocket, which main passes). For a root shell on the
// Echo Dot 2, which has no clockd -tui (no display), and for the soak:
//
//	/data/halo/clockd -status          # the Status page's data
//	/data/halo/clockd -status -config  # the settings
//
// Read-only: one GET, nothing else. No login: the socket is root-only (0600,
// web/local.go) and root on it counts as logged in, the same trust as
// clockd -tui on the clock. No network: nothing is listened on, and the only
// dial is to the socket.

// statusCmd runs `clockd -status` with args against the clockd on socket (a
// Unix socket) and writes the answer to out. 0: printed; 1: no answer, the
// reason on stderr; 2: an unknown flag.
func statusCmd(args []string, socket string, out io.Writer) int {
	fs := flag.NewFlagSet("clockd -status", flag.ContinueOnError)
	config := fs.Bool("config", false, "print /api/config (the settings) instead of /api/status")
	get := fs.String("get", "", "print this read-only API path instead (e.g. /api/mic)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 0 {
		fmt.Fprintf(os.Stderr, "clockd -status: flags only, not %q\n", fs.Arg(0))
		return 2
	}
	path := "/api/status"
	if *config {
		path = "/api/config"
	}
	if *get != "" {
		if !strings.HasPrefix(*get, "/api/") {
			fmt.Fprintf(os.Stderr, "clockd -status: -get takes an /api/ path, not %q\n", *get)
			return 2
		}
		path = *get
	}
	body, err := getStatus(socket, path)
	if err != nil {
		fmt.Fprintln(os.Stderr, "clockd -status:", err)
		return 1
	}
	out.Write(body)
	if len(body) == 0 || body[len(body)-1] != '\n' {
		io.WriteString(out, "\n")
	}
	return 0
}

// getStatus is one GET of path on the clockd listening on socket: the body
// of a 200, else an error with the status and what the server said.
func getStatus(socket, path string) ([]byte, error) {
	tr := &http.Transport{DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
		var d net.Dialer
		return d.DialContext(ctx, "unix", socket)
	}}
	defer tr.CloseIdleConnections()
	client := &http.Client{Timeout: 5 * time.Second, Transport: tr}
	resp, err := client.Get("http://localhost" + path) // Host "localhost": the server's Host check lets it through
	if err != nil {
		switch {
		case errors.Is(err, fs.ErrNotExist):
			return nil, fmt.Errorf("no clockd on %s (not running here, or without the web UI)", socket)
		case errors.Is(err, syscall.ECONNREFUSED):
			return nil, fmt.Errorf("no clockd listening on %s (not running; the socket is an earlier run's)", socket)
		}
		return nil, err
	}
	defer resp.Body.Close()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 8<<20))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		msg := strings.TrimSpace(string(body))
		if len(msg) > 200 {
			msg = msg[:200] + "..."
		}
		return nil, fmt.Errorf("%s: %s: %s", path, resp.Status, msg)
	}
	return body, nil
}
