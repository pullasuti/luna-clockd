package wifi

import (
	"os"
	"strings"
	"testing"
	"time"

	"lenovo-satellite/internal/board"
)

// The Smart Clock with Alexa dials its own wpa_supplicant's control socket:
// the stock's on /var/run/wpa_supplicant, not the Essential's Android socket
// (which clockd would otherwise poll forever) and not the Dots'. The other
// boards keep theirs.
func TestSocketOnIris(t *testing.T) {
	for _, c := range []struct {
		kind board.Kind
		want string
	}{
		{board.Iris, IrisCtrlSocket},
		{board.Luna, CtrlSocket},
		{board.Kind(9), CtrlSocket},
		{board.Biscuit, DotCtrlSocket},
		{board.Donut, DotCtrlSocket},
	} {
		if got := socket(c.kind); got != c.want {
			t.Errorf("%v: socket %q, want %q", c.kind, got, c.want)
		}
	}
	if IrisCtrlSocket == CtrlSocket || IrisCtrlSocket == DotCtrlSocket {
		t.Error("the Smart Clock with Alexa's socket is another board's")
	}

	if _, err := os.Stat(IrisCtrlSocket); err == nil {
		t.Skipf("%s exists here: a supplicant would answer", IrisCtrlSocket)
	}
	old := current
	current = func() board.Kind { return board.Iris }
	_, err := (&Ctrl{Timeout: 200 * time.Millisecond}).Request("PING")
	current = old
	if err == nil || !strings.Contains(err.Error(), IrisCtrlSocket) {
		t.Errorf("the Smart Clock with Alexa: %v, want the dial error naming %s", err, IrisCtrlSocket)
	}
}
