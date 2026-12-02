package dlna

import (
	"strings"
	"testing"
)

// The SSDP M-SEARCH reader on any datagram (anyone on the LAN can send
// one): no panic, and only a discover with a search target is answered.
func FuzzParseMSearch(f *testing.F) {
	f.Add([]byte("M-SEARCH * HTTP/1.1\r\nHOST: 239.255.255.250:1900\r\nMAN: \"ssdp:discover\"\r\nMX: 1\r\nST: ssdp:all\r\n\r\n"))
	f.Add([]byte("M-SEARCH * HTTP/1.1\r\nMAN: \"ssdp:discover\"\r\nST:  \r\nMX: -5\r\n\r\n"))
	f.Add([]byte("M-SEARCH * HTTP/1.1\r\nMAN: ssdp:discover\r\nST: upnp:rootdevice\r\nMX: 99999999999999999999\r\n\r\n"))
	f.Add([]byte("GET / HTTP/1.1\r\n\r\n"))
	f.Add([]byte("\x00\xff\r\n\r\n"))
	f.Add([]byte("M-SEARCH * HTTP/1.1\nMAN:\"ssdp:discover\"\nST:x"))
	f.Fuzz(func(t *testing.T, b []byte) {
		st, _, ok := parseMSearch(b)
		if ok && (st == "" || st != strings.TrimSpace(st)) {
			t.Errorf("accepted %q", st)
		}
		if !ok && st != "" {
			t.Errorf("refused but a search target %q", st)
		}
		// mx is whatever number fitted: reply() clamps the wait to 0-1 s
	})
}
