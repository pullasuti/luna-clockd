package web

import (
	"bytes"
	"encoding/json"
	"fmt"
	"image/png"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"path/filepath"
	"reflect"
	"sort"
	"strings"
	"testing"
	"unicode/utf8"
)

// The home-screen shortcut: the manifest (internal/web/manifest.go), the
// icons it names and the page's head tags.

// namedAPI is a backend with the clock's own name (cmd/clockd's DeviceName).
type namedAPI struct {
	fakeAPI
	name string
}

func (f *namedAPI) DeviceName() string { return f.name }

// manifestServer is the server for a backend and a device, behind a login
// with no session (every request below comes without one: the shortcut's
// files are public).
func manifestServer(t *testing.T, b Backend, d Device) http.Handler {
	t.Helper()
	s := &Server{Backend: b, Log: slog.New(slog.NewTextHandler(io.Discard, nil)),
		Auth: &Auth{Path: filepath.Join(t.TempDir(), "sessions.json"), loaded: true}, Device: d}
	return s.Handler()
}

func getManifest(t *testing.T, h http.Handler) (manifest, string) {
	t.Helper()
	w := soundDo(h, nil, "GET", "/manifest.webmanifest", nil, nil)
	wantCode(t, w, http.StatusOK, "the manifest without a session")
	var m manifest
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("%s: %v", w.Body, err)
	}
	return m, w.Body.String()
}

// The manifest is public (a browser fetches it without the page's login),
// in its own content type and no-cache like the page; its fixed fields are
// the shortcut's; each icon it names is an embedded PNG of exactly the
// declared size, and that file is what its route serves.
func TestManifestShape(t *testing.T) {
	h := manifestServer(t, &fakeAPI{}, Device{})
	w := soundDo(h, nil, "GET", "/manifest.webmanifest", nil, nil)
	wantCode(t, w, http.StatusOK, "the manifest without a session")
	if ct := w.Header().Get("Content-Type"); ct != "application/manifest+json" {
		t.Errorf("Content-Type %q", ct)
	}
	if cc := w.Header().Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("Cache-Control %q", cc)
	}
	var m manifest
	if err := json.Unmarshal(w.Body.Bytes(), &m); err != nil {
		t.Fatalf("%s: %v", w.Body, err)
	}
	if m.StartURL != "/" || m.ID != "/" || m.Scope != "/" || m.Display != "standalone" {
		t.Errorf("start_url/id/scope/display: %q %q %q %q", m.StartURL, m.ID, m.Scope, m.Display)
	}
	if m.BackgroundColor != "#14161a" || m.ThemeColor != m.BackgroundColor {
		t.Errorf("colours: background %q, theme %q", m.BackgroundColor, m.ThemeColor)
	}
	// the colour is the page's own: the default dark theme's --bg, which the
	// body (and so the header) sits on
	page, err := fs.ReadFile(uiFiles, "ui/index.html")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(page), "--bg:#14161a;") || !strings.Contains(string(page), "background:var(--bg);") {
		t.Error("index.html: --bg is no longer #14161a, or the body no longer sits on it (manifestColor follows it)")
	}
	if len(m.Icons) != len(manifestIcons) || len(m.Icons) < 2 {
		t.Fatalf("%d icons: %v", len(m.Icons), m.Icons)
	}
	maskable := 0
	for _, ic := range m.Icons {
		var w, hpx int
		if _, err := fmt.Sscanf(ic.Sizes, "%dx%d", &w, &hpx); err != nil || w <= 0 || w != hpx {
			t.Errorf("icon %v: sizes not WxW", ic)
			continue
		}
		if ic.Type != "image/png" || !strings.HasPrefix(ic.Src, "/icons/") || (ic.Purpose != "any" && ic.Purpose != "maskable") {
			t.Errorf("icon %v", ic)
		}
		if ic.Purpose == "maskable" {
			maskable++
		}
		// the embedded file decodes to the declared size, and the route
		// serves those bytes, without a session, as image/png
		file := "ui" + ic.Src
		b, err := fs.ReadFile(uiFiles, file)
		if err != nil {
			t.Errorf("%s: %v", file, err)
			continue
		}
		img, err := png.Decode(bytes.NewReader(b))
		if err != nil {
			t.Errorf("%s: %v", file, err)
			continue
		}
		if img.Bounds().Dx() != w || img.Bounds().Dy() != hpx {
			t.Errorf("%s: %dx%d px, the manifest says %s", file, img.Bounds().Dx(), img.Bounds().Dy(), ic.Sizes)
		}
		res := soundDo(h, nil, "GET", ic.Src, nil, nil)
		wantCode(t, res, http.StatusOK, "GET "+ic.Src+" without a session")
		if ct := res.Header().Get("Content-Type"); ct != "image/png" {
			t.Errorf("%s: Content-Type %q", ic.Src, ct)
		}
		if !bytes.Equal(res.Body.Bytes(), b) {
			t.Errorf("%s: the route serves other bytes than the embedded file", ic.Src)
		}
	}
	if maskable != 1 {
		t.Errorf("%d maskable icons, want one", maskable)
	}
}

