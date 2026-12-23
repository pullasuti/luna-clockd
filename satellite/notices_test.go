package notices

import (
	"io/fs"
	"os"
	"strings"
	"testing"
)

// Every license text in licenses/ and the Go modules' file are in Text, and
// clockd's own copy of the GPL is the repository's LICENSE.
func TestText(t *testing.T) {
	s := Text()
	for _, want := range []string{"GNU GENERAL PUBLIC LICENSE", "Version 3, 29 June 2007",
		"github.com/ygelfand/go-esphome-device", "BusyBox", "Mozilla Public License", "Copyright (c) 2026 Yuri Gelfand"} {
		if !strings.Contains(s, want) {
			t.Errorf("notices lack %q", want)
		}
	}
	ents, err := os.ReadDir("licenses")
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range ents {
		if !strings.HasSuffix(e.Name(), ".txt") {
			continue
		}
		if _, err := fs.Stat(files, "licenses/"+e.Name()); err != nil {
			t.Errorf("licenses/%s not embedded", e.Name())
		}
		if e.Name() != "README.txt" && e.Name() != "clockd-LICENSE.txt" && !strings.Contains(s, "\n"+e.Name()+"\n") {
			t.Errorf("licenses/%s has no section", e.Name())
		}
	}
	a, err := os.ReadFile("../LICENSE")
	if err != nil {
		t.Skip("no ../LICENSE (exported tree layout?)")
	}
	b, _ := files.ReadFile("licenses/clockd-LICENSE.txt")
	if string(a) != string(b) {
		t.Error("licenses/clockd-LICENSE.txt differs from LICENSE: copy it again")
	}
}
