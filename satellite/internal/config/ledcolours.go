package config

import "lenovo-satellite/internal/board"

// The status LEDs' colours per board. The Essential's four sit apart, and
// the Echo Dots' rings show one segment each, so the classic colour sets
// ("classic": blue, red, yellow, green; "classic_dim": the same at a fifth)
// work there. The Smart Clock with Alexa's five sit behind one diffuser:
// different colours side by side blend into mud there, so on it the two sets
// become one colour, the default settings' white and dim white. That is
// done here, where the settings are loaded and saved, so nothing downstream
// sees a classic set on that board: not the status LEDs' frame, the page, a
// restored backup, Home Assistant or the file. The other boards keep them.

// OneColourLEDs reports whether a board's status LEDs show one colour at a
// time only: the Smart Clock with Alexa's, behind their diffuser.
func OneColourLEDs(k board.Kind) bool { return k == board.Iris }

// SetBoard names the device the settings run on (board.Current), once, after
// Load. The loaded settings follow the board's rules from then on, here the
// LED colours (OneColourLEDs): a classic set among them is changed now and
// the file rewritten only if one was, so a file that never had one is not
// written for this; every later Update and Apply changes them too. Calling
// it again with the same board writes nothing.
func (s *Store) SetBoard(k board.Kind) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.board = k
	s.settle()
	return s.save()
}

// settle brings the settings in line with the board's rules, with mu held.
// A save that follows writes nothing when that changed no value (save
// compares the file as last written).
func (s *Store) settle() { s.cfg.LEDs.settleColours(s.board) }

// settleColours changes the classic colour sets of the five LED colour
// settings to one colour on a board with one-colour LEDs ("classic" to
// white, "classic_dim" to dim white); the other boards keep them. The ring's
// own colours are #rrggbb already (ValidRingColour).
func (l *LEDs) settleColours(k board.Kind) {
	if !OneColourLEDs(k) {
		return
	}
	for _, c := range []*string{&l.Listening, &l.Thinking, &l.Responding, &l.Muted, &l.Ringing} {
		switch *c {
		case "classic":
			*c = "#ffffff"
		case "classic_dim":
			*c = "#333333"
		}
	}
}
