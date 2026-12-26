package config

import (
	"bytes"
	"encoding/json"
	"flag"
	"os"
	"testing"
)

var update = flag.Bool("update", false, "rewrite tools/uimock/config.json")

// The web UI's mock (tools/uimock) serves a copy of the default settings. A
// setting missing there shows on the mock's page as off or empty, so after
// adding or changing one:
//
//	go test ./internal/config -run TestUIMockConfig -update
func TestUIMockConfig(t *testing.T) {
	const path = "../../tools/uimock/config.json"
	want, err := json.MarshalIndent(Defaults(), "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	want = append(want, '\n')
	if *update {
		if err := os.WriteFile(path, want, 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, want) {
		t.Errorf("%s is not today's default settings: go test ./internal/config -run TestUIMockConfig -update", path)
	}
}
