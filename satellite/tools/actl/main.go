// actl: the mixer controls of a sound card without amixer (the Echo Dot 2's
// image ships alsa-lib only): list, get and set through the control ioctls
// (internal/alsactl). A helper build for the Dot, like btinit; the clock has
// amixer and does not need it.
//
//	actl [-c N]                     every control of card N (default 0): number, type,
//	                                channels, access, name, range or items, current value
//	actl [-c N] get NAME [NAME...]  the current values (enumerated: item names)
//	actl [-c N] set NAME VALUE      an integer, an item name (On/Off for a switch), or
//	                                hex bytes (no separators) for a BYTES control
package main

import (
	"encoding/hex"
	"flag"
	"fmt"
	"os"
	"strconv"
	"strings"

	"lenovo-satellite/internal/alsactl"
)

func main() {
	card := flag.Int("c", 0, "sound card")
	flag.Parse()
	m, err := alsactl.Open(*card)
	if err != nil {
		die(err)
	}
	defer m.Close()
	args := flag.Args()
	switch {
	case len(args) == 0:
		cs, err := m.Controls()
		if err != nil {
			die(err)
		}
		for _, c := range cs {
			fmt.Printf("%s = %s\n", c, value(m, c))
		}
	case args[0] == "get" && len(args) > 1:
		for _, n := range args[1:] {
			c, err := m.Find(n)
			if err != nil {
				die(err)
			}
			fmt.Printf("%s = %s\n", c, value(m, c))
		}
	case args[0] == "set" && len(args) == 3:
		if err := set(m, args[1], args[2]); err != nil {
			die(err)
		}
		c, err := m.Find(args[1])
		if err == nil {
			fmt.Printf("%s = %s\n", c, value(m, c))
		}
	default:
		fmt.Fprintf(os.Stderr, "usage: actl [-c N] | get NAME... | set NAME VALUE\n")
		os.Exit(2)
	}
}

// value is the control's current value as text ("" when it cannot be read).
func value(m *alsactl.Mixer, c alsactl.Control) string {
	if c.Access&alsactl.AccessRead == 0 {
		return ""
	}
	if c.Type == alsactl.TypeBytes {
		b, err := m.GetBytes(c)
		if err != nil {
			return "(" + err.Error() + ")"
		}
		return hex.EncodeToString(b)
	}
	v, err := m.Get(c)
	if err != nil {
		return "(" + err.Error() + ")"
	}
	if c.Type == alsactl.TypeEnumerated && len(v) > 0 && v[0] >= 0 && int(v[0]) < len(c.Items) {
		return c.Items[v[0]]
	}
	var s []string
	for _, x := range v {
		s = append(s, strconv.FormatInt(x, 10))
	}
	return strings.Join(s, ",")
}

func set(m *alsactl.Mixer, name, v string) error {
	c, err := m.Find(name)
	if err != nil {
		return err
	}
	if c.Type == alsactl.TypeBytes {
		b, err := hex.DecodeString(strings.ToLower(v))
		if err != nil {
			return fmt.Errorf("%s takes hex bytes: %w", name, err)
		}
		return m.SetBytes(name, b)
	}
	if n, err := strconv.ParseInt(v, 10, 64); err == nil && c.Type != alsactl.TypeEnumerated {
		return m.SetInt(name, n)
	}
	return m.SetEnum(name, v)
}

func die(err error) {
	fmt.Fprintln(os.Stderr, "actl:", err)
	os.Exit(1)
}