// The name is the clock's own when the backend has one (cmd/clockd's
// DeviceName), else the product the page's [[product]] fills in, per
// device; short_name is the same cut to 12 runes.
func TestManifestName(t *testing.T) {
	for _, tc := range []struct {
		what         string
		b            Backend
		d            Device
		name, shortN string
	}{
		{"the clock's own name", &namedAPI{name: "Kitchen"}, Device{}, "Kitchen", "Kitchen"},
		{"a blank name is none", &namedAPI{name: "  "}, Device{}, "Lenovo Smart Clock", "Lenovo Smart"},
		{"no DeviceName: the clock's product", &fakeAPI{}, Device{}, "Lenovo Smart Clock", "Lenovo Smart"},
		{"no DeviceName: the Dot's product", &fakeAPI{}, dotDevice, "Echo Dot", "Echo Dot"},
		{"the Dot's own name", &namedAPI{name: "Bedroom speaker"}, dotDevice, "Bedroom speaker", "Bedroom spea"},
	} {
		m, _ := getManifest(t, manifestServer(t, tc.b, tc.d))
		if m.Name != tc.name || m.ShortName != tc.shortN {
			t.Errorf("%s: name %q, short_name %q; want %q, %q", tc.what, m.Name, m.ShortName, tc.name, tc.shortN)
		}
	}
}

// The name is user text: quotes and markup travel as JSON escapes only, and
// come back whole.
func TestManifestNameEscaped(t *testing.T) {
	const name = "Kitchen \"clock\" </script>&co\n\r\t\\"
	_, body := getManifest(t, manifestServer(t, &namedAPI{name: name}, Device{}))
	body = strings.TrimRight(body, "\n") // the encoder ends the document with a newline
	for _, raw := range []string{"<", ">", "&", "\n", "\r", "	"} {
		if strings.ContainsRune(body, []rune(raw)[0]) {
			t.Errorf("the manifest carries a raw %q: %s", raw, body)
		}
	}
	if strings.Contains(body, `"clock"`) {
		t.Errorf("the quotes are not escaped: %s", body)
	}
	m, _ := getManifest(t, manifestServer(t, &namedAPI{name: name}, Device{}))
	if m.Name != name {
		t.Errorf("decodes to %q, want %q", m.Name, name)
	}
}

