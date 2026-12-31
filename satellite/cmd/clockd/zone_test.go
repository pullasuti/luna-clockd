package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// savedZone, not initZone: other tests' timers may still read time.Local.
func TestSavedZone(t *testing.T) {
	dir := t.TempDir()
	if loc, name := savedZone(dir); loc != time.UTC || name != "" { // nothing saved: UTC
		t.Fatalf("no zone: got %v %q", loc, name)
	}
	os.WriteFile(filepath.Join(dir, "state.json"), []byte(`{"timezone":"EET-2EEST,M3.5.0/3,M10.5.0/4"}`), 0o600)
	// HA's POSIX rules
	if loc, name := savedZone(dir); name == "" || time.Date(2026, 7, 1, 12, 0, 0, 0, time.UTC).In(loc).Hour() != 15 {
		t.Fatalf("HA zone: got %v %q", loc, name)
	}
	if effectiveZone("Europe/Stockholm", "EET") != "Europe/Stockholm" || effectiveZone("", "EET") != "EET" {
		t.Fatal("effectiveZone: the setting wins over HA's zone")
	}
}
