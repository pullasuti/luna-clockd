package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The digit-change styles: nine, Off first, each valid once.
func TestDigitAnims(t *testing.T) {
	want := []string{"off", "slide", "glitch", "morph", "draw", "roll", "fall", "wipe", "blink"}
	if strings.Join(DigitAnims, ",") != strings.Join(want, ",") {
		t.Errorf("the styles are %v, want %v", DigitAnims, want)
	}
	seen := map[string]bool{}
	for _, a := range DigitAnims {
		if seen[a] {
			t.Errorf("%q is listed twice", a)
		}
		seen[a] = true
	}
	for _, a := range []string{"", "tumble", "Off", "SLIDE", "slide "} {
		if ValidDigitAnim(a) {
			t.Errorf("%q passes for a style", a)
		}
	}
	if !ValidDigitAnim(DigitAnimOff) || Defaults().Display.DigitAnim != DigitAnimOff {
		t.Error("off is not the default style")
	}
}

// The animation speed as the face uses it: unset is the default, the
// allowed steps stay, the rest rounds and clamps on load.
func TestAnimSpeed(t *testing.T) {
	for in, want := range map[int]int{
		0: DefaultAnimSpeed, -5: DefaultAnimSpeed,
		80: 80, 120: 120, 240: 240, 400: 400,
		100: 120, 130: 120, 140: 160, 260: 280, 390: 400, // between two passes: the nearer
		1: 80, 20: 80, 60: 80, 79: 80, // too fast: the fastest
		401: 400, 440: 400, 5000: 400, // too slow: the slowest
	} {
		if got := AnimSpeed(in); got != want {
			t.Errorf("AnimSpeed(%d) = %d, want %d", in, got, want)
		}
	}
	for v := AnimSpeedMin; v <= AnimSpeedMax; v += AnimSpeedPass {
		if !ValidAnimSpeed(v) || AnimSpeed(v) != v {
			t.Errorf("%d ms is not a step", v)
		}
	}
	for _, v := range []int{-120, 0, AnimSpeedMin - AnimSpeedPass, AnimSpeedMax + AnimSpeedPass, 130} {
		if ValidAnimSpeed(v) {
			t.Errorf("%d passes for a step", v)
		}
	}
	if !ValidAnimSpeed(DefaultAnimSpeed) {
		t.Error("the default is not a valid speed")
	}
}

// A file from before the settings, one with values the face cannot show,
// and one with the feature's earlier keys (slide_digits, slide_speed) load
// as what the face can show; a good value is kept as it is.
func TestAnimLoad(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	for in, want := range map[string][2]any{
		`{"display":{"enabled":true}}`:                               {DigitAnimOff, DefaultAnimSpeed},
		`{"display":{"digit_anim":"tumble"}}`:                        {DigitAnimOff, DefaultAnimSpeed},
		`{"display":{"digit_anim":"morph","digit_anim_speed":333}}`:  {"morph", 320},
		`{"display":{"digit_anim":"roll","digit_anim_speed":-40}}`:   {"roll", DefaultAnimSpeed},
		`{"display":{"digit_anim":"blink","digit_anim_speed":5000}}`: {"blink", AnimSpeedMax},
		`{"display":{"digit_anim":"wipe","digit_anim_speed":20}}`:    {"wipe", AnimSpeedMin},
		`{"display":{"digit_anim":"fall","digit_anim_speed":240}}`:   {"fall", 240},
		`{"display":{"slide_digits":true,"slide_speed":240}}`:        {DigitAnimSlide, 240},
		`{"display":{"slide_digits":true}}`:                          {DigitAnimSlide, DefaultAnimSpeed},
		`{"display":{"slide_digits":false,"slide_speed":80}}`:        {DigitAnimOff, 80},
		`{"display":{"slide_digits":true,"digit_anim":"glitch"}}`:    {DigitAnimGlitch, DefaultAnimSpeed},
	} {
		os.WriteFile(p, []byte(in), 0o600)
		s, err := Load(p)
		if err != nil {
			t.Fatal(err)
		}
		d := s.Get().Display
		if d.DigitAnim != want[0] || d.DigitAnimSpeed != want[1] || !ValidDigitAnim(d.DigitAnim) || !ValidAnimSpeed(d.DigitAnimSpeed) {
			t.Errorf("%s: %q at %d ms, want %v at %v ms", in, d.DigitAnim, d.DigitAnimSpeed, want[0], want[1])
		}
	}
	// the next save writes what Load made of it, and nothing of the earlier keys
	os.WriteFile(p, []byte(`{"display":{"slide_digits":true,"slide_speed":333}}`), 0o600)
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(c *Config) {}); err != nil {
		t.Fatal(err)
	}
	data, _ := os.ReadFile(p)
	for _, want := range []string{fmt.Sprintf(`"digit_anim": %q`, DigitAnimSlide), fmt.Sprintf(`"digit_anim_speed": %d`, 320)} {
		if !strings.Contains(string(data), want) {
			t.Errorf("the saved file does not say %s: %s", want, data)
		}
	}
	if strings.Contains(string(data), "slide_") {
		t.Errorf("the saved file still tells the earlier keys: %s", data)
	}
}
