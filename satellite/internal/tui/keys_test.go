package tui

import (
	"bytes"
	"strconv"
	"strings"
	"testing"
)

// Keys: what a terminal sends becomes the events the views act on.
func TestDecodeKeys(t *testing.T) {
	cases := []struct {
		in   string
		want []Event
	}{
		{"a", []Event{{KeyRune, 'a', 0, 0, 0, 0, 0, 0}}},
		{"?", []Event{{KeyRune, '?', 0, 0, 0, 0, 0, 0}}},
		{"ä", []Event{{KeyRune, 'ä', 0, 0, 0, 0, 0, 0}}},
		{"\r", []Event{{KeyEnter, 0, 0, 0, 0, 0, 0, 0}}},
		{"\n", []Event{{KeyEnter, 0, 0, 0, 0, 0, 0, 0}}},
		{"\t", []Event{{KeyTab, 0, 0, 0, 0, 0, 0, 0}}},
		{"\x1b[Z", []Event{{KeyBacktab, 0, 0, 0, 0, 0, 0, 0}}},
		{"\x7f", []Event{{KeyBackspace, 0, 0, 0, 0, 0, 0, 0}}},
		{"\x03", []Event{{KeyCtrl, 'c', 0, 0, 0, 0, 0, 0}}},
		{"\x0c", []Event{{KeyCtrl, 'l', 0, 0, 0, 0, 0, 0}}},
		{"\x1b[A", []Event{{KeyUp, 0, 0, 0, 0, 0, 0, 0}}},
		{"\x1b[B", []Event{{KeyDown, 0, 0, 0, 0, 0, 0, 0}}},
		{"\x1b[C", []Event{{KeyRight, 0, 0, 0, 0, 0, 0, 0}}},
		{"\x1b[D", []Event{{KeyLeft, 0, 0, 0, 0, 0, 0, 0}}},
		{"\x1b[1;5A", []Event{{KeyUp, 0, 0, 0, 0, 0, 0, 0}}}, // a modifier: still the key
		{"\x1b[H", []Event{{KeyHome, 0, 0, 0, 0, 0, 0, 0}}},
		{"\x1b[F", []Event{{KeyEnd, 0, 0, 0, 0, 0, 0, 0}}},
		{"\x1b[1~", []Event{{KeyHome, 0, 0, 0, 0, 0, 0, 0}}},
		{"\x1b[4~", []Event{{KeyEnd, 0, 0, 0, 0, 0, 0, 0}}},
		{"\x1b[3~", []Event{{KeyDelete, 0, 0, 0, 0, 0, 0, 0}}},
		{"\x1b[5~", []Event{{KeyPgUp, 0, 0, 0, 0, 0, 0, 0}}},
		{"\x1b[6~", []Event{{KeyPgDn, 0, 0, 0, 0, 0, 0, 0}}},
		{"\x1bOA", []Event{{KeyUp, 0, 0, 0, 0, 0, 0, 0}}}, // application mode
		{"\x1b[15~", nil}, // a function key: nothing
		{"\x1b[<0;10;20M", []Event{{EventMouse, 0, 0, 0, 9, 19, 0, 0}}}, // an SGR mouse report: a click at 9,19
		{"\x1b[<64;5;5M", []Event{{EventMouse, 0, 0, 0, 4, 4, 0, 1}}},   // the wheel up
		{"\x1b[<65;5;5M", []Event{{EventMouse, 0, 0, 0, 4, 4, 0, -1}}},  // the wheel down
		{"\x1b[<0;3;4m", []Event{{EventMouse, 0, 0, 0, 2, 3, 3, 0}}},    // a release
		{"ab", []Event{{KeyRune, 'a', 0, 0, 0, 0, 0, 0}, {KeyRune, 'b', 0, 0, 0, 0, 0, 0}}},
		{"\x1b[2;3R", nil}, // a window-size report: nothing
	}
	for _, c := range cases {
		var got []Event
		rest, partial := decodeAll([]byte(c.in), func(e Event) { got = append(got, e) })
		if partial {
			t.Errorf("%q: partial", c.in)
		}
		if len(rest) != 0 {
			t.Errorf("%q: %d bytes left", c.in, len(rest))
		}
		if len(got) != len(c.want) {
			t.Errorf("%q: got %v, want %v", c.in, got, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%q: event %d got %v, want %v", c.in, i, got[i], c.want[i])
			}
		}
	}
}

// A lone ESC is partial (the loop waits escWait for a sequence); ESC
// followed by a plain key reads as Esc, key.
func TestDecodeEsc(t *testing.T) {
	var got []Event
	rest, partial := decodeKeys([]byte("\x1b"), func(e Event) { got = append(got, e) })
	if !partial || len(rest) != 1 || len(got) != 0 {
		t.Fatalf("lone ESC: partial=%v rest=%q got=%v", partial, rest, got)
	}
	rest, partial = decodeAll([]byte("\x1bx"), func(e Event) { got = append(got, e) })
	if partial || len(rest) != 0 || len(got) != 2 || got[0].Kind != KeyEsc || got[1].R != 'x' {
		t.Fatalf("ESC x: partial=%v rest=%q got=%v", partial, rest, got)
	}
	// an incomplete sequence waits for the rest, then decodes
	got = nil
	rest, partial = decodeKeys([]byte("\x1b[1;"), func(e Event) { got = append(got, e) })
	if !partial {
		t.Fatal("incomplete CSI decoded early")
	}
	rest, partial = decodeAll(append(rest, '5', 'A'), func(e Event) { got = append(got, e) })
	if partial || len(rest) != 0 || len(got) != 1 || got[0].Kind != KeyUp {
		t.Fatalf("completed CSI: partial=%v rest=%q got=%v", partial, rest, got)
	}
}

