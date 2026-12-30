package main

import "testing"

func TestFreshCrash(t *testing.T) {
	const log = "[   12.000001@0] usb0: up\n[ 1000.979245@0] dhd: failed backplane access over SDIO, halting operation\n"
	for _, c := range []struct {
		name   string
		log    string
		uptime float64
		want   bool
	}{
		{"just now", log, 1060, true},
		{"over ten minutes ago", log, 1601, false},
		{"no crash", "[   12.000001@0] usb0: up\n", 60, false},
		{"empty", "", 60, false},
	} {
		if got := freshCrash(c.log, c.uptime); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	if up, ok := uptimeSeconds(); !ok || up <= 0 {
		t.Errorf("uptime %v %v", up, ok)
	}
}
