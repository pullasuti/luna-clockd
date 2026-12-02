package tui

import "testing"

func TestParseLog(t *testing.T) {
	for in, want := range map[string]logLine{
		`time=2026-11-30T02:07:14.345+02:00 level=WARN msg="Wi-Fi: weak signal" dbm=-80 ssid="my \"home\""`: {date: "2026-11-30", clock: "02:07:14", level: "WARN", msg: "Wi-Fi: weak signal", kv: `dbm=-80  ssid=my "home"`},
		"2026/11/04 14:44:33 esphome: hello":                     {date: "2026-11-04", clock: "14:44:33", msg: "esphome: hello"},
		"Thu Nov  5 15:53:56 EET 2026 start.sh: starting clockd": {clock: "15:53:56", msg: "start.sh: starting clockd"},
		"plain text": {msg: "plain text"},
	} {
		if got := parseLog(in); got != want {
			t.Errorf("%q:\n got %+v\nwant %+v", in, got, want)
		}
	}
	rows := logRows([]string{"time=2026-11-30T23:59:00Z level=INFO msg=a", "time=2026-12-01T00:00:01Z level=INFO msg=b"})
	if len(rows) != 4 || rows[0].date != "rule" || rows[2].msg != "Tue 1 Dec 2026" {
		t.Fatalf("a rule where the day changes: %+v", rows)
	}
}
