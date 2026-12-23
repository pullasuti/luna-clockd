package web

// The route inventory: every registration on the mux, and what holds for
// each one, whatever the backend: behind the login (401 without a session,
// except the open login endpoints), a method it doesn't take is 405, an
// empty body never panics or turns into a 500, and a body that is not JSON
// is 400 with a JSON error. api_test.go has each route's answer shape and
// refusals. The setup hotspot's endpoints (serveSetup) are in setup_test.go.

import (
	"encoding/json"
	"go/ast"
	"go/parser"
	"go/token"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

// route is one registration: the pattern as written on the mux, and a path
// to request (the pattern's wildcards filled in; "" = the pattern's path).
type route struct {
	pattern, path string
}

// routes is every route of the API in the order the files register them.
// TestRouteInventory compares it with the sources: a new route without a
// line here fails, so it gets its tests too.
var routes = []route{
	{"GET /", ""},
	{"GET /api/status", ""},
	{"GET /api/config", ""},
	{"POST /api/config", ""},
	{"POST /api/action/{name}", "/api/action/volume"},
	{"POST /api/play", ""},
	{"POST /api/text", ""},
	{"GET /licenses.txt", ""},
	{"GET /manifest.webmanifest", ""},
	{"GET /api/ha", ""},
	{"POST /api/ha/token", ""},
	{"POST /api/ha/test", ""},
	{"GET /api/alarms", ""},
	{"POST /api/alarms", ""},
	{"POST /api/alarms/skip", ""},
	{"POST /api/reset", ""},
	{"GET /api/ha/discover", ""},
	{"GET /api/ha/entities", "/api/ha/entities?domain=weather"},
	{"GET /api/sleep", ""},
	{"POST /api/sleep", ""},
	{"GET /api/usb", ""},
	{"POST /api/usb/mode", ""},
	{"GET /api/usb/file", "/api/usb/file?path=/a.flac"},
	{"GET /api/usb/library", ""},
	{"GET /api/usb/art", "/api/usb/art?path=/a.flac"},
	{"GET /api/usb/meta", "/api/usb/meta?path=/a.flac"},
	{"GET /api/usb/files", "/api/usb/files?path=/"},
	{"GET /api/radio", ""},
	{"POST /api/radio/{op}", "/api/radio/stop"},
	{"GET /radio/{file}", "/radio/x.wav"},
	{"POST /api/usb/play", ""},
	{"POST /api/usb/skip", ""},
	{"POST /api/usb/pause", ""},
	{"POST /api/usb/opts", ""},
	{"GET /api/clocks", ""},
	{"GET /api/wake/history", ""},
	{"GET /api/wake/models", ""},
	{"POST /api/wake/models", ""},
	{"DELETE /api/wake/models/{id}", "/api/wake/models/x"},
	{"GET /api/sounds", ""},
	{"POST /api/sounds", ""},
	{"DELETE /api/sounds/{id}", "/api/sounds/x"},
	{"POST /api/sounds/{id}/role", "/api/sounds/x/role"},
	{"POST /api/sounds/tts", ""},
	{"GET /api/sounds/tts/engines", ""},
	{"GET /api/update", ""},
	{"POST /api/update/upload", ""},
	{"POST /api/update/install", ""},
	{"POST /api/update/cancel", ""},
	{"POST /api/update/revert", ""},
	{"POST /api/update/check", ""},
	{"POST /api/update/download", ""},
	{"POST /api/update/dismiss", ""},
	{"GET /api/dlna", ""},
	{"GET /api/ssh", ""},
	{"POST /api/ssh", ""},
	{"GET /api/face", ""},
	{"GET /api/procs", ""},
	{"GET /api/capture", ""},
	{"GET /api/clip", "/api/clip?name=a"},
	{"GET /api/mic", ""},
	{"GET /api/wifi", ""},
	{"POST /api/wifi/scan", ""},
	{"POST /api/wifi/connect", ""},
	{"POST /api/wifi/switch", "/api/wifi/switch?id=1"},
	{"POST /api/wifi/forget", "/api/wifi/forget?id=1"},
	{"GET /api/esphome/key", ""},
	{"GET /api/logs", ""},
	// login (auth_test.go has the flows)
	{"POST /api/auth/request", ""},
	{"GET /api/auth/poll", "/api/auth/poll?id=x"},
	{"POST /api/auth/cancel", "/api/auth/cancel?id=x"},
	{"GET /api/auth/me", ""},
	{"POST /api/auth/logout", ""},
	{"GET /api/auth/sessions", ""},
	{"DELETE /api/auth/sessions/{id}", "/api/auth/sessions/x"},
	{"GET /api/auth/pending", ""},
	{"POST /api/auth/approve", "/api/auth/approve?code=1234"},
	{"POST /api/auth/deny", ""},
	{"GET /api/auth/methods", ""},
	{"POST /api/auth/password/login", ""},
	{"POST /api/auth/password", ""},
	{"DELETE /api/auth/password", ""},
}

func (r route) method() string { m, _, _ := strings.Cut(r.pattern, " "); return m }

// requestPath is the path to request: the probe, else the pattern's.
func (r route) requestPath() string {
	if r.path != "" {
		return r.path
	}
	m, _, _ := strings.Cut(r.pattern, " ")
	return r.pattern[len(m)+1:]
}

// registeredRoutes lists the patterns the package's sources register on a
// mux: every mux.HandleFunc and mux.Handle call's first argument.
func registeredRoutes(t *testing.T) []string {
	t.Helper()
	files, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	var out []string
	for _, f := range files {
		if strings.HasSuffix(f, "_test.go") {
			continue
		}
		fset := token.NewFileSet()
		af, err := parser.ParseFile(fset, f, nil, 0)
		if err != nil {
			t.Fatal(err)
		}
		ast.Inspect(af, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) == 0 {
				return true
			}
			sel, ok := call.Fun.(*ast.SelectorExpr)
			if !ok || (sel.Sel.Name != "HandleFunc" && sel.Sel.Name != "Handle") {
				return true
			}
			if id, ok := sel.X.(*ast.Ident); !ok || id.Name != "mux" {
				return true
			}
			lit, ok := call.Args[0].(*ast.BasicLit)
			if !ok || lit.Kind != token.STRING {
				t.Errorf("%s: %s call whose pattern is not a string literal", f, sel.Sel.Name)
				return true
			}
			s, err := strconv.Unquote(lit.Value)
			if err != nil {
				t.Errorf("%s: %v", f, err)
				return true
			}
			out = append(out, s)
			return true
		})
	}
	return out
}

