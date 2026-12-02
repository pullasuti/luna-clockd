// Package notices carries clockd's license texts inside the binary: the
// update package can't hold them (clocks from 1.0.0 on refuse any path their
// package format doesn't know), so they travel in clockd itself. The web UI
// serves them at /licenses.txt (footer: Licenses), `clockd -licenses` prints
// them, and every release also has them as a file beside the package.
//
// Sources: licenses/ (clockd's own LICENSE copy, the helpers' and models'
// texts with README.txt saying which file is which) and THIRD_PARTY_LICENSES
// (the Go modules, from tools/licenses/gen.sh). release-check's licenses step
// keeps both current.
package notices

import (
	"embed"
	"io/fs"
	"sort"
	"strings"
)

//go:embed THIRD_PARTY_LICENSES licenses/*.txt
var files embed.FS

// Text is every notice in one plain text: clockd's license, then where each
// shipped part comes from, the Go modules' texts and the other parts' texts.
func Text() string {
	var b strings.Builder
	rule := strings.Repeat("=", 80) + "\n"
	add := func(title, name string) {
		data, err := files.ReadFile(name)
		if err != nil {
			return
		}
		b.WriteString(rule + title + "\n" + rule + "\n")
		b.Write(data)
		if len(data) > 0 && data[len(data)-1] != '\n' {
			b.WriteByte('\n')
		}
		b.WriteByte('\n')
	}
	b.WriteString("clockd: license notices\n\nclockd is free software under the GNU General Public License, version 3 or\n" +
		"later (the first text below). It includes and ships the third-party parts\n" +
		"listed below, each under its own license. The source of clockd and of the\n" +
		"GPL helpers is offered beside every release.\n\n")
	add("clockd: GPL-3.0-or-later", "licenses/clockd-LICENSE.txt")
	add("What ships, where it comes from (licenses/README.txt)", "licenses/README.txt")
	add("Go modules compiled into clockd (THIRD_PARTY_LICENSES)", "THIRD_PARTY_LICENSES")
	names, _ := fs.Glob(files, "licenses/*.txt")
	sort.Strings(names)
	for _, n := range names {
		if n == "licenses/README.txt" || n == "licenses/clockd-LICENSE.txt" {
			continue
		}
		add(strings.TrimPrefix(n, "licenses/"), n)
	}
	return b.String()
}
