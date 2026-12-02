package tui

import (
	"strings"
	"testing"
)

// The log view's parser on any text: no panic, and whatever it finds keeps
// the shape the view draws (a date of at most 10 and a clock of at most 8
// characters, a level, and the day rule where the date changes).
func FuzzParseLog(f *testing.F) {
	f.Add(`time=2026-11-30T02:07:14.345+02:00 level=WARN msg="Wi-Fi: weak signal" dbm=-80 ssid="my \"home\""`)
	f.Add("2026/11/04 14:44:33 esphome: hello")
	f.Add("Thu Nov  5 15:53:56 EET 2026 start.sh: starting clockd")
	f.Add("time= level= msg=")
	f.Add(`time=" msg=\"a\\`)
	f.Add("time=1234567890123456789 msg=\"\\")
	f.Add("\x00\xff\x1b[2J time=x")
	f.Add("time=\"time=2026-11-30T02:07:14\"")
	f.Fuzz(func(t *testing.T, line string) {
		ll := parseLog(line)
		if strings.HasPrefix(line, "time=") {
			if len(ll.date) > 10 || len(ll.clock) > 8 {
				t.Errorf("date %q clock %q out of shape", ll.date, ll.clock)
			}
			if ll.level == "" {
				t.Errorf("level empty (the view colours by it)")
			}
		}
		rows := logRows([]string{line, line, "", line})
		if len(rows) < 4 || len(rows) > 8 {
			t.Errorf("%d rows from 4 lines", len(rows))
		}
	})
}
