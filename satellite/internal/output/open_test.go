package output

import (
	"io"
	"log/slog"
	"testing"
)

// Open tells what the session set: nothing before the first session, the
// stream while a session holds the device, nothing after it.
func TestOpen(t *testing.T) {
	o := New(slog.New(slog.NewTextHandler(io.Discard, nil)))
	if o.Open() {
		t.Fatal("open before any session")
	}
	o.open.Store(true)
	if !o.Open() {
		t.Fatal("closed while a session holds the device")
	}
	o.open.Store(false)
	if o.Open() {
		t.Fatal("open after the session ended")
	}
	var none *Output
	if none.Open() {
		t.Fatal("a nil Output is never open")
	}
}
