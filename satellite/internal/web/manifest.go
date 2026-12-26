package web

import (
	"encoding/json"
	"net/http"
	"strings"
	"unicode/utf8"
)

// The home-screen shortcut: a phone's "Add to home screen" reads the
// manifest index.html links to, and names the icon after the clock. Over
// plain http there is no service worker and no PWA install: Chrome makes a
// shortcut that opens a tab, iOS (by the page's apple-* meta) a full-screen
// one. The icons under ui/icons/ are the page's own files (tools/icons/
// render.mjs renders them from favicon.svg).

// manifestColor is the default dark theme's page colour (--bg in
// index.html: the body and the header sit on it), used for both colours. It
// is static, not the browser's theme: the manifest is fetched once, and the
// shortcut's splash and toolbar keep one colour whatever theme the page
// then shows.
const manifestColor = "#14161a"

// manifestIcons are the icons of ui/icons/ with their pixel sizes (the tests
// decode each file and hold it to the size here). The maskable one carries
// the artwork inside the 80 % safe zone on the page colour, as a launcher
// may cut any shape from it; the apple-touch-icon is the same picture at
// iOS's size, opaque because iOS paints transparency black.
var manifestIcons = []manifestIcon{
	{Src: "/icons/icon-192.png", Sizes: "192x192", Type: "image/png", Purpose: "any"},
	{Src: "/icons/icon-512.png", Sizes: "512x512", Type: "image/png", Purpose: "any"},
	{Src: "/icons/icon-maskable-512.png", Sizes: "512x512", Type: "image/png", Purpose: "maskable"},
	{Src: "/icons/apple-touch-icon.png", Sizes: "180x180", Type: "image/png", Purpose: "any"},
}

type manifestIcon struct {
	Src     string `json:"src"`
	Sizes   string `json:"sizes"`
	Type    string `json:"type"`
	Purpose string `json:"purpose"`
}

type manifest struct {
	Name            string         `json:"name"`
	ShortName       string         `json:"short_name"`
	StartURL        string         `json:"start_url"`
	ID              string         `json:"id"`
	Scope           string         `json:"scope"`
	Display         string         `json:"display"`
	BackgroundColor string         `json:"background_color"`
	ThemeColor      string         `json:"theme_color"`
	Icons           []manifestIcon `json:"icons"`
}

// manifest is what GET /manifest.webmanifest answers.
func (s *Server) manifest() manifest {
	name := s.deviceName()
	return manifest{
		Name:            name,
		ShortName:       shortName(name, s.Device.product()),
		StartURL:        "/",
		ID:              "/",
		Scope:           "/",
		Display:         "standalone",
		BackgroundColor: manifestColor,
		ThemeColor:      manifestColor,
		Icons:           manifestIcons,
	}
}

// deviceName is the clock's own name (cmd/clockd's DeviceName, the one the
// page's header shows) when the backend has one, else the product the
// page's [[product]] placeholder fills in. An empty name counts as none: a
// blank label under the icon would only hide the clock.
func (s *Server) deviceName() string {
	if d, ok := s.Backend.(interface{ DeviceName() string }); ok {
		if n := strings.TrimSpace(d.DeviceName()); n != "" {
			return n
		}
	}
	return s.Device.product()
}

// shortName cuts a name to 12 runes (what fits under an icon; iOS cuts its
// labels at about that too), at a character's edge. The automatic name
// (product + " " + the MAC's end: "Lenovo Smart Clock 4E5F") loses the
// product's first words instead, so the icon says "Clock 4E5F", not
// "Lenovo Smart"; a name the user gave is only cut.
func shortName(name, product string) string {
	if rest, ok := strings.CutPrefix(name, product+" "); ok && utf8.RuneCountInString(name) > 12 {
		words := strings.Fields(product)
		for i := range words {
			if s := strings.Join(words[i:], " ") + " " + rest; utf8.RuneCountInString(s) <= 12 {
				return s
			}
		}
		name = rest
	}
	r := []rune(name)
	if len(r) <= 12 {
		return name
	}
	return string(r[:12])
}

func (s *Server) manifestRoutes(mux *http.ServeMux) {
	// Public: a browser fetches the manifest without the page's login. No-cache
	// like the page, so a renamed clock's new shortcut carries the new name.
	mux.HandleFunc("GET /manifest.webmanifest", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/manifest+json")
		w.Header().Set("Cache-Control", "no-cache")
		// the name is user text: the encoder escapes quotes, < > & as JSON
		json.NewEncoder(w).Encode(s.manifest())
	})
}
