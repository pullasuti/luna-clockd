package main

import (
	"context"
	"log/slog"
	"math"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"
	"github.com/ygelfand/go-esphome-device/api"
	"google.golang.org/protobuf/proto"

	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/haapi"
)

// weatherIcons maps Home Assistant weather conditions to clock-face icons.
var weatherIcons = map[string][]string{
	"sunny":           {"sun"},
	"clear-night":     {"sun"},
	"partlycloudy":    {"sun", "cloudy"},
	"cloudy":          {"cloudy"},
	"fog":             {"fog"},
	"rainy":           {"rain"},
	"pouring":         {"rain", "cloudy"},
	"lightning":       {"thunder"},
	"lightning-rainy": {"thunder", "rain"},
	"snowy":           {"snow"},
	"snowy-rainy":     {"snow", "rain"},
	"hail":            {"snow", "rain"},
	"windy":           {"wind"},
	"windy-variant":   {"wind", "cloudy"},
	"exceptional":     {"warning"},
}

// weatherView is what the clock face shows.
type weatherView struct {
	Valid     bool
	Temp      int
	Unit      string // "C" or "F"
	HasHumid  bool   // only on a clock with digits for it (weather.humidity)
	Humid     int    // percent
	Icons     []string
	Condition string
	Updated   time.Time
}

// weather subscribes to a user-selected Home Assistant weather entity over the
// ESPHome API: its state (condition) and the temperature / temperature_unit
// attributes. Home Assistant pushes changes; nothing is fetched from the internet.
type weather struct {
	log *slog.Logger
	cfg *config.Store

	humidity bool // the face has digits for it, and the house symbol (the Smart Clock with Alexa): asked for only then

	sel *esphome.Select // "Weather entity" dropdown on the Home Assistant device page
	ha  *haapi.Manager  // lists the weather entities for its options

	mu         sync.Mutex
	opts       []string // the dropdown's options
	conn       *esphome.Conn
	subscribed string // entity the current connection is subscribed to
	condition  string
	temp       float64
	hasTemp    bool
	unit       string
	humid      float64
	hasHumid   bool
	updated    time.Time

	in indoorValues
}

// indoorValues are the two indoor sensors' (config.Display.IndoorTemp and
// IndoorHumidity), as Home Assistant sends them.
type indoorValues struct {
	temp, humid       float64
	hasTemp, hasHumid bool
	unit              string
	subTemp, subHumid string    // the sensors this connection is subscribed to
	updated           time.Time // the last word of either
}

// noneOption stands for "no weather on the clock" in the Home Assistant
// dropdown (a select option can't be empty).
const noneOption = "(none)"

// entitySelect builds the config select, so the weather entity can be picked
// from a dropdown in Home Assistant as well as in the web UI.
func (w *weather) entitySelect() *esphome.Select {
	w.opts = []string{noneOption}
	if cur := w.option(w.entity()); cur != noneOption {
		w.opts = append(w.opts, cur)
	}
	w.sel = &esphome.Select{
		Base:    esphome.Base{ObjectID: "weather_entity", Name: "Weather entity", Category: esphome.CategoryConfig, Icon: "mdi:weather-partly-rainy"},
		Options: slices.Clone(w.opts),
		OnCommand: func(v string) {
			if v == noneOption {
				v = ""
			}
			if err := w.cfg.Update(func(c *config.Config) { c.WeatherEntity = v }); err != nil {
				w.log.Warn("save weather entity", "err", err)
			}
			w.sel.Set(w.option(w.entity()))
			w.subscribe()
		},
	}
	w.sel.Set(w.option(w.entity()))
	return w.sel
}

// option is how the clock's entity id appears in the dropdown.
func (w *weather) option(id string) string {
	if strings.TrimSpace(id) == "" {
		return noneOption
	}
	return id
}

