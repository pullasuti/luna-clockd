package web

import (
	"io/fs"
	"regexp"
	"strings"
	"testing"
)

// The parts a page element can name in data-needs, and hasPart (index.html)
// knows: an unknown one would fall through to "every device has it" and
// never hide. "clock" is the Lenovo clock's own; "halo" the Echo Dot 2's own
// (its front page hero); "usb", "proximity" and "soc_temp" are what the Echo
// Dot 2 lacks (cmd/clockd parts.go lists them in the status's "without").
var pageNeeds = []string{"face", "nightlight", "leds", "ring", "clock", "halo", "usb", "proximity", "soc_temp", "iris", "classic"}

func TestPageNeeds(t *testing.T) {
	b, err := fs.ReadFile(uiFiles, "ui/index.html")
	if err != nil {
		t.Fatal(err)
	}
	page := string(b)
	used := map[string]int{}
	for _, m := range regexp.MustCompile(`data-needs="([^"]+)"`).FindAllStringSubmatch(page, -1) {
		used[m[1]]++
	}
	known := map[string]bool{}
	for _, need := range pageNeeds {
		known[need] = true
	}
	for need, n := range used {
		if !known[need] {
			t.Errorf("data-needs=\"%s\" (%d elements): not a part hasPart knows", need, n)
		}
	}
	// each part the Dot lacks is asked for where the Dot must not show it, and
	// the Dot's own where only it shows (the front page hero and its setting)
	for _, need := range []string{"usb", "proximity", "halo"} {
		if used[need] == 0 {
			t.Errorf("no element carries data-needs=\"%s\"", need)
		}
	}
	if !strings.Contains(page, "lastStatus.without") || !strings.Contains(page, "hasPart('soc_temp')") {
		t.Error("the page no longer reads the status's \"without\", or no longer asks for soc_temp")
	}
	if !strings.Contains(page, "need === 'halo'") || !strings.Contains(page, `data-board="halo"`) {
		t.Error("hasPart no longer knows the Dot (halo), or the hero's CSS no longer keys on the board")
	}
	if n := strings.Count(page, "function hasPart("); n != 1 {
		t.Errorf("hasPart defined %d times", n)
	}
}
