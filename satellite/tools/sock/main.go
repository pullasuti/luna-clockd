// sock: clockd's web API over its local socket (/tmp/clockd-tui.sock), for
// scripts on a device whose image has neither curl nor socat (the Echo Dot
// 2's busybox nc cannot do Unix sockets). A request on that socket from root
// counts as logged in, so a root shell can drive the API:
//
//	sock GET /api/status                             the body on stdout
//	sock POST /api/action/alarm_preview
//	sock GET '/api/capture?seconds=8' > /run/halo/cap.wav
//
// The status line goes to stderr; the exit status is 1 for an HTTP error. A
// helper build for the Dot (like actl); the clock has curl.
package main

import (
	"context"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"strings"

	"lenovo-satellite/internal/web"
)

func main() {
	path := flag.String("socket", web.LocalSocket, "the local socket")
	flag.Parse()
	args := flag.Args()
	if len(args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: sock [-socket path] METHOD PATH [body]")
		os.Exit(2)
	}
	var body io.Reader
	if len(args) > 2 {
		body = strings.NewReader(args[2])
	}
	client := &http.Client{Transport: &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", *path)
		},
	}}
	req, err := http.NewRequest(args[0], "http://clockd"+args[1], body)
	if err != nil {
		die(err)
	}
	resp, err := client.Do(req)
	if err != nil {
		die(err)
	}
	defer resp.Body.Close()
	fmt.Fprintln(os.Stderr, resp.Status)
	if _, err := io.Copy(os.Stdout, resp.Body); err != nil {
		die(err)
	}
	if resp.StatusCode >= 400 {
		os.Exit(1)
	}
}

func die(err error) {
	fmt.Fprintln(os.Stderr, "sock:", err)
	os.Exit(1)
}
