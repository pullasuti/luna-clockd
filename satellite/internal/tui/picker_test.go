package tui

import (
	"strings"
	"testing"
)

// The picker's rows: "<label or name> · Clock|Echo Dot" with the version as
// small print in a dim column of its own; this clock first. An old server
// (clockd 1.8.x) sends neither label nor kind: its Echo Dots are known by
// their ids, and nothing else is guessed about them.
func TestPickerRows(t *testing.T) {
	m := fixture()
	m.View, m.Pick = ViewPicker, 1
	m.Clocks = []Peer{
		{ID: "lenovo-clock-10", Name: "Kitchen clock", Version: "1.9.1", URL: "http://192.0.2.10/", Self: true, Online: true, Kind: "clock"},
		{ID: "halo-11", Name: "Echo Dot 7A8B", Label: "Living room", Version: "1.9.2", URL: "http://192.0.2.11/", Online: true, Kind: "dot"},
		{ID: "halo-1a2b", Name: "Echo Dot 1A2B", Version: "1.8.9", URL: "http://192.0.2.12/"}, // an old Dot, offline
		{ID: "lenovo-clock-7f01", Name: "Lenovo Smart Clock 7F01", Version: "1.8.8", URL: "http://192.0.2.13/", Online: true},
	}
	s := NewScreen(80, 24)
	m.Draw(s)
	lines := strings.Split(s.Text(), "\n")
	rows := map[string]string{} // the version -> its row
	for _, l := range lines {
		for _, v := range []string{"1.9.1", "1.9.2", "1.8.9", "1.8.8"} {
			if strings.Contains(l, v) && strings.Contains(l, "·") {
				rows[v] = l
			}
		}
	}
	if len(rows) != 4 {
		t.Fatalf("the picker's rows: %q", lines)
	}
	for v, want := range map[string]string{
		"1.9.1": "  This clock · Clock", "1.9.2": "> Living room · Echo Dot",
		"1.8.9": "  Echo Dot 1A2B · offline · Echo Dot", "1.8.8": "  Lenovo Smart Clock 7F01 · Clock",
	} {
		if !strings.Contains(rows[v], want) {
			t.Errorf("row %q: want it to hold %q", rows[v], want)
		}
		// one column: the version ends the text, a space before it
		if !strings.HasSuffix(strings.TrimRight(rows[v], "│ "), v) || !strings.Contains(rows[v], " "+v) {
			t.Errorf("row %q: the version %s is not small print at the right", rows[v], v)
		}
	}
	// the versions start at one column, and are dim while the names are not
	col := -1
	for v, row := range rows {
		y := indexOfLine(lines, row)
		x := len([]rune(row[:strings.Index(row, v)])) // screen columns are runes; "·" takes two bytes
		if col < 0 {
			col = x
		} else if x != col {
			t.Errorf("version %s starts at column %d, the others at %d", v, x, col)
		}
		if s.c[y*s.W+x].Attr&Dim == 0 {
			t.Errorf("version %s is not dim", v)
		}
		nx := len([]rune(row[:strings.Index(row, "·")])) // the kind separator: part of the name's text
		if nx >= 0 && s.c[y*s.W+nx].Attr&Dim != 0 {
			t.Errorf("the name's text is dim: %q", row)
		}
	}
}

func indexOfLine(lines []string, s string) int {
	for i, l := range lines {
		if l == s {
			return i
		}
	}
	return -1
}

// Shown and KindName without the server's say-so: an old Dot by its id, a
// clock by any other id, and a kind that is not recognised falls back the
// same way; the server's kind wins over the id.
func TestPeerFallbacks(t *testing.T) {
	for _, c := range []struct {
		p          Peer
		shown, kin string
	}{
		{Peer{ID: "halo-7a8b", Name: "Echo Dot 7A8B"}, "Echo Dot 7A8B", "Echo Dot"},
		{Peer{ID: "lenovo-clock-1a2b", Name: "Lenovo Smart Clock 1A2B"}, "Lenovo Smart Clock 1A2B", "Clock"},
		{Peer{ID: "lenovo-clock-1a2b", Name: "Lenovo Smart Clock 1A2B", Kind: "toaster"}, "Lenovo Smart Clock 1A2B", "Clock"},
		{Peer{ID: "x", Name: "n", Label: "L", Kind: "dot"}, "L", "Echo Dot"},
		{Peer{ID: "halo-x", Name: "n", Kind: "clock"}, "n", "Clock"},
	} {
		if c.p.Shown() != c.shown || c.p.KindName() != c.kin {
			t.Errorf("%+v: %q %q, want %q %q", c.p, c.p.Shown(), c.p.KindName(), c.shown, c.kin)
		}
	}
}
