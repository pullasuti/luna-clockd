package tui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"
)

// An open Processes page is read again on every poll (it loaded once).
func TestProcessesRefresh(t *testing.T) {
	var procs atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/api/procs" {
			procs.Add(1)
		}
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c, _ := NewClient(srv.URL, "clocktui/test", nil)
	m := sysFixture()
	m.Sys.Page, m.Sys.In, m.Sys.Loaded = sysProcs, true, true
	a := &App{Model: m, ch: make(chan result, 64), client: c}
	for i := 0; i < 2; i++ {
		a.poll(context.Background())
		deadline := time.After(3 * time.Second)
	wait:
		for {
			select {
			case r := <-a.ch:
				if r.kind == rPollDone {
					break wait
				}
			case <-deadline:
				t.Fatal("the poll never ended")
			}
		}
	}
	if n := procs.Load(); n != 2 {
		t.Fatalf("/api/procs read %d times in 2 polls", n)
	}
	m.View = ViewDash
	a.poll(context.Background())
	for r := range a.ch {
		if r.kind == rPollDone {
			break
		}
	}
	if procs.Load() != 2 {
		t.Fatal("read with the page closed")
	}
}
