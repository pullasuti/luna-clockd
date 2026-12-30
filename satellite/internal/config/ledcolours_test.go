package config

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
	"time"

	"lenovo-satellite/internal/board"
)

// classicFile is a settings file as the Essential writes it with the classic
// colour sets chosen (the Essential's rules: Load without a board).
func classicFile(t *testing.T) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "config.json")
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := s.Update(func(c *Config) {
		c.LEDs.Listening, c.LEDs.Thinking, c.LEDs.Responding, c.LEDs.Muted, c.LEDs.Ringing = "classic", "classic_dim", "classic", "", "classic_dim"
	}); err != nil {
		t.Fatal(err)
	}
	return p
}

// olden sets the file's times to a known moment, to see any rewrite.
func olden(t *testing.T, p string) time.Time {
	t.Helper()
	old := time.Unix(1_000_000_000, 0)
	if err := os.Chtimes(p, old, old); err != nil {
		t.Fatal(err)
	}
	return old
}

func rewritten(t *testing.T, p string, old time.Time) bool {
	t.Helper()
	fi, err := os.Stat(p)
	if err != nil {
		t.Fatal(err)
	}
	return !fi.ModTime().Equal(old)
}

// A settings file with the classic colours stays as it is on the Essential
// and the Echo Dots, at every save too, and the board's rules do not rewrite
// it. Only the Smart Clock with Alexa has one-colour LEDs.
func TestLEDClassicStaysOnOtherBoards(t *testing.T) {
	for _, k := range []board.Kind{board.Luna, board.Biscuit, board.Donut, board.Unsupported, board.Kind(9)} {
		if OneColourLEDs(k) {
			t.Errorf("%v: one-colour LEDs", k)
		}
		p := classicFile(t)
		old := olden(t, p)
		s, err := Load(p)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.SetBoard(k); err != nil {
			t.Fatal(err)
		}
		if rewritten(t, p, old) {
			t.Errorf("%v: the file rewritten for the board", k)
		}
		l := s.Get().LEDs
		if l.Listening != "classic" || l.Thinking != "classic_dim" || l.Responding != "classic" || l.Muted != "" || l.Ringing != "classic_dim" {
			t.Errorf("%v: colours %q %q %q %q %q", k, l.Listening, l.Thinking, l.Responding, l.Muted, l.Ringing)
		}
		// a save keeps them
		s.Update(func(c *Config) { c.LEDs.Brightness = 33 })
		s.Apply(func(c *Config) { c.LEDs.Muted = "classic" })
		if err := s.Save(); err != nil {
			t.Fatal(err)
		}
		if data, _ := os.ReadFile(p); !bytes.Contains(data, []byte(`"listening": "classic"`)) || !bytes.Contains(data, []byte(`"muted": "classic"`)) {
			t.Errorf("%v: the file lost its classic colours:\n%s", k, data)
		}
	}
}

// On the Smart Clock with Alexa the classic colour sets become white and dim
// white: at a save, whichever way it comes (a setting, the page's or a
// backup's whole config, a stream's Apply and Save), and in the loaded file,
// which is written back once, when a value really changed. Off stays off.
func TestLEDClassicBecomesWhiteOnIris(t *testing.T) {
	if !OneColourLEDs(board.Iris) {
		t.Fatal("the Smart Clock with Alexa has one-colour LEDs")
	}
	p := classicFile(t)
	old := olden(t, p)
	s, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if l := s.Get().LEDs; l.Listening != "classic" || l.Ringing != "classic_dim" {
		t.Fatalf("loaded before the board is known: %q %q", l.Listening, l.Ringing)
	}
	if err := s.SetBoard(board.Iris); err != nil {
		t.Fatal(err)
	}
	l := s.Get().LEDs
	if l.Listening != "#ffffff" || l.Thinking != "#333333" || l.Responding != "#ffffff" || l.Muted != "" || l.Ringing != "#333333" {
		t.Fatalf("colours %q %q %q %q %q", l.Listening, l.Thinking, l.Responding, l.Muted, l.Ringing)
	}
	if l.Error != "#ff0000" || l.Volume != "#ffffff" {
		t.Errorf("the ring's colours moved: %q %q", l.Error, l.Volume)
	}
	if !rewritten(t, p, old) {
		t.Error("the changed values were not written back")
	}
	if data, _ := os.ReadFile(p); bytes.Contains(data, []byte(`"classic"`)) {
		t.Errorf("the file still has a classic set:\n%s", data)
	}
	// the next start finds nothing to change: no write
	old = olden(t, p)
	s2, err := Load(p)
	if err != nil {
		t.Fatal(err)
	}
	if err := s2.SetBoard(board.Iris); err != nil {
		t.Fatal(err)
	}
	if rewritten(t, p, old) {
		t.Error("a file without classic sets rewritten at start")
	}
	if err := s2.SetBoard(board.Iris); err != nil { // twice: still nothing
		t.Fatal(err)
	}
	if rewritten(t, p, old) {
		t.Error("the second SetBoard rewrote the file")
	}

	// the saves
	s.Update(func(c *Config) { c.LEDs.Listening = "classic" })
	if got := s.Get().LEDs.Listening; got != "#ffffff" {
		t.Errorf("Update: %q", got)
	}
	s.Apply(func(c *Config) { c.LEDs.Thinking = "classic" })
	if got := s.Get().LEDs.Thinking; got != "#ffffff" {
		t.Errorf("Apply: %q", got)
	}
	if err := s.Save(); err != nil {
		t.Fatal(err)
	}
	whole := s.Get() // the page, a restored backup: the whole config on top
	whole.LEDs.Muted, whole.LEDs.Ringing = "classic_dim", "#00ff00"
	if err := s.Update(func(c *Config) { *c = whole }); err != nil {
		t.Fatal(err)
	}
	if l := s.Get().LEDs; l.Muted != "#333333" || l.Ringing != "#00ff00" || l.Listening != "#ffffff" {
		t.Errorf("after a whole config: %q %q %q", l.Muted, l.Ringing, l.Listening)
	}
	if s3, err := Load(p); err != nil {
		t.Fatal(err)
	} else if l := s3.Get().LEDs; l.Muted != "#333333" || l.Listening != "#ffffff" {
		t.Errorf("the file: %q %q", l.Muted, l.Listening)
	}
}
