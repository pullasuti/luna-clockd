package main

import (
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"testing"
)

func TestCmdLink(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	dir := t.TempDir()
	cmdLink(dir, log) // no bin/: nothing made
	if _, err := os.Lstat(filepath.Join(dir, "bin")); err == nil {
		t.Fatal("made bin/")
	}
	os.Mkdir(filepath.Join(dir, "bin"), 0o755)
	os.WriteFile(filepath.Join(dir, "clockd"), []byte("x"), 0o755)
	cmdLink(dir, log)
	if b, err := os.ReadFile(filepath.Join(dir, "bin", "clockd")); err != nil || string(b) != "x" {
		t.Fatalf("link doesn't reach the binary: %q %v", b, err)
	}
	if to, _ := os.Readlink(filepath.Join(dir, "bin", "clockd")); to != "../clockd" {
		t.Fatalf("link target %q", to)
	}
	if to, _ := os.Readlink(filepath.Join(dir, "bin", "clockd-tui")); to != "../clockd" {
		t.Fatalf("clockd-tui link target %q", to)
	}
	cmdLink(dir, log) // again: left as is, no error
	// a file the user put there stays
	dir2 := t.TempDir()
	os.Mkdir(filepath.Join(dir2, "bin"), 0o755)
	os.WriteFile(filepath.Join(dir2, "bin", "clockd"), []byte("mine"), 0o755)
	cmdLink(dir2, log)
	if b, _ := os.ReadFile(filepath.Join(dir2, "bin", "clockd")); string(b) != "mine" {
		t.Fatal("replaced the user's file")
	}
}
