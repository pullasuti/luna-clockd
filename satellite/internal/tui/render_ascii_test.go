package tui

import (
	"bytes"
	"testing"
)

// A plain terminal gets ASCII only, one character per cell.
func TestPlainIsASCII(t *testing.T) {
	sc := NewScreen(20, 1)
	sc.Write(0, 0, "Install… › 1·2 ♪ ✓", 0)
	var out bytes.Buffer
	r := NewRenderer(&out, StylePlain, Palette{})
	if err := r.Flush(sc); err != nil {
		t.Fatal(err)
	}
	for _, b := range out.Bytes() {
		if b > 0x7e {
			t.Fatalf("not ASCII: %q", out.String())
		}
	}
	for _, want := range []string{"Install.", ">", "1.2", "*", "+"} {
		if !bytes.Contains(out.Bytes(), []byte(want)) {
			t.Fatalf("no %q in %q", want, out.String())
		}
	}
}
