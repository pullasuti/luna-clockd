package main

import (
	"log/slog"
	"os"
	"path/filepath"
)

// cmdLink puts clockd on the shell's PATH: bin/ is in it (our dropbear's
// default PATH), the clockd binary sits one level up, so bin/clockd and
// bin/clockd-tui link to it: `clockd -tui` or just `clockd-tui` from any
// directory (main starts the TUI when called as clockd-tui). Relative links
// follow restart.sh's rename of a new binary. Written once: an existing
// entry (or anything the user put there) is left alone, so no flash write
// per start.
func cmdLink(dir string, log *slog.Logger) {
	bin := filepath.Join(dir, "bin")
	if fi, err := os.Stat(bin); err != nil || !fi.IsDir() {
		return // no helpers installed: nothing has bin/ on PATH
	}
	for _, name := range []string{"clockd", "clockd-tui"} {
		link := filepath.Join(bin, name)
		if _, err := os.Lstat(link); err == nil {
			continue
		}
		if err := os.Symlink("../clockd", link); err != nil {
			log.Warn("bin link", "name", name, "err", err)
			continue
		}
		log.Info("bin/"+name+" linked to clockd", "path", link)
	}
}
