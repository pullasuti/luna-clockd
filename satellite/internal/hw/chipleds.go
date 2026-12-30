package hw

import (
	"sync"

	"lenovo-satellite/internal/is31"
)

// ChipLEDs drives the five RGB status LEDs of the Smart Clock with Alexa
// through the IS31FL3279 that drives its face too (is31.Chip, one writer
// for both in clockd). LED 1 is the leftmost, on row 4, LED 5 the rightmost,
// on row 0; red, green and blue are columns d, e and f. A channel's value is
// its register's PWM (0-255), as the colour's channels are: nothing scales
// them here.
type ChipLEDs struct {
	chip *is31.Chip

	mu   sync.Mutex
	last [5]RGB
}

// NewChipLEDs is the status LEDs on chip (nil: Set writes nothing).
func NewChipLEDs(chip *is31.Chip) *ChipLEDs { return &ChipLEDs{chip: chip} }

// ledReg is LED i's (0 = the leftmost) register of a channel: 0 red,
// 1 green, 2 blue.
func ledReg(i, channel int) byte { return is31.Reg(4-i, 0xd+channel) }

// Set writes the five LEDs (c[0] = LED 1, the leftmost). The chip writes the
// registers whose value changed. All are written even if one fails; the
// first failure is returned (the chip has logged it).
func (l *ChipLEDs) Set(c [5]RGB) error {
	if l == nil || l.chip == nil {
		return nil
	}
	l.mu.Lock()
	l.last = c
	l.mu.Unlock()
	var err error
	for i, x := range c {
		for ch, v := range [3]byte{x.R, x.G, x.B} {
			if e := l.chip.Set(ledReg(i, ch), v); e != nil && err == nil {
				err = e
			}
		}
	}
	return err
}

// Last is the frame last given to Set (dark before the first, or without the
// chip): the web UI's picture of the bar.
func (l *ChipLEDs) Last() [5]RGB {
	if l == nil {
		return [5]RGB{}
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.last
}

// Classic is the classic palette's colour of the i-th status LED from the
// left (ClassicColours): blue, red, yellow, green, and blue again from the
// fifth on (the Smart Clock with Alexa has five).
func Classic(i int) RGB {
	if i > 3 {
		i = 0
	}
	return ClassicColours[i]
}

// Record keeps c as the LEDs' last colours without writing anything, for a
// board whose status LEDs another driver writes: the Smart Clock with
// Alexa's five, of which Last shows the four 1, 2, 4 and 5 (what the page
// and the API keep).
func (s *StatusLEDs) Record(c [4]RGB) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for i, x := range c {
		s.last[i*3], s.last[i*3+1], s.last[i*3+2] = x.G, x.R, x.B
	}
	s.set = true
}