// decodeAll decodes every whole key in buf (what the terminal's loop does
// with the chunks it read).
func decodeAll(buf []byte, emit func(Event)) ([]byte, bool) {
	var partial bool
	for len(buf) > 0 {
		buf, partial = decodeKeys(buf, emit)
		if partial {
			break
		}
	}
	return buf, partial
}

// A UTF-8 character split over two chunks waits for its last bytes.
func TestDecodeSplitRune(t *testing.T) {
	var got []Event
	rest, partial := decodeKeys([]byte("\xc3"), func(e Event) { got = append(got, e) })
	if !partial || len(got) != 0 {
		t.Fatalf("half a rune: partial=%v got=%v", partial, got)
	}
	rest, partial = decodeKeys(append(rest, 0xa4), func(e Event) { got = append(got, e) })
	if partial || len(rest) != 0 || len(got) != 1 || got[0].R != 'ä' {
		t.Fatalf("rune completed: partial=%v rest=%q got=%v", partial, rest, got)
	}
}

// The renderer draws the difference: a first frame with a clear, a second
// with nothing, a changed cell as a move and that cell.
func TestRendererDiff(t *testing.T) {
	var out bytes.Buffer
	r := NewRenderer(&out, StyleTrue, paletteDark)
	sc := NewScreen(10, 3)
	sc.Write(0, 0, "hello", 0)
	if err := r.Flush(sc); err != nil {
		t.Fatal(err)
	}
	first := out.String()
	if !strings.HasPrefix(first, "\x1b[2J\x1b[H") {
		t.Fatalf("the first frame clears the screen: %q", first)
	}
	if !strings.Contains(first, "hello") {
		t.Fatalf("the first frame draws the text: %q", first)
	}
	out.Reset()
	if err := r.Flush(sc); err != nil {
		t.Fatal(err)
	}
	if out.Len() != 0 {
		t.Fatalf("an unchanged frame writes nothing, got %q", out.String())
	}
	sc.Write(3, 1, "x", Bold)
	out.Reset()
	if err := r.Flush(sc); err != nil {
		t.Fatal(err)
	}
	if got := out.String(); got != "\x1b[2;4H\x1b[0;1mx" {
		t.Fatalf("one changed cell is a move and the cell: %q", got)
	}
}

// A plain terminal gets no attributes; a mono one no colour; 256 and
// truecolour the palette's red (#ff6b6b) as xterm-197 and as RGB.
func TestRendererStyles(t *testing.T) {
	c256 := "\x1b[0;1;7;38;5;" + strconv.Itoa(xterm256(paletteDark.Bad)) + "m!"
	for style, want := range map[Style]string{
		StylePlain: "\x1b[H!",
		StyleMono:  "\x1b[H\x1b[0;1;7m!", // the colour dropped, bold and reverse kept
		Style256:   "\x1b[H" + c256,      // the web UI's red as the nearest of 256
		StyleTrue:  "\x1b[H\x1b[0;1;7;38;2;255;107;107m!",
	} {
		var out bytes.Buffer
		r := NewRenderer(&out, style, paletteDark)
		sc := NewScreen(4, 1)
		sc.Write(0, 0, "!", Bold|Reverse|Red)
		if err := r.Flush(sc); err != nil {
			t.Fatal(err)
		}
		if got := out.String(); !strings.HasSuffix(got, want) {
			t.Errorf("style %d: got %q, want it to end with %q", style, got, want)
		}
	}
}

func TestUTF8Locale(t *testing.T) {
	env := func(kv ...string) func(string) string {
		m := map[string]string{}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return func(k string) string { return m[k] }
	}
	for _, c := range []struct {
		env  func(string) string
		want bool
	}{
		{env(), false}, // no locale: the adb shell, a bare ssh session
		{env("LANG", "C"), false},
		{env("LANG", "fi_FI.UTF-8"), true},
		{env("LANG", "C.UTF-8"), true},
		{env("LANG", "en_US.iso88591", "LC_CTYPE", "en_US.UTF-8"), true}, // LC_CTYPE wins over LANG
		{env("LC_ALL", "C", "LANG", "C.UTF-8"), false},                   // LC_ALL wins over all
	} {
		if got := UTF8Locale(c.env); got != c.want {
			t.Errorf("got %v, want %v", got, c.want)
		}
	}
}

func TestDetectStyle(t *testing.T) {
	env := func(kv ...string) func(string) string {
		m := map[string]string{}
		for i := 0; i+1 < len(kv); i += 2 {
			m[kv[i]] = kv[i+1]
		}
		return func(k string) string { return m[k] }
	}
	cases := []struct {
		env  func(string) string
		want Style
	}{
		{env(), StylePlain},                                         // no TERM (adb shell)
		{env("TERM", "dumb"), StylePlain},                           // a dumb terminal
		{env("TERM", "xterm"), StyleMono},                           // no colour named
		{env("TERM", "xterm-256color"), Style256},                   //
		{env("TERM", "linux"), StyleMono},                           // the console
		{env("TERM", "xterm-256color", "NO_COLOR", "1"), StyleMono}, // NO_COLOR
		{env("TERM", "screen", "COLORTERM", "truecolor"), StyleTrue},
		{env("TERM", "xterm-ghostty"), Style256},                            // ghostty without COLORTERM
		{env("TERM", "xterm-ghostty", "COLORTERM", "truecolor"), StyleTrue}, // as ghostty sets it
	}
	for _, c := range cases {
		if got := DetectStyle(c.env); got != c.want {
			t.Errorf("got style %d, want %d", got, c.want)
		}
	}
}
