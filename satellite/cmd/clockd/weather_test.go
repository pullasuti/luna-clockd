package main

import (
	"io"
	"log/slog"
	"path/filepath"
	"slices"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/display"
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

// The indoor sensors: their values, what is no value, and how long one stands.
func TestWeatherIndoors(t *testing.T) {
	cfg, err := config.Load(filepath.Join(t.TempDir(), "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := cfg.Update(func(c *config.Config) {
		c.Display.IndoorTemp, c.Display.IndoorHumidity = "sensor.t", "sensor.h"
	}); err != nil {
		t.Fatal(err)
	}
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	w := &weather{log: log, cfg: cfg, humidity: true}
	if v := w.indoors(); v.Valid || v.HasHumid {
		t.Errorf("before any value: %+v", v)
	}
	w.onIndoors("sensor.t", "", "21.6")
	w.onIndoors("sensor.t", "unit_of_measurement", "°C")
	w.onIndoors("sensor.h", "", "34.4")
	w.onIndoors("sensor.other", "", "99")
	if v := w.indoors(); !v.Valid || v.Temp != 22 || v.Unit != "C" || !v.HasHumid || v.Humid != 34 {
		t.Errorf("indoors %+v", v)
	}
	w.onIndoors("sensor.t", "unit_of_measurement", "°F")
	if v := w.indoors(); v.Unit != "F" {
		t.Errorf("unit %q", v.Unit)
	}
	w.in.updated = time.Now().Add(-7 * time.Hour)
	if v := w.indoors(); v.Valid || v.HasHumid {
		t.Errorf("not connected, 7 h old: %+v", v)
	}
	w.conn = &esphome.Conn{} // connected: no news means no change
	if v := w.indoors(); !v.Valid || !v.HasHumid {
		t.Errorf("connected, 7 h without a change: %+v", v)
	}
	for _, bad := range []string{"", "unavailable", "unknown", "nan", "inf"} {
		w.onIndoors("sensor.t", "", "20")
		w.onIndoors("sensor.h", "", "20")
		w.onIndoors("sensor.t", "", bad)
		w.onIndoors("sensor.h", "", bad)
		if v := w.indoors(); v.Valid || v.HasHumid {
			t.Errorf("%q is shown: %+v", bad, v)
		}
	}
	w = &weather{log: log, cfg: cfg} // a clock without the house symbol
	w.onIndoors("sensor.t", "", "21")
	if v := w.indoors(); v.Valid {
		t.Error("the Essential took an indoor value")
	}
}

func TestShowIndoors(t *testing.T) {
	val, none := weatherView{Valid: true}, weatherView{}
	humid := weatherView{HasHumid: true}
	at := func(sec int64) time.Time { return time.Unix(30*1000+sec, 0) }
	for _, c := range []struct {
		name    string
		mode    string
		out, in weatherView
		night   bool
		sec     int64
		want    bool
	}{
		{"outdoors", "outdoors", val, val, false, 25, false},
		{"outdoors, nothing outdoors", "outdoors", none, val, false, 25, false},
		{"alternate, first 20 s", "alternate", val, val, false, 19, false},
		{"alternate, then 10 s", "alternate", val, val, false, 20, true},
		{"alternate, to the end", "alternate", val, val, false, 29, true},
		{"alternate, only a humidity indoors", "alternate", val, humid, false, 25, true},
		{"alternate at night", "alternate", val, val, true, 25, false},
		{"alternate, no indoor value", "alternate", val, none, false, 25, false},
		{"alternate, no outdoor value", "alternate", none, val, true, 5, true},
		{"indoors", "indoors", val, val, true, 5, true},
		{"indoors without a value", "indoors", val, none, false, 5, false},
		{"an unknown word", "", val, val, false, 25, false},
	} {
		if got := showIndoors(c.mode, c.out, c.in, c.night, at(c.sec)); got != c.want {
			t.Errorf("%s: %v", c.name, got)
		}
	}
}

// A countdown takes the temperature's digits; the house stays only for a humidity.
func TestCountdownHouse(t *testing.T) {
	for _, humid := range []bool{true, false} {
		var fr display.Frame
		putSmall(&fr, weatherView{Valid: true, Temp: 21, Unit: "C", HasHumid: humid, Humid: 35})
		fr.Set("house", true)
		putCountdown(&fr, 5, false)
		ic := display.Icons["house"]
		if got := fr.B[ic.Grid]&ic.Mask != 0; got != humid {
			t.Errorf("humidity %v: house %v", humid, got)
		}
	}
}