// The table is the mux: nothing registered without a line, no line without
// a registration, and every probe path is the route's own path.
func TestRouteInventory(t *testing.T) {
	reg := map[string]bool{}
	for _, p := range registeredRoutes(t) {
		if reg[p] {
			t.Errorf("pattern %q registered twice", p)
		}
		reg[p] = true
	}
	seen := map[string]bool{}
	for _, r := range routes {
		if seen[r.pattern] {
			t.Errorf("pattern %q twice in the table", r.pattern)
		}
		seen[r.pattern] = true
		if !reg[r.pattern] {
			t.Errorf("the table has %q, which nothing registers", r.pattern)
		}
		if r.path != "" {
			_, pp, _ := strings.Cut(r.pattern, " ")
			q, _, _ := strings.Cut(r.path, "?")
			pat, probe := strings.Split(strings.Trim(pp, "/"), "/"), strings.Split(strings.Trim(q, "/"), "/")
			if len(pat) != len(probe) {
				t.Errorf("probe %q has another depth than %q", r.path, r.pattern)
			}
			for i := range probe {
				if i < len(pat) && !strings.HasPrefix(pat[i], "{") && pat[i] != probe[i] {
					t.Errorf("probe %q does not match %q", r.path, r.pattern)
				}
			}
		}
	}
	for p := range reg {
		if !seen[p] {
			t.Errorf("route %q is registered but not in the tests' table", p)
		}
	}
}

