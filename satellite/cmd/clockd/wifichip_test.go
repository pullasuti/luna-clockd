package main

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestWatchWifiChip(t *testing.T) {
	dir := t.TempDir()
	oldPath, oldWait := wlan0Path, wifiChipWait
	t.Cleanup(func() { wlan0Path, wifiChipWait = oldPath, oldWait })
	wlan0Path, wifiChipWait = filepath.Join(dir, "wlan0"), 0

	var buf bytes.Buffer
	watchWifiChip(context.Background(), slog.New(slog.NewTextHandler(&buf, nil)))
	if !strings.Contains(buf.String(), "Wi-Fi chip not detected") || wifiChipPresent() {
		t.Fatalf("no wlan0: log %q", buf.String())
	}
	buf.Reset()
	os.WriteFile(wlan0Path, nil, 0o600)
	wifiChipWait = time.Hour
	watchWifiChip(context.Background(), slog.New(slog.NewTextHandler(&buf, nil)))
	if buf.Len() != 0 || !wifiChipPresent() {
		t.Fatalf("wlan0 there: log %q", buf.String())
	}
}
