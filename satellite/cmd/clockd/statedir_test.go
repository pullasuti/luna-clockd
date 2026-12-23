package main

import (
	"testing"

	"lenovo-satellite/internal/board"
)

func TestDefaultStateDir(t *testing.T) {
	for _, c := range []struct {
		dir   string
		given bool
		kind  board.Kind
		want  string
	}{
		{"/data/local/clockd", false, board.Luna, "/data/local/clockd"},
		{"/data/local/clockd", false, board.Biscuit, "/data/halo"},
		{"/tmp/x", true, board.Biscuit, "/tmp/x"},
		{"/tmp/x", true, board.Luna, "/tmp/x"},
	} {
		if got := defaultStateDir(c.dir, c.given, c.kind); got != c.want {
			t.Errorf("defaultStateDir(%q, %v, %v) = %q, want %q", c.dir, c.given, c.kind, got, c.want)
		}
	}
}
