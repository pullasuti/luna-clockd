package web

import (
	"context"
	"io"
	"io/fs"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// dotDevice is the Echo Dot 2 as clockd names it (cmd/clockd names.go).
var dotDevice = Device{Product: "Echo Dot", Model: "Echo Dot 2", Vendor: "Amazon", Noun: "speaker", Speaker: "Speaker",
	Hotspot: "EchoDot", Board: "halo"}

// The pages carry their device's words from the first byte: no placeholder is
// left on either board, the Dot's page says nothing of Lenovo (the title and
// the header, shown before any status, included) and the clock's page is what
// it always said.
func TestDevicePages(t *testing.T) {
	for _, name := range []string{"index.html", "setup.html"} {
		raw, err := fs.ReadFile(uiFiles, "ui/"+name)
		if err != nil {
			t.Fatal(err)
		}
		clock, dot := shown(string(Device{}.page(raw)), "luna"), shown(string(dotDevice.page(raw)), "halo")
		for _, p := range []string{clock, dot} {
			if m := regexp.MustCompile(`\[\[[A-Za-z]+\]\]`).FindString(p); m != "" {
				t.Errorf("%s: a placeholder is left: %q", name, m)
			}
		}
		for _, s := range []string{"Lenovo", "Google", "LenovoClock", "This clock runs"} {
			if strings.Contains(dot, s) {
				n := strings.Count(dot, s)
				t.Errorf("%s on the Dot still says %q (%d times)", name, s, n)
			}
		}
		if !strings.Contains(dot, `<html lang="en" data-board="halo">`) || !strings.Contains(clock, `<html lang="en" data-board="luna">`) {
			t.Errorf("%s: the board is not on the html element", name)
		}
		switch name {
		case "index.html":
			for _, s := range []string{"<title>Lenovo Smart Clock</title>", `<h1 id="h-name">Lenovo Smart Clock</h1>`, "This clock runs",
				"This is the settings page of your Lenovo Smart Clock.", "Not affiliated with Lenovo or Google.",
				"clockd turns the Lenovo Smart Clock Essential into", "Lenovo Smart Clock · ", "LenovoClock-…", "The same code shows on the clock.",
				"A 4-digit code appears here and on the clock. Approve", "At the clock? Check that it shows the same code", "hold the action button</b> (▶, on top) for a second"} {
				if !strings.Contains(clock, s) {
					t.Errorf("the clock's page lost %q", s)
				}
			}
			for _, s := range []string{"<title>Echo Dot</title>", `<h1 id="h-name">Echo Dot</h1>`, "This speaker runs", "No Amazon cloud.",
				"This is the settings page of your Echo Dot.", "Not affiliated with Amazon.", "clockd turns the Echo Dot 2 into", "Echo Dot · ",
				"EchoDot-…", "The speaker has no display, so nothing shows the code.", "A 4-digit code appears here. Approve",
				"hold its button only for a request this browser made", "hold the action button</b> (on top) for a second"} {
				if !strings.Contains(dot, s) {
					t.Errorf("the Dot's page lacks %q", s)
				}
			}
		case "setup.html":
			for _, s := range []string{"<title>Clock setup</title>", "Set up the clock</h1>", "Choose the Wi-Fi network the clock should join.",
				"Confirm at the clock</b>", "Hold the action button (▶, on top of the clock) for a second. The clock's face shows this code:",
				"if your phone drops off, the clock's face shows the result."} {
				if !strings.Contains(clock, s) {
					t.Errorf("the clock's setup page lost %q", s)
				}
			}
			for _, s := range []string{"<title>Speaker setup</title>", "Set up the speaker</h1>", "Choose the Wi-Fi network the speaker should join.",
				"Confirm at the speaker</b>", "Hold the action button on top of the speaker for a second. The speaker has no display, so nothing shows this code there:",
				"the speaker has no display to show the result."} {
				if !strings.Contains(dot, s) {
					t.Errorf("the Dot's setup page lacks %q", s)
				}
			}
		}
	}
}

// The action button of the Smart Clock with Alexa has a circle, the
// Essential's a play triangle: each page names its own.
func TestActionButtonSymbol(t *testing.T) {
	for name, want := range map[string][2]string{
		"index.html": {"hold the action button</b> (%s, on top) for a second", "the third one, with the %s."},
		"setup.html": {"Hold the action button (%s, on top of the clock) for a second."},
	} {
		raw, err := fs.ReadFile(uiFiles, "ui/"+name)
		if err != nil {
			t.Fatal(err)
		}
		for board, sym := range map[string][2]string{"luna": {"▶", "play triangle"}, "iris": {"○", "circle"}} {
			page := shown(string(Device{Board: board}.page(raw)), board)
			for i, w := range want {
				if w = strings.Replace(w, "%s", sym[i], 1); !strings.Contains(page, w) {
					t.Errorf("%s on %s lacks %q", name, board, w)
				}
			}
		}
	}
}

// A Device with gaps gets the clock's words for what it leaves open.
func TestDeviceGapsAreTheClock(t *testing.T) {
	const in = "[[noun]]|[[board]]|[[Noun]]|[[speaker]]|[[hotspot]]|[[vendor]]|[[model]]|[[product]]"
	const clock = "clock|luna|Clock|Clock speaker|LenovoClock|Lenovo or Google|Lenovo Smart Clock Essential|Lenovo Smart Clock"
	if got := string(Device{}.page([]byte(in))); got != clock {
		t.Errorf("zero Device: %q", got)
	}
	if got := string(Device{Board: "halo"}.page([]byte(in))); got != "clock|halo|Clock|Clock speaker|LenovoClock|Lenovo or Google|Lenovo Smart Clock Essential|Lenovo Smart Clock" {
		t.Errorf("board only: %q", got)
	}
	if got := string(Device{Noun: "speaker"}.page([]byte("[[noun]] [[Noun]]s"))); got != "speaker Speakers" {
		t.Errorf("noun only: %q", got)
	}
}

// The server hands out the pages with the device's words, on the home network
// and on the setup network, and names the device in the setup page's error.
func TestServerPagesPerDevice(t *testing.T) {
	for _, d := range []Device{{}, dotDevice} {
		s := &Server{Auth: &Auth{Path: filepath.Join(t.TempDir(), "sessions.json")}, Setup: &fakeSetup{active: true},
			SetupConfirm: &SetupConfirm{}, Log: slog.New(slog.NewTextHandler(io.Discard, nil)), Device: d}
		h := s.Handler()
		get := func(local, path string) *httptest.ResponseRecorder {
			r := httptest.NewRequest("GET", "http://"+local+path, nil)
			r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.ParseIP(local), Port: 80}))
			w := httptest.NewRecorder()
			h.ServeHTTP(w, r)
			return w
		}
		want, other := "Lenovo Smart Clock", "Echo Dot"
		if d.Board == "halo" {
			want, other = other, want
		}
		if w := get("10.0.0.5", "/"); w.Code != 200 || !strings.HasPrefix(w.Body.String(), "<!doctype html>\n<html lang=\"en\" data-board=\""+d.board()+"\">") ||
			!strings.Contains(w.Body.String(), "<title>"+want+"</title>") || regexp.MustCompile(`\[\[[A-Za-z]+\]\]`).MatchString(w.Body.String()) {
			t.Errorf("%s: index: %d %q", d.board(), w.Code, w.Body.String()[:min(w.Body.Len(), 90)])
		}
		if w := get("10.0.0.5", "/setup.html"); w.Code != 200 || !strings.Contains(w.Body.String(), "Set up the "+d.noun()+"</h1>") || regexp.MustCompile(`\[\[[A-Za-z]+\]\]`).MatchString(w.Body.String()) {
			t.Errorf("%s: setup.html: %d", d.board(), w.Code)
		}
		w := get(SetupIP, "/")
		if w.Code != 200 || !strings.Contains(w.Body.String(), "Set up the "+d.noun()+"</h1>") || strings.Contains(w.Body.String(), "Set up the "+other) {
			t.Errorf("%s: the setup network's page: %d", d.board(), w.Code)
		}
		// a scan before the button: the error names the device
		r := httptest.NewRequest("POST", "http://"+SetupIP+"/api/setup/scan", strings.NewReader("{}"))
		r.Header.Set("Origin", "http://"+SetupIP)
		r = r.WithContext(context.WithValue(r.Context(), http.LocalAddrContextKey, &net.TCPAddr{IP: net.ParseIP(SetupIP), Port: 80}))
		w = httptest.NewRecorder()
		h.ServeHTTP(w, r)
		if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), "confirm with the button on the "+d.noun()+" first") {
			t.Errorf("%s: scan before the button: %d %s", d.board(), w.Code, w.Body.String())
		}
	}
}

// shown is the page as its text reads on board: the other device's variant
// (the .only-* spans) is left out, the board's own unwrapped. The action
// button's symbol first: it stands inside those spans.
func shown(page, board string) string {
	sym, otherSym := "sym-play", "sym-circle"
	if board == "iris" {
		sym, otherSym = otherSym, sym
	}
	page = regexp.MustCompile(`<span class="`+otherSym+`">[^<]*</span>`).ReplaceAllString(page, "")
	page = regexp.MustCompile(`<span class="`+sym+`">([^<]*)</span>`).ReplaceAllString(page, "$1")
	other := "only-halo"
	if board == "halo" {
		other = "only-luna"
	}
	page = regexp.MustCompile(`<span class="`+other+`">[^<]*</span>`).ReplaceAllString(page, "")
	page = regexp.MustCompile(`<span class="only-(?:halo|luna)">([^<]*)</span>`).ReplaceAllString(page, "$1")
	return page
}

func (d Device) board() string {
	if d.Board != "" {
		return d.Board
	}
	return clockDevice.Board
}
