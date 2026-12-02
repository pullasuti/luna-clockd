package wifi

import (
	"strings"
	"testing"
)

// The control socket's event parser on any line (wpa_supplicant's, or
// whatever answers the socket): no panic, Name is the first word of Text,
// Text is trimmed, and an argument is a word of the text without the
// quotes around it (brackets are dropped around the whole word, as in
// "[id=1]", not around the value).
func FuzzParseEvent(f *testing.F) {
	f.Add("IFNAME=wlan0 <3>CTRL-EVENT-CONNECTED - Connection to \"my ssid\" completed [id=1 id_str=]")
	f.Add("<3>CTRL-EVENT-BSS-REMOVED bssid=00:11:22:33:44:55 freq=2412")
	f.Add("<>")
	f.Add("IFNAME=wlan0")
	f.Add("<3x>CTRL-EVENT")
	f.Add("<-3>CTRL-EVENT-DISCONNECTED ssid=\"a\"b\" []")
	f.Add("\x00\xff <123456789012345678901234567890>X")
	f.Add("id=[0")
	f.Fuzz(func(t *testing.T, s string) {
		e := parseEvent(s)
		if e.Name != firstWord(e.Text) {
			t.Errorf("name %q is not the first word of %q", e.Name, e.Text)
		}
		if e.Text != strings.TrimSpace(e.Text) {
			t.Errorf("text %q is not trimmed", e.Text)
		}
		for _, key := range []string{"ssid", "bssid", "id", "freq"} {
			v := e.Arg(key)
			if strings.HasPrefix(v, "\"") || strings.HasSuffix(v, "\"") {
				t.Errorf("Arg(%q) = %q keeps its quotes", key, v)
			}
			if v != "" && !strings.Contains(e.Text, key+"=") {
				t.Errorf("Arg(%q) = %q but the text has no %s=", key, v, key)
			}
		}
	})
}
