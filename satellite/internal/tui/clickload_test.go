package tui

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"
)

// A click on a tab loads the view like its number key does (a click once
// left the Player and System pages on "Loading..." until some key).
func TestClickTabLoads(t *testing.T) {
	var mu sync.Mutex
	var paths []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths = append(paths, r.URL.Path)
		mu.Unlock()
		w.Write([]byte(`{}`))
	}))
	defer srv.Close()
	c, _ := NewClient(srv.URL, "clocktui/test", nil)
	m := fixture()
	a := &App{Model: m, ch: make(chan result, 32), client: c, w: 110, h: 30}
	x := 0 // the Player tab's cell, as Click counts them
	for i, name := range tabNames {
		label := " " + string(rune('1'+i)) + " " + name + " "
		if i == m.tabOfView() {
			label = "[" + strings.Trim(label, " ") + "]"
		}
		if i == 3 {
			break
		}
		x += runeLen(label)
	}
	a.event(context.Background(), Event{Kind: EventMouse, X: x + 2, Y: 1, Button: 0})
	if m.View != ViewPlayer {
		t.Fatalf("the click opened %v", m.View)
	}
	select {
	case <-a.ch:
	case <-time.After(3 * time.Second):
		t.Fatal("no load after the click")
	}
	mu.Lock()
	defer mu.Unlock()
	if !strings.Contains(strings.Join(paths, " "), "/api/radio") {
		t.Fatalf("asked for %v", paths)
	}
}