// Every /api route except the documented open ones is behind the login.
func TestRoutesNeedLogin(t *testing.T) {
	for _, r := range routes {
		p, _, _ := strings.Cut(r.requestPath(), "?")
		if !strings.HasPrefix(p, "/api/") || openPaths[p] {
			continue
		}
		a := newAPITest(t, &fakeAPI{})
		w := soundDo(a.h, nil, r.method(), r.requestPath(), nil, nil)
		wantCode(t, w, http.StatusUnauthorized, r.pattern+" without a session")
		var e map[string]string
		if json.Unmarshal(w.Body.Bytes(), &e) != nil || e["error"] != "login required" {
			t.Errorf("%s: %s", r.pattern, w.Body)
		}
	}
	// the open ones answer without one (auth_test.go has the flows), and the
	// stream link outside /api needs its token, not a session
	a := newAPITest(t, &fakeAPI{})
	// the Echo Dot 2's remote (the front page's buttons) rides the action route: no press without a session
	for _, name := range []string{"volume_up", "volume_down", "action_button"} {
		w := soundDo(a.h, nil, "POST", "/api/action/"+name, nil, nil)
		wantCode(t, w, http.StatusUnauthorized, "the remote's "+name+" without a session")
	}
	if w := soundDo(a.h, nil, "GET", "/api/auth/methods", nil, nil); w.Code != 200 {
		t.Errorf("methods without a session: %d", w.Code)
	}
	if w := soundDo(a.h, nil, "GET", "/radio/wrong.wav", nil, nil); w.Code != http.StatusNotFound {
		t.Errorf("stream link with a wrong token: %d, want 404", w.Code)
	}
	// the page itself is public
	if w := soundDo(a.h, nil, "GET", "/", nil, nil); w.Code != 200 {
		t.Errorf("the page without a session: %d", w.Code)
	}
}

// A method a route doesn't take is 405 (with the login; without it, 401).
func TestRoutesMethodNotAllowed(t *testing.T) {
	a := newAPITest(t, &fakeAPI{})
	for _, r := range routes {
		if w := soundDo(a.h, a.cookie, "PATCH", r.requestPath(), nil, nil); w.Code != http.StatusMethodNotAllowed {
			t.Errorf("PATCH %s: %d %s, want 405", r.pattern, w.Code, w.Body)
		}
	}
	// a route's path with another route's method, and the Allow header
	for _, tc := range []struct{ method, path, allow string }{
		{"DELETE", "/api/config", "GET, HEAD, POST"}, {"DELETE", "/api/sounds", "GET, HEAD, POST"}, {"PUT", "/api/usb/play", "POST"},
		{"POST", "/api/face", "GET, HEAD"}, {"DELETE", "/api/alarms", "GET, HEAD, POST"}, {"POST", "/radio/x.wav", "GET, HEAD"},
	} {
		w := soundDo(a.h, a.cookie, tc.method, tc.path, nil, nil)
		if w.Code != http.StatusMethodNotAllowed || !strings.Contains(w.Header().Get("Allow"), tc.allow) {
			t.Errorf("%s %s: %d allow %q, want 405 with %q", tc.method, tc.path, w.Code, w.Header().Get("Allow"), tc.allow)
		}
	}
	// A GET (or HEAD) to a POST-only or DELETE-only /api route is 405 too,
	// with the method it takes: the page's catch-all takes every GET, and
	// its file server used to answer 404 for a path the clock knows. Nothing
	// runs.
	f := &fakeAPI{}
	a = newAPITest(t, f)
	open := map[string]bool{} // the paths a GET (or HEAD) route takes too
	for _, r := range routes {
		if r.method() == http.MethodGet {
			p, _, _ := strings.Cut(r.requestPath(), "?")
			open[p] = true
		}
	}
	for _, r := range routes {
		m, p := r.method(), r.requestPath()
		bare, _, _ := strings.Cut(p, "?")
		if (m != "POST" && m != "DELETE") || !strings.HasPrefix(p, "/api/") || open[bare] {
			continue
		}
		for _, ask := range []string{"GET", "HEAD"} {
			w := soundDo(a.h, a.cookie, ask, p, nil, nil)
			if w.Code != http.StatusMethodNotAllowed || !strings.Contains(w.Header().Get("Allow"), m) {
				t.Errorf("%s %s: %d allow %q, want 405 with %s", ask, r.pattern, w.Code, w.Header().Get("Allow"), m)
			}
		}
	}
	if len(f.installed) != 0 || len(f.upCalls) != 0 {
		t.Errorf("a GET ran something: %v %v", f.installed, f.upCalls)
	}
	// an /api path nothing knows stays the page's 404, and without the login
	// a wrong method on a known one is 401, not 405
	if w := soundDo(a.h, a.cookie, "GET", "/api/nothing-here", nil, nil); w.Code != http.StatusNotFound {
		t.Errorf("GET /api/nothing-here: %d, want the page's 404", w.Code)
	}
	if w := soundDo(a.h, nil, "GET", "/api/update/install", nil, nil); w.Code != http.StatusUnauthorized {
		t.Errorf("GET /api/update/install without a session: %d, want 401", w.Code)
	}
	// a POST to a GET-only route is 405 (the catch-all takes GET only)
	for _, p := range []string{"/api/status", "/api/face", "/api/update", "/api/radio", "/api/mic"} {
		if w := soundDo(a.h, a.cookie, "POST", p, nil, nil); w.Code != http.StatusMethodNotAllowed {
			t.Errorf("POST %s: %d, want 405", p, w.Code)
		}
	}
	// without the login the answer is 401, not 405
	if w := soundDo(a.h, nil, "DELETE", "/api/config", nil, nil); w.Code != http.StatusUnauthorized {
		t.Errorf("DELETE /api/config without a session: %d, want 401", w.Code)
	}
}

