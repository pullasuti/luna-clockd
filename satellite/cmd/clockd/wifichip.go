package main

import (
	"context"
	"log/slog"
	"os"
	"time"
)

// wlan0Path: the Wi-Fi interface; it is missing when the driver found no card
// (a faulty AP6256 Wi-Fi side or its SDIO lines, seen on a user's clock).
var wlan0Path = "/sys/class/net/wlan0"

// wifiChipWait: how long after clockd's start wlan0 may still appear (the
// driver loads during boot; start.sh gives up on it after about 2 minutes).
var wifiChipWait = 2 * time.Minute

func wifiChipPresent() bool {
	_, err := os.Stat(wlan0Path)
	return err == nil
}

// watchWifiChip logs one plain line when wlan0 never appears, instead of
// leaving only udhcpc's and wpa_supplicant's errors to explain it.
func watchWifiChip(ctx context.Context, log *slog.Logger) {
	deadline := time.Now().Add(wifiChipWait)
	for !wifiChipPresent() {
		if time.Now().After(deadline) {
			log.Warn("Wi-Fi chip not detected: no wlan0, the driver did not find the card (see dmesg: dhd/sdio). " +
				"No Wi-Fi and no setup hotspot; Bluetooth then uses the chip's default address (no wlan0 MAC to derive it from)")
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-time.After(2 * time.Second):
		}
	}
}
