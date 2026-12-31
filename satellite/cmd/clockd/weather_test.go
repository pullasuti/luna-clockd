package main

import (
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"lenovo-satellite/internal/config"
)

// The humidity is the weather entity's, on a clock with digits for it only.
func TestWeatherHumidity(t *testing.T) {
	cfg, err := config.Load(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Update(func(c *config.Config) { c.WeatherEntity = "weather.home" }); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	w := &weather{log: log, cfg: cfg, humidity: true}
	w.onState("weather.home", "temperature", "-0.9")
	if v := w.view(); !v.Valid || v.HasHumid {
		t.Errorf("before any humidity: %+v", v)
	}
	w.onState("weather.home", "humidity", "89.6")
	if v := w.view(); !v.HasHumid || v.Humid != 90 || v.Temp != -1 {
		t.Errorf("89.6 %%: %+v", v)
	}
	for _, bad := range []string{"", "None", "unavailable", "NaN", "-1", "101"} {
		w.onState("weather.home", "humidity", "50")
		w.onState("weather.home", "humidity", bad)
		if v := w.view(); v.HasHumid {
			t.Errorf("humidity %q is shown as %d", bad, v.Humid)
		}
	}
	w.onState("weather.home", "humidity", "50")
	w.onState("weather.other", "humidity", "10") // an old subscription
	if v := w.view(); v.Humid != 50 {
		t.Errorf("another entity's humidity taken: %+v", v)
	}
	w.mu.Lock()
	w.updated = time.Now().Add(-7 * time.Hour)
	w.mu.Unlock()
	if v := w.view(); v.HasHumid || v.Valid {
		t.Errorf("shown 7 h after the last word: %+v", v)
	}

	w = &weather{log: log, cfg: cfg} // a clock without the digits
	w.onState("weather.home", "humidity", "50")
	if v := w.view(); v.HasHumid {
		t.Error("the Essential's face got a humidity")
	}
}

// An entity set on the web page is among the Home Assistant dropdown's
// options, or Home Assistant shows "unknown"; it reads them on a reconnect.
func TestWeatherSavedOnThePage(t *testing.T) {
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg, err := config.Load(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	w := &weather{log: log, cfg: cfg}
	w.entitySelect()
	if !slices.Equal(w.opts, []string{noneOption}) {
		t.Fatalf("nothing set: options %q", w.opts)
	}
	set := func(id string) bool {
		if err := cfg.Update(func(c *config.Config) { c.WeatherEntity = id }); err != nil {
			t.Fatal(err)
		}
		return w.saved()
	}
	if !set("weather.home") || !slices.Equal(w.opts, []string{noneOption, "weather.home"}) {
		t.Fatalf("a new entity: options %q", w.opts)
	}
	if set("weather.home") || set("") {
		t.Fatal("nothing new: no reconnect")
	}
}