// Nothing panics on an empty body, and no route answers 500 for one: the
// ones that read a body say 400 with a JSON error, the rest answer as usual
// (a 502 is the Wi-Fi manager's "no wpa_supplicant" here, as meant).
func TestRoutesEmptyBody(t *testing.T) {
	for _, r := range routes {
		if m := r.method(); m != "POST" && m != "DELETE" {
			continue
		}
		a := newAPITest(t, &fakeAPI{}) // one per route: a logout or a password change must not affect the rest
		w := soundDo(a.h, a.cookie, r.method(), r.requestPath(), nil, nil)
		if w.Code == http.StatusInternalServerError {
			t.Errorf("%s with an empty body: %d %s", r.pattern, w.Code, w.Body)
		}
		if w.Code >= 400 {
			var e map[string]string
			if json.Unmarshal(w.Body.Bytes(), &e) != nil || e["error"] == "" {
				t.Errorf("%s: %d without a JSON error: %q", r.pattern, w.Code, w.Body)
			}
		}
	}
}

// A body that is not JSON, where JSON is expected, is 400 with a JSON error
// and the clock is not asked (each route's size limit is in api_test.go).
func TestRoutesBadJSON(t *testing.T) {
	a := newAPITest(t, &fakeAPI{})
	for _, p := range []string{"/api/config", "/api/play", "/api/text", "/api/ha/token", "/api/alarms", "/api/alarms/skip",
		"/api/sleep", "/api/usb/mode", "/api/usb/play", "/api/usb/skip", "/api/usb/pause", "/api/usb/opts", "/api/ssh",
		"/api/update/install", "/api/wifi/connect", "/api/auth/password", "/api/auth/password/login",
		"/api/radio/play", "/api/radio/favs", "/api/sounds/x/role", "/api/sounds/tts"} {
		w := soundDo(a.h, a.cookie, "POST", p, strings.NewReader("not json"), nil)
		wantCode(t, w, http.StatusBadRequest, "POST "+p+" with a body that is not JSON")
		var e map[string]string
		if json.Unmarshal(w.Body.Bytes(), &e) != nil || e["error"] == "" {
			t.Errorf("%s: %s", p, w.Body)
		}
	}
}