// short_name: 12 runes at the most, cut at a character's edge.
func TestShortName(t *testing.T) {
	for _, tc := range []struct{ in, want string }{
		{"Kitchen", "Kitchen"},
		{"012345678901", "012345678901"},
		{"0123456789012", "012345678901"},
		{"Keittiön kello", "Keittiön kel"},
		{"абвгдежзийклмноп", "абвгдежзийкл"},
		// the automatic names: the product's first words go, not the MAC's end
		{"Lenovo Smart Clock 4E5F", "Clock 4E5F"},
		{"Echo Dot 7A8B", "Dot 7A8B"},
		{"Lenovo Smart Clock", "Lenovo Smart"}, // the product alone: only cut
		{"Lenovo Smart Clock Kitchen shelf", "Kitchen shel"},
	} {
		product := "Lenovo Smart Clock"
		if strings.HasPrefix(tc.in, "Echo") {
			product = "Echo Dot"
		}
		got := shortName(tc.in, product)
		if got != tc.want || !utf8.ValidString(got) || utf8.RuneCountInString(got) > 12 {
			t.Errorf("shortName(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
}

// The page's head carries the shortcut's tags, each once, with the theme
// colour the manifest has; served, the title is the device's own word. The
// setup page (the hotspot serves no manifest) has none of it.
func TestPageHeadShortcutTags(t *testing.T) {
	tags := []string{
		`<link rel="manifest" href="manifest.webmanifest">`,
		`<link rel="apple-touch-icon" href="icons/apple-touch-icon.png">`,
		`<meta name="theme-color" content="` + manifestColor + `">`,
		`<meta name="apple-mobile-web-app-capable" content="yes">`,
		`<meta name="mobile-web-app-capable" content="yes">`,
		`<meta name="apple-mobile-web-app-title" content="[[product]]">`,
		`<meta name="apple-mobile-web-app-status-bar-style" content="black">`,
	}
	for _, name := range []string{"index.html", "setup.html"} {
		b, err := fs.ReadFile(uiFiles, "ui/"+name)
		if err != nil {
			t.Fatal(err)
		}
		head, rest, ok := strings.Cut(string(b), "</head>")
		if !ok {
			t.Fatalf("%s: no </head>", name)
		}
		want := 1
		if name == "setup.html" {
			want = 0
		}
		for _, tag := range tags {
			if inHead, after := strings.Count(head, tag), strings.Count(rest, tag); inHead != want || after != 0 {
				t.Errorf("%s: %s: %d in the head, %d after it; want %d and 0", name, tag, inHead, after, want)
			}
		}
	}
	// served: the title is filled in per device, like the page's title
	for _, d := range []Device{{}, dotDevice} {
		w := soundDo(manifestServer(t, &fakeAPI{}, d), nil, "GET", "/", nil, nil)
		wantCode(t, w, http.StatusOK, "the page without a session")
		page := w.Body.String()
		if !strings.Contains(page, `<meta name="apple-mobile-web-app-title" content="`+d.product()+`">`) {
			t.Errorf("%s: the apple-mobile-web-app-title is not its product", d.board())
		}
	}
}

// Nothing behind the login became public for the shortcut: the routes
// outside /api/ are the page with its static files, the license notices,
// the manifest and the token-checked stream link; and the embedded ui/
// holds only the pages, the favicon and the icons, all meant to be public.
func TestPublicPaths(t *testing.T) {
	var pub []string
	for _, r := range routes {
		if !strings.HasPrefix(r.requestPath(), "/api/") {
			pub = append(pub, r.pattern)
		}
	}
	sort.Strings(pub)
	want := []string{"GET /", "GET /licenses.txt", "GET /manifest.webmanifest", "GET /radio/{file}"}
	if !reflect.DeepEqual(pub, want) {
		t.Errorf("routes outside /api/: %v, want %v", pub, want)
	}
	var files []string
	err := fs.WalkDir(uiFiles, "ui", func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if !d.IsDir() {
			files = append(files, p)
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	wantFiles := []string{"ui/favicon.svg", "ui/icons/apple-touch-icon.png", "ui/icons/icon-192.png", "ui/icons/icon-512.png",
		"ui/icons/icon-maskable-512.png", "ui/index.html", "ui/setup.html"}
	if !reflect.DeepEqual(files, wantFiles) {
		t.Errorf("the public files under ui/: %v, want %v", files, wantFiles)
	}
}
