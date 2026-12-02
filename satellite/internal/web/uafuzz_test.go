package web

import (
	"strings"
	"testing"
)

// The session label made from any User-Agent: no panic, and a label from
// the known names and platforms only (it is shown on the Sessions card).
func FuzzBrowserLabel(f *testing.F) {
	f.Add("Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/120.0 Safari/537.36 Edg/120.0")
	f.Add("Mozilla/5.0 (Linux; Android 13; Pixel 7) Firefox/121.0")
	f.Add("Mozilla/5.0 (iPhone; CPU iPhone OS 17_0 like Mac OS X) OPR/1")
	f.Add("")
	f.Add("\x00\xff Safari/ on Linux on Linux")
	f.Add("Edg/ on \x1b[2J")
	f.Fuzz(func(t *testing.T, ua string) {
		l := browserLabel(ua)
		if l == "" || strings.ContainsAny(l, "\x00\r\n\t\x1b") {
			t.Fatalf("label %q", l)
		}
		name, plat, _ := strings.Cut(l, " on ")
		if !known(name, "Browser", "Firefox", "Edge", "Opera", "Chrome", "Safari") || (plat != "" && !known(plat, "Android", "iPhone", "iPad", "Windows", "macOS", "Linux")) {
			t.Errorf("label %q from %q", l, ua)
		}
	})
}

func known(s string, vals ...string) bool {
	for _, v := range vals {
		if s == v {
			return true
		}
	}
	return false
}
