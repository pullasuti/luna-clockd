package main

import (
	"flag"

	"lenovo-satellite/internal/board"
)

// dotStateDir is the Echo Dot 2's program and state directory (halo-run
// starts clockd there with -state; the installer fills it).
const dotStateDir = "/data/halo"

// defaultStateDir: -state as given; without it the device's own directory, so
// `clockd -install FILE` typed on the Dot installs into /data/halo and not into
// the clock's /data/local/clockd (seen on Dot #1: a stray copy there).
func defaultStateDir(dir string, given bool, kind board.Kind) string {
	if !given && kind.Headless() {
		return dotStateDir
	}
	return dir
}

// flagSet reports whether the named flag was given on the command line.
func flagSet(name string) bool {
	set := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == name {
			set = true
		}
	})
	return set
}