// refreshOptions lists the weather entities from Home Assistant (the HA API
// from the web UI settings) and makes them the dropdown's options.
func (w *weather) refreshOptions() {
	if w.ha == nil || !w.ha.Configured() || w.sel == nil {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	list, err := w.ha.Entities(ctx, "weather")
	if err != nil {
		return // keep the previous options
	}
	opts := []string{noneOption}
	for _, e := range list {
		opts = append(opts, e.ID)
	}
	if cur := w.option(w.entity()); !slices.Contains(opts, cur) {
		opts = append(opts, cur) // a typed-in entity that HA doesn't list stays choosable
	}
	w.mu.Lock()
	w.opts = opts
	w.mu.Unlock()
	w.sel.SetOptions(opts)
}

// saved: the entity was set on the web page. The dropdown shows it; true when
// it was not among the options, and Home Assistant has to reconnect to read
// them again (until then it shows "unknown"). Without the Home Assistant API
// set up on the web page the options are only "(none)" and the entity set.
func (w *weather) saved() (newOptions bool) {
	if w.sel == nil {
		return false
	}
	cur := w.option(w.entity())
	w.mu.Lock()
	if newOptions = !slices.Contains(w.opts, cur); newOptions {
		w.opts = append(slices.Clone(w.opts), cur)
	}
	opts := w.opts
	w.mu.Unlock()
	if newOptions {
		w.sel.SetOptions(opts)
	}
	w.sel.Set(cur)
	return newOptions
}

func (w *weather) entity() string { return strings.TrimSpace(w.cfg.Get().WeatherEntity) }

func (w *weather) Handle(ctx context.Context, c *esphome.Conn, msg proto.Message) error {
	switch m := msg.(type) {
	case *api.SubscribeHomeAssistantStatesRequest:
		w.mu.Lock()
		w.conn, w.subscribed = c, ""
		w.in.subTemp, w.in.subHumid = "", ""
		w.mu.Unlock()
		go w.refreshOptions() // each HA connection re-lists the entities
		w.subscribe()
		w.subscribeIndoors()
	case *api.HomeAssistantStateResponse:
		w.onState(m.GetEntityId(), m.GetAttribute(), m.GetState())
		w.onIndoors(m.GetEntityId(), m.GetAttribute(), m.GetState())
	}
	return nil
}

func (w *weather) ConnClosed(c *esphome.Conn) {
	w.mu.Lock()
	if w.conn == c {
		w.conn, w.subscribed = nil, ""
	}
	w.mu.Unlock()
}

// subscribe asks Home Assistant for the configured entity. Called on connect
// and when the setting changes (Home Assistant accepts new subscriptions at any time).
func (w *weather) subscribe() {
	ent := w.entity()
	w.mu.Lock()
	c := w.conn
	if c == nil || ent == "" || ent == w.subscribed {
		if ent == "" {
			w.condition, w.hasTemp, w.hasHumid = "", false, false
		}
		w.mu.Unlock()
		return
	}
	w.subscribed = ent
	w.condition, w.hasTemp, w.hasHumid, w.unit = "", false, false, ""
	w.mu.Unlock()
	attrs := []string{"", "temperature", "temperature_unit"}
	if w.humidity {
		attrs = append(attrs, "humidity")
	}
	for _, attr := range attrs {
		if err := c.Send(&api.SubscribeHomeAssistantStateResponse{EntityId: ent, Attribute: attr}); err != nil {
			w.log.Warn("weather subscribe", "err", err)
			return
		}
	}
	w.log.Info("weather entity subscribed", "entity", ent)
}

func (w *weather) onState(entity, attr, value string) {
	if entity != w.entity() {
		return // an old subscription
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	switch attr {
	case "":
		w.condition = value
		if value == "unavailable" || value == "unknown" {
			w.condition = ""
		}
		w.log.Info("weather", "condition", value)
	case "temperature":
		v, err := strconv.ParseFloat(value, 64)
		w.temp, w.hasTemp = v, err == nil
	case "temperature_unit":
		w.unit = value
	case "humidity": // an entity without it answers with nothing: the digits stay dark
		v, err := strconv.ParseFloat(value, 64)
		w.humid, w.hasHumid = v, err == nil && v >= 0 && v <= 100
	}
	w.updated = time.Now()
}

// indoorSensors are the configured sensors; none on a clock without the house symbol.
func (w *weather) indoorSensors() (temp, humid string) {
	if !w.humidity {
		return "", ""
	}
	c := w.cfg.Get().Display
	return strings.TrimSpace(c.IndoorTemp), strings.TrimSpace(c.IndoorHumidity)
}

// subscribeIndoors asks Home Assistant for the indoor sensors, on connect and
// when they change, as subscribe does for the weather.
func (w *weather) subscribeIndoors() {
	temp, humid := w.indoorSensors()
	type ask struct{ entity, attr string }
	var asks []ask
	w.mu.Lock()
	c := w.conn
	if temp == "" {
		w.in.hasTemp, w.in.subTemp = false, ""
	} else if c != nil && temp != w.in.subTemp {
		w.in.subTemp, w.in.hasTemp, w.in.unit = temp, false, ""
		asks = append(asks, ask{temp, ""}, ask{temp, "unit_of_measurement"})
	}
	if humid == "" {
		w.in.hasHumid, w.in.subHumid = false, ""
	} else if c != nil && humid != w.in.subHumid {
		w.in.subHumid, w.in.hasHumid = humid, false
		asks = append(asks, ask{humid, ""})
	}
	w.mu.Unlock()
	for _, a := range asks {
		if err := c.Send(&api.SubscribeHomeAssistantStateResponse{EntityId: a.entity, Attribute: a.attr}); err != nil {
			w.log.Warn("indoor sensor subscribe", "err", err)
			return
		}
		if a.attr == "" {
			w.log.Info("indoor sensor subscribed", "entity", a.entity)
		}
	}
}

// onIndoors takes a sensor's value; one that is no number ("unavailable") is none.
func (w *weather) onIndoors(entity, attr, value string) {
	temp, humid := w.indoorSensors()
	if entity == "" || entity != temp && entity != humid {
		return
	}
	v, err := strconv.ParseFloat(value, 64)
	w.mu.Lock()
	defer w.mu.Unlock()
	switch attr {
	case "":
		if entity == temp {
			w.in.temp, w.in.hasTemp = v, err == nil && v > -100 && v < 200 // not "nan" either
		}
		if entity == humid {
			w.in.humid, w.in.hasHumid = v, err == nil && v >= 0 && v <= 100
		}
		w.in.updated = time.Now()
	case "unit_of_measurement":
		if entity == temp {
			w.in.unit = value
		}
	}
}

// indoors is the indoor sensors' view: Valid, Temp and Unit, HasHumid and Humid.
// Home Assistant sends a value only when it changes, and indoors that can take
// long: while connected the last one stands, without a connection for 6 h.
func (w *weather) indoors() weatherView {
	w.mu.Lock()
	defer w.mu.Unlock()
	in := w.in
	v := weatherView{Updated: in.updated}
	if w.conn == nil && time.Since(in.updated) >= 6*time.Hour {
		return v
	}
	if in.hasTemp {
		v.Valid, v.Temp, v.Unit = true, int(math.Round(in.temp)), "C"
		if strings.Contains(strings.ToUpper(in.unit), "F") {
			v.Unit = "F"
		}
	}
	if in.hasHumid {
		v.HasHumid, v.Humid = true, int(math.Round(in.humid))
	}
	return v
}

// With "alternate" the small digits are outdoors for the first part of every
// round, then indoors.
const (
	indoorRound    = 30 // seconds
	indoorOutdoors = 20
)

// showIndoors: whether the small digits are the indoor sensors' now. A side
// without a value is skipped; at night nothing changes on the face by itself.
func showIndoors(mode string, out, in weatherView, night bool, now time.Time) bool {
	switch {
	case mode != config.IndoorAlternate && mode != config.IndoorOnly, !in.Valid && !in.HasHumid:
		return false
	case mode == config.IndoorOnly, !out.Valid && !out.HasHumid:
		return true
	}
	return !night && now.Unix()%indoorRound >= indoorOutdoors
}

func (w *weather) view() weatherView {
	w.mu.Lock()
	defer w.mu.Unlock()
	v := weatherView{Condition: w.condition, Updated: w.updated, Icons: weatherIcons[w.condition]}
	// a value Home Assistant hasn't refreshed for 6 h is not shown
	if w.hasTemp && time.Since(w.updated) < 6*time.Hour {
		v.Valid = true
		v.Temp = int(math.Round(w.temp))
		v.Unit = "C"
		if strings.Contains(strings.ToUpper(w.unit), "F") {
			v.Unit = "F"
		}
	}
	if w.humidity && w.hasHumid && time.Since(w.updated) < 6*time.Hour {
		v.HasHumid, v.Humid = true, int(math.Round(w.humid))
	}
	return v
}
