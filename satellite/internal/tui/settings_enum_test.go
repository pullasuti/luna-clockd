package tui

import "testing"

// An enum whose current value is the empty option (chime Off, startup
// sound None) steps to its neighbour, not back onto itself.
func TestEnumIndexEmptyOption(t *testing.T) {
	f := &settingsField{opts: []settingsOption{{"", "Off"}, {"soft", "Soft bell"}, {"twonote", "Two notes"}}}
	if i := enumIndex(f, ""); i != 0 {
		t.Fatalf("enumIndex(\"\") = %d, want 0", i)
	}
	if i := enumIndex(f, nil); i != -1 {
		t.Fatalf("enumIndex(nil) = %d, want -1", i)
	}
	if i := enumIndex(f, "soft"); i != 1 {
		t.Fatalf("enumIndex(soft) = %d, want 1", i)
	}
}
