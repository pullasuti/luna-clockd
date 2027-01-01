package main

import (
	"context"
	"fmt"
	"math"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"

	"github.com/ygelfand/go-esphome-device/api"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/hw"
	"lenovo-satellite/internal/output"
)

const keypad = "/dev/input/event0"

// peripherals: buttons, mute switch, status LEDs and night light, plus their
// Home Assistant entities.
type peripherals struct {
	leds         hw.StatusLEDs
	muteSensor   *esphome.BinarySensor
	buttons      *esphome.Event
	nightLight   *esphome.Light
	statusLED    *esphome.Light
	muteSwitch   *esphome.Switch
	wakeSound    *esphome.Switch
	noSpeechBeep *esphome.Switch
	stopWord     *esphome.Switch
	ledBright    *esphome.Number
	loginReq     *esphome.TextSensor // the waiting web login, for approving from HA
	nextAlarm    *esphome.TextSensor // the next clock alarm (timestamp, "" = none)
	alarmRinging *esphome.BinarySensor
	problem      *esphome.BinarySensor // the device's health (health.go)
	alarmStop    *esphome.Button
	alarmSnooze  *esphome.Button
	alarmsOff    *esphome.Switch // all alarms off (vacation); the list stays as it is
	loginOK      *esphome.Button
	restartDev   *esphome.Button
	restartD     *esphome.Button
	socTemp      *esphome.Sensor
	wifiRSSI     *esphome.Sensor
	wifiNet      *esphome.TextSensor
	proximity    *esphome.Sensor
	wakeEv       *esphome.Event
	roomDB       *esphome.Sensor // the room sound level (dBFS) and its switch (roomlevel.go)
	roomSwitch   *esphome.Switch
	soundEv      *esphome.Event // the heard sounds and their switch (soundevents.go)
	soundSwitch  *esphome.Switch
	idleColour   [4]hw.RGB    // what Home Assistant set the status LEDs to
	leds5        *hw.ChipLEDs // the Smart Clock with Alexa's five status LEDs on its LED chip (nil elsewhere, and when the chip did not open)
	speech       speechEnv    // follows the spoken answer for the speaking animation
	errorUntil   time.Time
	nlPulsing    atomic.Bool // the night light is following the voice (restore when done)
	// web UI preview of a state
	previewState int
	previewUntil time.Time
	// the volume cue on the Echo Dot 2's ring: until (zero: none). Set after
	// every change of the speaker volume (setVolume); the clock never reads it
	volumeUntil time.Time
	// a notification from Home Assistant (led_notify)
	notifyUntil  time.Time
	notifyColour [4]hw.RGB
	notifyStyle  string
}

func (d *daemon) buildPeripherals() []esphome.Entity {
	p := &d.hw
	p.muteSensor = &esphome.BinarySensor{Base: esphome.Base{ObjectID: "mic_muted", Name: "Mic muted"}}
	p.buttons = &esphome.Event{
		Base:        esphome.Base{ObjectID: "buttons", Name: "Button"},
		DeviceClass: "button",
		Types:       []string{"play", "alarm", "volume_up", "volume_down"},
	}
	p.nightLight = &esphome.Light{
		Base:                esphome.Base{ObjectID: "night_light", Name: "Night light"},
		SupportedColorModes: []esphome.ColorMode{esphome.ColorModeBrightness},
	}
	p.nightLight.OnCommand = func(s esphome.LightState) {
		level := 0
		if s.On {
			level = int(s.Brightness*254) + 1
		}
		d.setNightLightByHand(level)
	}
	p.statusLED = &esphome.Light{
		// a configuration entity: Home Assistant does not expose those to
		// Assist, which took the status LEDs for room lights ("set the lights
		// in the office") and left them on. Still on the device page.
		Base:                esphome.Base{ObjectID: "status_leds", Name: "Status LEDs", Category: esphome.CategoryConfig},
		SupportedColorModes: []esphome.ColorMode{esphome.ColorModeRGB},
	}
	p.statusLED.OnCommand = func(s esphome.LightState) {
		var c hw.RGB
		if s.On {
			c = hw.RGB{
				R: uint8(s.Red * s.Brightness * 255),
				G: uint8(s.Green * s.Brightness * 255),
				B: uint8(s.Blue * s.Brightness * 255),
			}
		}
		d.mu.Lock()
		p.idleColour = [4]hw.RGB{c, c, c, c}
		d.mu.Unlock()
		p.statusLED.Set(s)
		d.updateLEDs()
	}
	p.muteSwitch = &esphome.Switch{Base: esphome.Base{ObjectID: "mute", Name: "Mute microphone", Icon: "mdi:microphone-off"}}
	p.muteSwitch.OnCommand = func(v bool) { d.setSoftMuted(v) }
	p.wakeSound = &esphome.Switch{Base: esphome.Base{ObjectID: "wake_sound", Name: "Wake sound", Category: esphome.CategoryConfig, Icon: "mdi:bell-ring"}}
	p.wakeSound.OnCommand = func(v bool) {
		d.cfg.Apply(func(c *config.Config) { c.Voice.WakeSound = v }) // its saver writes it, like the volume
		d.syncSettings()
		d.sw.wakeSound.Set(v)
	}
	p.noSpeechBeep = &esphome.Switch{Base: esphome.Base{ObjectID: "no_speech_beep", Name: "Beep when no speech follows", Category: esphome.CategoryConfig, Icon: "mdi:message-alert"}}
	p.noSpeechBeep.OnCommand = func(v bool) {
		d.cfg.Apply(func(c *config.Config) { c.Voice.NoSpeechBeep = v })
		d.syncSettings()
		d.sw.noSpeechBeep.Set(v)
	}
	p.stopWord = &esphome.Switch{Base: esphome.Base{ObjectID: "stop_word", Name: "Stop word", Category: esphome.CategoryConfig, Icon: "mdi:hand-back-left"}}
	p.stopWord.OnCommand = func(v bool) {
		d.cfg.Apply(func(c *config.Config) { c.Voice.StopWord = v })
		d.syncSettings()
		d.sw.stopWord.Set(v)
	}
	p.ledBright = &esphome.Number{Base: esphome.Base{ObjectID: "led_brightness", Name: "LED brightness", Category: esphome.CategoryConfig, Icon: "mdi:brightness-6"},
		Min: 0, Max: 100, Step: 5, Unit: "%", Mode: api.NumberMode_NUMBER_MODE_SLIDER}
	p.ledBright.OnCommand = func(v float32) {
		d.setLEDBrightness(int(v + 0.5))
	}
	// restore the last level (it used to be switched off on every start)
	d.setNightLight(config.LoadState(d.statePath).NightLight)
	p.statusLED.Set(esphome.LightState{On: false, Brightness: 1, ColorMode: esphome.ColorModeRGB, Red: 1, Green: 1, Blue: 1})
	d.syncSettings()
	// web logins can be approved from Home Assistant too
	p.loginReq = &esphome.TextSensor{Base: esphome.Base{ObjectID: "web_login_request", Name: "Web login request",
		Icon: "mdi:account-key", Category: esphome.CategoryDiagnostic}}
	p.loginReq.Set("none")
	p.loginOK = &esphome.Button{Base: esphome.Base{ObjectID: "approve_web_login", Name: "Approve web login",
		Icon: "mdi:account-check", Category: esphome.CategoryConfig}}
	p.loginOK.OnPress = func() {
		if d.auth != nil && d.auth.Approve("home assistant", "") {
			d.log.Info("web login approved from Home Assistant")
		}
	}
	// Wi-Fi and proximity: diagnostics, updated from main (watchWiFi/watchProximity)
	p.wifiRSSI = &esphome.Sensor{Base: esphome.Base{ObjectID: "wifi_signal", Name: "Wi-Fi signal",
		Icon: "mdi:wifi", Category: esphome.CategoryDiagnostic},
		Unit: "dBm", DeviceClass: "signal_strength", StateClass: esphome.StateClassMeasurement, Decimals: 0}
	p.wifiNet = &esphome.TextSensor{Base: esphome.Base{ObjectID: "wifi_network", Name: "Wi-Fi network",
		Icon: "mdi:wifi", Category: esphome.CategoryDiagnostic}}
	p.proximity = &esphome.Sensor{Base: esphome.Base{ObjectID: "proximity", Name: "Proximity",
		Icon: "mdi:hand-front-right", Category: esphome.CategoryDiagnostic},
		StateClass: esphome.StateClassMeasurement, Decimals: 0}

	p.socTemp = &esphome.Sensor{Base: esphome.Base{ObjectID: "soc_temperature", Name: "SoC temperature",
		Icon: "mdi:thermometer", Category: esphome.CategoryDiagnostic},
		Unit: "°C", DeviceClass: "temperature", StateClass: esphome.StateClassMeasurement, Decimals: 1}

	// Restart buttons: the whole clock (kernel restart after a sync;
	// start.sh brings clockd back), or clockd alone (start.sh restarts it).
	p.restartDev = &esphome.Button{Base: esphome.Base{ObjectID: "restart", Name: "Restart",
		Category: esphome.CategoryConfig}, DeviceClass: "restart"}
	p.restartDev.OnPress = func() {
		d.log.Warn("clock restart requested from Home Assistant")
		go func() {
			time.Sleep(500 * time.Millisecond) // let the log line and the API reply out
			// init on these clocks ignores sys.powerctl (and the toolbox command
			// only sets it), so restart through the kernel after a sync
			syscall.Sync()
			if err := syscall.Reboot(syscall.LINUX_REBOOT_CMD_RESTART); err != nil {
				d.log.Error("clock restart failed", "err", err)
			}
		}()
	}
	p.restartD = &esphome.Button{Base: esphome.Base{ObjectID: "restart_clockd", Name: "Restart clockd",
		Icon: "mdi:restart", Category: esphome.CategoryConfig}}
	p.restartD.OnPress = func() {
		d.log.Info("clockd restart requested from Home Assistant")
		if d.restart != nil {
			go func() { time.Sleep(300 * time.Millisecond); d.restart() }()
		}
	}
	// Wake word / stop word detections and near misses, for HA automations and
	// for later "nearest clock answers" (the phrase is the event type; Types are
	// filled in from the installed models when the entities are built).
	p.wakeEv = &esphome.Event{Base: esphome.Base{ObjectID: "wake_word", Name: "Wake word"},
		DeviceClass: "", Types: wakeEventTypes(d)}

	p.nextAlarm = &esphome.TextSensor{Base: esphome.Base{ObjectID: "next_alarm", Name: "Next alarm", Icon: "mdi:alarm"}, DeviceClass: "timestamp"}
	p.alarmRinging = &esphome.BinarySensor{Base: esphome.Base{ObjectID: "alarm_ringing", Name: "Alarm ringing", Icon: "mdi:alarm-bell"}}
	p.alarmRinging.Set(false)
	p.alarmStop = &esphome.Button{Base: esphome.Base{ObjectID: "alarm_stop", Name: "Stop alarm", Icon: "mdi:alarm-off"}}
	p.alarmStop.OnPress = func() {
		if !d.stopAlarm() {
			d.cancelSnooze() // nothing rings: a waiting snooze goes
		}
	}
	p.alarmSnooze = &esphome.Button{Base: esphome.Base{ObjectID: "alarm_snooze", Name: "Snooze alarm", Icon: "mdi:alarm-snooze"}}
	p.alarmSnooze.OnPress = func() { d.snoozeAlarm() }
	// all alarms off (vacation): a control like the mic mute, not a setting
	// (no category), so it is on the device page and Assist can reach it
	p.alarmsOff = &esphome.Switch{Base: esphome.Base{ObjectID: "alarms_off", Name: "All alarms off", Icon: "mdi:alarm-off"}}
	p.alarmsOff.OnCommand = func(v bool) {
		if err := d.setAlarmsOff(v); err != nil {
			d.log.Warn("save state", "err", err)
		}
	}
	if d.alarms != nil {
		p.alarmsOff.Set(d.alarms.allOffOn())
	}
	ents := []esphome.Entity{p.nextAlarm, p.alarmRinging, p.alarmStop, p.alarmSnooze, p.alarmsOff, p.muteSensor, p.buttons, p.nightLight, p.statusLED, p.muteSwitch, p.wakeSound, p.noSpeechBeep, p.stopWord, p.ledBright, p.loginReq, p.loginOK, p.restartDev, p.restartD, p.socTemp, p.wifiRSSI, p.wifiNet, p.proximity, p.wakeEv}
	roomDB, roomSwitch := d.buildRoomLevel() // the room sound level sensor and its switch (roomlevel.go)
	ents = append(ents, roomDB, roomSwitch)
	if !d.board.Headless() {
		// the sound events and their switch (soundevents.go): the clock's
		// package has the helper (arm64 only; the Dot's has none)
		soundEv, soundSwitch := d.buildSoundEvents()
		ents = append(ents, soundEv, soundSwitch)
	}
	p.problem = &esphome.BinarySensor{Base: esphome.Base{ObjectID: "problem", Name: "Problem", Category: esphome.CategoryDiagnostic}, DeviceClass: "problem"}
	ents = append(ents, p.problem)
	if d.board.Headless() {
		// The Echo Dot 2 has no night light, no proximity channel and no
		// thermal zone we know (parts.go): no entities for them, and the
		// fields stay nil, which everything that updates them checks. The
		// clock's list keeps its order.
		ents = slices.DeleteFunc(ents, func(e esphome.Entity) bool {
			return e == esphome.Entity(p.nightLight) || e == esphome.Entity(p.socTemp) || e == esphome.Entity(p.proximity)
		})
		p.nightLight, p.socTemp, p.proximity = nil, nil, nil
	} else if !d.hasNightLight() { // the Smart Clock with Alexa
		ents = slices.DeleteFunc(ents, func(e esphome.Entity) bool { return e == esphome.Entity(p.nightLight) })
		p.nightLight = nil
	}
	if sel := d.ledSpeakStyleEntity(); sel != nil { // the Echo Dot 2's ring: the speaking style (nil without a ring)
		ents = append(ents, sel)
	}
	return ents
}

// The two key readers runButtons picks between; variables for the tests
// (the clock's keypad is never read on a Dot).
var (
	dotButtons   = (*daemon).runDotButtons
	clockButtons = (*daemon).runClockButtons
)

// runButtons reads the keys until ctx ends (retrying if the device goes
// away); the board says which: both Echo Dots read theirs with the Dot's
// reader (the same key codes, each its own mute file; dotbuttons.go), the
// Smart Clock with Alexa polls the GPIOs its kernel exports, with no input
// device for them (irisbuttons.go), the Essential reads its keypad.
func (d *daemon) runButtons(ctx context.Context) {
	switch d.board {
	case board.Biscuit, board.Donut:
		dotButtons(d, ctx) // other keys on other devices (dotbuttons.go)
	case board.Iris:
		d.runIrisButtons(ctx)
	default:
		clockButtons(d, ctx)
	}
}

// runClockButtons is runButtons on the clock: the keypad's mute switch once,
// then its keys.
func (d *daemon) runClockButtons(ctx context.Context) {
	if down, err := hw.KeyDown(keypad, hw.KeyMute); err != nil {
		d.log.Warn("read mute switch", "err", err)
	} else {
		d.setMuted(down)
	}
	for ctx.Err() == nil {
		err := hw.ReadKeys(ctx, keypad, d.onKey)
		if ctx.Err() == nil {
			d.log.Warn("keypad", "err", err)
			time.Sleep(time.Second)
		}
	}
}

func (d *daemon) onKey(e hw.KeyEvent) {
	// A ringing alarm: the alarm button stops it, any other button snoozes it.
	if e.Value == 1 && d.ringingAlarm() != "" {
		if e.Code == hw.KeyAlarm {
			d.hw.buttons.Trigger("alarm")
			d.stopAlarm()
		} else {
			d.snoozeAlarm()
		}
		return
	}
	// right after a snooze, pressing again steps its length (alarm and mute keep
	// their own jobs)
	if e.Value == 1 && e.Code != hw.KeyMute && e.Code != hw.KeyAlarm && d.stepSnooze() {
		return
	}
	if e.Value == 1 && e.Code != hw.KeyMute {
		d.face.wake(10 * time.Second) // any button shows a face that is off for the night
	}
	// The Echo Dot 2's factory reset: action + volume down held (dotreset.go),
	// before anything else the action button does (it approves a waiting web
	// login at 0.7 s, which the hold must not run into)
	if d.board.Headless() && (e.Code == hw.KeyPlay || e.Code == hw.KeyVolumeDown) && d.resetCombo(e) {
		return
	}
	if e.Code == hw.KeyMute {
		if e.Value != 2 {
			d.setMuted(e.Value == 1)
		}
		return
	}
	// While a web login (or the setup page) waits, holding the action button
	// for 0.7 s approves it right away (chime + "good", so you know when to let
	// go). A shorter press does what it always does, on release.
	if e.Code == hw.KeyPlay && d.auth != nil && (d.auth.Pending() || d.setup.confirm.Pending() || d.playHeld()) {
		switch e.Value {
		case 1:
			d.mu.Lock()
			d.playDown = time.Now()
			d.playUsed = false
			pressed := d.playDown
			d.mu.Unlock()
			time.AfterFunc(700*time.Millisecond, func() {
				d.mu.Lock()
				still := d.playDown.Equal(pressed)
				if still {
					d.playUsed = true
				}
				d.mu.Unlock()
				if still && d.setup.confirm.Approve() {
					d.log.Info("setup page confirmed with the button")
					d.out.Play(output.NewSamples(d.chimeWake, 0), 1, "alert")
					d.face.flash("good", 1500*time.Millisecond)
					return
				}
				if still && d.auth.Approve("button", "") {
					d.log.Info("web login approved with the button")
					d.out.Play(output.NewSamples(d.chimeWake, 0), 1, "alert")
					d.face.flash("good", 1500*time.Millisecond)
				}
			})
		case 0:
			d.mu.Lock()
			used := d.playUsed
			d.playDown, d.playUsed = time.Time{}, false
			d.mu.Unlock()
			if !used {
				d.hw.buttons.Trigger("play")
				d.onPlayButton()
			}
		}
		return
	}
	if (e.Code == hw.KeyAlarm || e.Code == hw.KeyVolumeDown) && d.stockCombo(e) {
		return
	}
	if (e.Code == hw.KeyVolumeUp || e.Code == hw.KeyVolumeDown) && d.volCombo(e) {
		return
	}
	if e.Code == hw.KeyAlarm && e.Value == 1 {
		d.hw.buttons.Trigger("alarm")
	}
	if d.alarmUI.key(e) { // the alarm button; volume while alarms are shown
		return
	}
	if e.Value == 0 && (e.Code == hw.KeyVolumeUp || e.Code == hw.KeyVolumeDown) {
		d.stopVolumeRepeat()
		return
	}
	if e.Value != 1 { // act on press; auto-repeat is our own (startVolumeRepeat)
		return
	}
	switch e.Code {
	case hw.KeyVolumeUp:
		d.hw.buttons.Trigger("volume_up")
		d.changeVolume(+0.05)
		d.startVolumeRepeat(+0.05)
	case hw.KeyVolumeDown:
		d.hw.buttons.Trigger("volume_down")
		d.changeVolume(-0.05)
		d.startVolumeRepeat(-0.05)
	case hw.KeyPlay:
		d.hw.buttons.Trigger("play")
		d.onPlayButton()
	}
}

// volCombo: both volume buttons held together for 5 s turn the setup hotspot
// on or off. Pressing the second one undoes the first one's volume step; the
// buttons do nothing else until both are released. Reports whether the event
// was used.
func (d *daemon) volCombo(e hw.KeyEvent) bool {
	if e.Value == 2 {
		return false // auto-repeat: ignored by onKey anyway
	}
	d.mu.Lock()
	if e.Code == hw.KeyVolumeUp {
		d.volUpDown = e.Value == 1
	} else {
		d.volDnDown = e.Value == 1
	}
	both, in := d.volUpDown && d.volDnDown, d.comboOn
	switch {
	case both && !in:
		at := time.Now()
		d.comboOn, d.comboAt = true, at
		d.mu.Unlock()
		d.stopVolumeRepeat()
		if e.Code == hw.KeyVolumeUp { // the first one was volume down
			d.changeVolume(+0.05)
		} else {
			d.changeVolume(-0.05)
		}
		time.AfterFunc(5*time.Second, func() {
			d.mu.Lock()
			ok := d.comboAt.Equal(at) && d.volUpDown && d.volDnDown
			d.mu.Unlock()
			if ok && d.setup != nil {
				d.out.Play(output.NewSamples(d.chimeWake, 0), 1, "alert")
				d.setup.Toggle()
			}
		})
		return true
	case in:
		if !d.volUpDown && !d.volDnDown {
			d.comboOn = false
		}
		d.mu.Unlock()
		return true
	}
	d.mu.Unlock()
	return false
}

// playHeld: the action button went down while a login was pending and is
// still held (its release must not trigger a normal press).
func (d *daemon) playHeld() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return !d.playDown.IsZero()
}

// startVolumeRepeat keeps stepping the volume while the button is held:
// after 0.4 s, every 150 ms, until release (or 5 s, in case a release is lost).
func (d *daemon) startVolumeRepeat(step float32) {
	d.stopVolumeRepeat()
	stop := make(chan struct{})
	d.mu.Lock()
	d.volStop = stop
	d.mu.Unlock()
	go func() {
		select {
		case <-stop:
			return
		case <-time.After(400 * time.Millisecond):
		}
		t := time.NewTicker(150 * time.Millisecond)
		defer t.Stop()
		limit := time.After(5 * time.Second)
		for {
			select {
			case <-stop:
				return
			case <-limit:
				return
			case <-t.C:
				d.changeVolume(step)
			}
		}
	}()
}

func (d *daemon) stopVolumeRepeat() {
	d.mu.Lock()
	if d.volStop != nil {
		close(d.volStop)
		d.volStop = nil
	}
	d.mu.Unlock()
}

// haDown: Home Assistant has been disconnected for over 30 s (short
// reconnects and restarts don't count).
func (d *daemon) haDown() bool {
	if d.sat == nil {
		return false
	}
	up := d.sat.Subscribed() // outside d.mu: the library calls back into code that takes it
	d.mu.Lock()
	defer d.mu.Unlock()
	if up || d.haSeen.IsZero() {
		d.haSeen = time.Now()
		return false
	}
	return time.Since(d.haSeen) > 30*time.Second
}

// syncSettings publishes config values to their Home Assistant entities.
func (d *daemon) syncSettings() {
	c := d.cfg.Get()
	d.hw.wakeSound.Set(c.Voice.WakeSound)
	d.hw.noSpeechBeep.Set(c.Voice.NoSpeechBeep)
	d.hw.stopWord.Set(c.Voice.StopWord)
	d.hw.ledBright.Set(float32(c.LEDs.Brightness))
	d.syncChime()
	d.syncSpeakStyle()
	d.syncRoomLevel()   // the room sound level's switch follows voice.room_level
	d.syncSoundEvents() // and the sound events' voice.sound_events
}

// setMuted follows the hardware mute switch.
func (d *daemon) setMuted(m bool) {
	d.mu.Lock()
	was := d.hwMuted
	d.hwMuted = m
	d.mu.Unlock()
	if m != was {
		d.log.Info("mic mute switch", "muted", m)
	}
	d.applyMute()
}

// setSoftMuted is the web UI / Home Assistant mute. The hardware switch always
// wins: while it is on, the mic stays muted whatever this says. The mute
// counts at once; its saver writes it 2 s after the last change (an automation
// toggling it every second is one write per window).
func (d *daemon) setSoftMuted(m bool) {
	d.mu.Lock()
	was := d.softMuted
	d.softMuted = m
	d.mu.Unlock()
	if m != was {
		d.log.Info("software mic mute", "muted", m)
		d.sw.mute.Set(m)
	}
	d.applyMute()
}

// isMuted reports the effective mute (hardware switch or soft mute).
func (d *daemon) isMuted() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.muted
}

func (d *daemon) applyMute() {
	d.mu.Lock()
	m := d.hwMuted || d.softMuted
	d.muted = m
	soft := d.softMuted
	st := d.st
	d.mu.Unlock()
	d.face.setMuted(m)
	d.hw.muteSensor.Set(m)
	if d.hw.muteSwitch != nil {
		d.hw.muteSwitch.Set(soft)
	}
	if m && st == stListening {
		d.sat.StopTurn()
		d.endTurn()
	}
	d.updateLEDs()
}

// The settings Home Assistant sends as a stream (volume, LED brightness,
// night light) take a new value at once and are written by a saver: this
// long after the last change, and at most this often (flash writes).
const (
	saveDebounce = 2 * time.Second
	saveInterval = 10 * time.Minute
)

// initSavers builds the three (the daemon's fields are nil until then).
func (d *daemon) initSavers() {
	d.volSaver = newSaver(saveDebounce, saveInterval, d.saveVolume)
	d.ledSaver = newSaver(saveDebounce, saveInterval, func(_ int) { // the value is in the config already (Apply)
		if err := d.cfg.Save(); err != nil {
			d.log.Warn("save LED brightness", "err", err)
		}
	})
	d.nlSaver = newSaver(saveDebounce, saveInterval, d.saveNightLight)
	// the schedule's own level (a dark room, the night over) has its own
	// saver: the tick flushes nlSaver before the schedule takes the light
	// over, and that must not flush the schedule's last change too
	d.nlSchedSaver = newSaver(saveDebounce, saveInterval, d.saveNightLight)
	d.sw = newSwitchSavers(d)
}

// switchSavers paces the saves of the Home Assistant switches (mute, wake
// sound, no-speech beep, stop word, all alarms off): each takes effect at once and is
// written by its own saver, 2 s after the last change and at most once per
// window, like the volume. An automation toggling one every second is one
// write per window, not one per toggle, and another switch's change is not
// held by it.
type switchSavers struct {
	mute, alarmsOff, wakeSound, noSpeechBeep, stopWord, roomLevel, soundEvents *saver[bool]

	musicVol *saver[int] // Music Assistant's volume (the Sendspin player's), paced the same
}

func newSwitchSavers(d *daemon) switchSavers {
	saveState := func(set func(*config.State)) {
		if err := config.UpdateState(d.statePath, set); err != nil {
			d.log.Warn("save state", "err", err)
		}
	}
	saveCfg := func(_ bool) { // the value is in the config already (Apply)
		if err := d.cfg.Save(); err != nil {
			d.log.Warn("save settings", "err", err)
		}
	}
	return switchSavers{
		mute: newSaver(saveDebounce, saveInterval, func(_ bool) {
			d.mu.Lock()
			m := d.softMuted
			d.mu.Unlock()
			saveState(func(s *config.State) { s.MicMuted = m })
		}),
		alarmsOff: newSaver(saveDebounce, saveInterval, func(_ bool) {
			if d.alarms == nil {
				return
			}
			off := d.alarms.allOffOn()
			saveState(func(s *config.State) { s.AlarmsOff = off })
		}),
		wakeSound:    newSaver(saveDebounce, saveInterval, saveCfg),
		noSpeechBeep: newSaver(saveDebounce, saveInterval, saveCfg),
		stopWord:     newSaver(saveDebounce, saveInterval, saveCfg),
		roomLevel:    newSaver(saveDebounce, saveInterval, saveCfg),
		soundEvents:  newSaver(saveDebounce, saveInterval, saveCfg),
		musicVol: newSaver(saveDebounce, saveInterval, func(v int) {
			saveState(func(s *config.State) { s.MusicVolume = &v })
		}),
	}
}

// flush writes every switch's waiting change (a shutdown); drop forgets them
// (a factory reset: the old settings must not come back).
func (s switchSavers) flush() {
	s.mute.Flush()
	s.alarmsOff.Flush()
	s.wakeSound.Flush()
	s.noSpeechBeep.Flush()
	s.stopWord.Flush()
	s.roomLevel.Flush()
	s.soundEvents.Flush()
	s.musicVol.Flush()
}

func (s switchSavers) drop() {
	s.mute.Drop()
	s.alarmsOff.Drop()
	s.wakeSound.Drop()
	s.noSpeechBeep.Drop()
	s.stopWord.Drop()
	s.roomLevel.Drop()
	s.soundEvents.Drop()
	s.musicVol.Drop()
}

// flushSavers writes every setting still waiting (a change in its 2 s, or
// one held for its window): clockd does before it exits on a restart, so
// nothing of the last seconds is lost. Nothing is written when nothing waits.
func (d *daemon) flushSavers() {
	d.mu.Lock()
	reset := d.settingsReset
	d.mu.Unlock()
	if reset { // a factory reset: the old settings must not come back
		return
	}
	d.volSaver.Flush()
	d.ledSaver.Flush()
	d.sw.flush()
	d.nlSchedSaver.Flush() // the schedule's level first: a change by hand is the last word
	d.nlSaver.Flush()
}

// setVolume changes the speaker volume; volSaver saves it 2 s after the last
// change, so holding a volume button doesn't write on every step. Every
// change goes through here (the Dot's buttons and the page's keys with their
// tick, the page's slider, Home Assistant's media player, DLNA), so the Dot's
// ring shows the new level (showVolume).
func (d *daemon) setVolume(v float32) {
	v = max(0, min(v, 1))
	d.player.SetVolume(v)
	d.mu.Lock()
	d.vol = v
	d.shushLvl, d.shushOn = 1, false // drops any shush level
	d.out.SetVolume(v)
	d.mu.Unlock()
	d.volSaver.Set(v)
	d.showVolume(time.Now())
}

// showVolume shows the speaker's volume on the Echo Dot 2's ring (ring.go)
// from at until ringVolumeFor after the last change: a second change moves
// the end, so holding a button keeps the gauge on and it follows. The clock
// has no ring display: nothing is kept there.
func (d *daemon) showVolume(at time.Time) {
	if d.ledRing == nil {
		return
	}
	d.mu.Lock()
	d.hw.volumeUntil = at.Add(ringVolumeFor)
	d.mu.Unlock()
	d.ledRing.wake()
}

// saveVolume keeps the volume across restarts.
func (d *daemon) saveVolume(v float32) {
	if err := config.UpdateState(d.statePath, func(s *config.State) { s.Volume = &v }); err != nil {
		d.log.Warn("save volume", "err", err)
	}
}

func (d *daemon) changeVolume(delta float32) {
	v := max(0, min(d.player.Volume()+delta, 1))
	d.setVolume(v)
	d.face.flash(fmt.Sprintf("%3d", int(v*100+0.5)), 1500*time.Millisecond)
	d.out.Play(output.NewSamples(d.chimeTick, 0), 1, "alert")
}

// setLEDBrightness scales the status LEDs (0..100 %) and hands the setting
// to ledSaver, like the volume: Home Assistant sends a slider or an
// automation stepping the number as a stream, and each value used to write
// config.json. The LEDs take the new value at once.
func (d *daemon) setLEDBrightness(pct int) {
	d.cfg.Apply(func(c *config.Config) { c.LEDs.Brightness = pct })
	d.syncSettings()
	d.updateLEDs()
	d.ledSaver.Set(pct)
}

// onPlayButton: stop what is happening, or start a push-to-talk turn.
func (d *daemon) onPlayButton() {
	if d.stopAlarm() {
		return
	}
	d.mu.Lock()
	st, muted, media := d.st, d.muted, d.media
	d.mu.Unlock()
	switch {
	case st != stIdle:
		d.log.Info("turn cancelled by button")
		d.sat.StopTurn()
		d.out.StopGroup("voice")
		d.endTurn()
	case media != nil:
		d.stopMedia()
	case muted:
		d.out.Play(output.NewSamples(d.chimeError, 0), 1, "alert")
	default:
		go d.startTurn("", true)
	}
}

// stopAlarm stops a ringing timer or alarm (an alarm's snooze too); it
// reports whether one was ringing.
func (d *daemon) stopAlarm() bool {
	id := d.ringingAlarm()
	now := time.Now()
	d.mu.Lock()
	d.lastStop = now
	ended := d.alarmEnded
	d.mu.Unlock()
	if !d.stopRinging() {
		// the ring ended by itself a moment ago (the 5-minute limit) and its
		// re-ring may already wait: a stop pressed then still means stop
		if !ended.IsZero() && now.Sub(ended) < endGrace && d.alarms != nil && !d.alarms.snoozed().IsZero() {
			d.alarms.clearSnooze()
			d.log.Info("alarm stopped just as it ended: no ringing again")
			return true
		}
		return false
	}
	if id != "" {
		d.log.Info("alarm stopped")
		d.alarms.clearSnooze()
	}
	return true
}

// endGrace: a stop this close to a ring ending by itself still stops its
// re-ring chain (the user pressed it for the ring they heard).
const endGrace = 5 * time.Second

// cancelSnooze drops a waiting snooze (the alarm itself stays); reports
// whether there was one.
func (d *daemon) cancelSnooze() bool {
	if d.alarms == nil || d.alarms.snoozed().IsZero() {
		return false
	}
	d.alarms.clearSnooze()
	d.log.Info("snooze cancelled")
	return true
}

// setAlarmsOff switches every alarm off (vacation) or back on: the list and
// each alarm's own switch stay as they are. On, a ringing alarm stops too (a
// waiting snooze or re-ring goes with the flag). The flag counts at once;
// its saver writes it (the state file's error is logged there): it counts
// anyway until a restart.
func (d *daemon) setAlarmsOff(on bool) error {
	if d.alarms == nil {
		return nil
	}
	d.alarms.setAllOffMem(on)
	if on {
		d.stopAlarm()
	}
	if d.hw.alarmsOff != nil {
		d.hw.alarmsOff.Set(on)
	}
	d.sw.alarmsOff.Set(on)
	return nil
}

// stopRinging silences the ringing sound and, at once, the spoken clip
// over it (alarmspeech.go); the speech goroutine ends with the sound. Both
// are stopped under d.mu, where a clip about to start checks for the stop:
// after this returns nothing of the ring sounds.
func (d *daemon) stopRinging() bool {
	d.mu.Lock()
	a, s := d.alarm, d.speech
	d.alarm, d.alarmStage, d.speech, d.alarmID = nil, nil, nil, ""
	d.out.Stop(a)
	d.out.Stop(s)
	d.mu.Unlock()
	if a == nil {
		return false
	}
	d.face.setRinging(false)
	d.updateLEDs()
	return true
}

// onStopWord: "stop" silences whatever is sounding, most urgent first.
func (d *daemon) onStopWord() {
	d.log.Info("stop word detected")
	if d.stopAlarm() {
		return
	}
	d.mu.Lock()
	st, media, ann := d.st, d.media, d.announcing
	d.continueReq = false
	if ann {
		d.annCancel = true
	}
	d.mu.Unlock()
	switch {
	case st != stIdle:
		d.sat.StopTurn()
		d.out.StopGroup("voice")
		d.endTurn()
	case ann:
		d.out.StopGroup("voice")
	case media != nil:
		d.stopMedia()
	case d.sendspin != nil && d.sendspin.Playing():
		d.sendspin.Pause()
	}
}

// ledColours renders a config colour (ledPalette on the four LEDs).
func ledColours(spec string) [4]hw.RGB {
	c := ledPalette(spec, 4)
	return [4]hw.RGB{c[0], c[1], c[2], c[3]}
}

// LED states, also the preview indexes used by the web UI.
const (
	ledListening = iota
	ledThinking
	ledSpeaking
	ledMuted
	ledRinging
	ledIdle
	ledError
	ledStock  // the back-to-stock hold (not a web UI preview)
	ledNotify // a notification from Home Assistant (led_notify)
)

// pulse is a slow breathing level (listening), 2 s period. LEDs look bright
// even at low duty, so the wave is squared (gamma) and dips to 3 %.
func pulse(t time.Duration) float64 {
	w := 0.5 - 0.5*math.Cos(2*math.Pi*t.Seconds()/2.0)
	return 0.03 + 0.97*w*w
}

// chase gives each LED a level for a light running back and forth (thinking).
func chase(t time.Duration) [4]float64 {
	const period = 1.2 // seconds for 0 -> 3 -> 0
	ph := math.Mod(t.Seconds(), period) / period
	x := 3 * (1 - math.Abs(2*ph-1)) // triangle wave 0..3..0
	var l [4]float64
	for i := range l {
		l[i] = max(0.08, 1-0.75*math.Abs(float64(i)-x))
	}
	return l
}

// noise is smooth value noise in 0..1 (hash of the integer steps, smoothstep
// between them). The web UI has the same function for its LED preview.
func noise(x float64) float64 {
	i := math.Floor(x)
	f := x - i
	f = f * f * (3 - 2*f)
	a, b := hash01(int64(i)), hash01(int64(i)+1)
	return a + (b-a)*f
}

func hash01(i int64) float64 {
	x := uint32(i) * 2654435761
	x ^= x >> 15
	x *= 2246822519
	x ^= x >> 13
	return float64(x) / 4294967295
}

// voice is a speech-like loudness envelope: syllables at ~5 Hz with some
// faster flicker, and short gaps between "words".
func voice(t float64) float64 {
	v := 0.65*noise(t*5.3) + 0.35*noise(t*11.7+17)
	v = max(0, min(1, (v-0.2)/0.6))
	if noise(t*0.9+3) < 0.3 { // a pause between words
		v *= 0.15
	}
	return v
}

// speak gives each LED a level while speaking: the middle two follow the voice,
// the outer two follow it a moment later and weaker, so pulses spread outwards.
func speak(t time.Duration) [4]float64 {
	s := t.Seconds()
	mid, out := voice(s), voice(s-0.09)
	return [4]float64{0.06 + 0.6*out, 0.06 + 0.94*mid, 0.06 + 0.94*mid, 0.06 + 0.6*out}
}

// speakLevels is the speaking frame's four levels: the real answer when it
// is playing (the level taken where the sound reaches the speaker), the
// imitation while waiting for it. The clock's four LEDs and the Echo Dot 2's
// ring take the same frame.
func (d *daemon) speakLevels(now time.Duration) [4]float64 {
	t := time.Now()
	return d.hw.speech.frame(d.out.Busy("voice"), d.out.Level("voice", t.Add(-40*time.Millisecond), t), speak(now))
}

// speechEnv turns the loudness of the spoken answer into LED levels. The
// level is taken where the sound reaches the speaker, so the LEDs move with
// what is heard. A slowly falling peak works as automatic gain: syllables
// stand out whether the voice is loud or soft.
type speechEnv struct {
	mu     sync.Mutex // updateLEDs also runs outside the LED loop
	peakDB float64
	level  float64
	hist   [3]float64 // previous levels, for the outer LEDs' delay
	active bool
}

// frame returns the LED levels while speaking: from the answer's loudness when
// it is playing (playing=true), otherwise the imitation (fallback).
func (e *speechEnv) frame(playing bool, rms float32, fallback [4]float64) [4]float64 {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !playing {
		e.active = false
		return fallback
	}
	return e.step(rms)
}

// step takes the loudest RMS (0-1) of the last LED frame and returns the
// four LED levels, the outer pair a couple of frames behind.
func (e *speechEnv) step(rms float32) [4]float64 {
	db := 20 * math.Log10(float64(rms)+1e-9)
	if !e.active {
		e.peakDB, e.active = max(db, -45), true
	}
	e.peakDB = max(db, e.peakDB-0.1, -45) // falls ~2.5 dB/s; never below -45 dBFS (hiss stays dark)
	// Tuned offline against a speech-like track: middle
	// LEDs well below full most of the time, brighter on strong syllables.
	v := max(0, min(1, (db-(e.peakDB-45))/45))
	v = math.Pow(v, 3.5) // only the stronger syllables come close to full
	if v > e.level {
		e.level = 0.6*e.level + 0.4*v // soft onsets
	} else {
		e.level = 0.55*e.level + 0.45*v // and a short tail
	}
	copy(e.hist[1:], e.hist[:2])
	e.hist[0] = e.level
	// the outer LEDs only join in on the stronger parts, a moment later, so
	// pulses spread outwards instead of all four peaking together
	// (user tuning on the real clock: centre toned down, sides as in v0.39.1)
	mid, out := e.level, max(0, (e.hist[2]-0.45)/0.55)
	return [4]float64{0.06 + 0.5*out, 0.06 + 0.59*mid, 0.06 + 0.59*mid, 0.06 + 0.5*out}
}

// runLEDs animates the status LEDs (writes only happen when a frame changes).
// The Echo Dot 2 has no status LEDs: its ring has a loop of its own (ring.go).
// The Smart Clock with Alexa has five, on the chip that drives its face
// (is31.Chip, one writer for both): the same loop, the frame on five LEDs
// (setLEDs); without the chip, which the daemon opened, nothing runs.
func (d *daemon) runLEDs(ctx context.Context) {
	switch {
	case d.board.Headless():
		d.runRing(ctx)
		return
	case d.board == board.Iris && d.hw.leds5 == nil:
		d.log.Info("status LEDs: no LED chip on this device", "board", d.board)
		return
	}
	t := time.NewTicker(40 * time.Millisecond)
	defer t.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-t.C:
			d.updateLEDs()
		}
	}
}

func (d *daemon) ledState() int {
	s, _ := d.ledStateAt(time.Now())
	return s
}

// ledStateAt is ledState at now, with the time the state ends by itself
// (zero: until something else changes it): a preview, an error flash and a
// notification expire. The Echo Dot 2's ring reads the same states (ring.go).
func (d *daemon) ledStateAt(now time.Time) (int, time.Time) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if s, until, ok := d.ledStateOver(now); ok {
		return s, until
	}
	return d.ledStateUnder(now)
}

// ledStateOver is the part of ledState over the mute, with d.mu held: the
// preview, the stock hold, an error flash, a ringing alarm, a voice turn and
// a notification. shown is false when none of them is on.
func (d *daemon) ledStateOver(now time.Time) (state int, until time.Time, shown bool) {
	return d.ledStateChain(now, nil)
}

// ledStateChain is ledStateOver leaving out the states skip names (nil:
// none): the Echo Dot 2's ring passes the states its setting switches off, so
// the ring shows what it would if that state were not on. A preview comes
// first and is never skipped: it was asked for.
func (d *daemon) ledStateChain(now time.Time, skip func(int) bool) (state int, until time.Time, shown bool) {
	if now.Before(d.hw.previewUntil) {
		return d.hw.previewState, d.hw.previewUntil, true
	}
	for _, c := range []struct {
		state int
		on    bool
		until time.Time
	}{
		{ledStock, !d.stockAt.IsZero(), time.Time{}},
		{ledError, now.Before(d.hw.errorUntil), d.hw.errorUntil},
		{ledRinging, d.alarm != nil, time.Time{}},
		{ledListening, d.st == stListening, time.Time{}},
		{ledThinking, d.st == stResponding && !d.speaking, time.Time{}},
		{ledSpeaking, d.st == stResponding && d.speaking, time.Time{}},
		{ledNotify, now.Before(d.hw.notifyUntil), d.hw.notifyUntil}, // under alarms and voice turns, over the idle colours
	} {
		if c.on && (skip == nil || !skip(c.state)) {
			return c.state, c.until, true
		}
	}
	return 0, time.Time{}, false
}

// ledStateUnder is the rest of ledState with d.mu held: muted, else idle.
func (d *daemon) ledStateUnder(now time.Time) (int, time.Time) {
	if d.muted {
		return ledMuted, time.Time{}
	}
	return ledIdle, time.Time{}
}

// previewLEDs shows one state's LEDs (with animation) for ledPreviewFor. The
// clock's LEDs know the first five states; the Echo Dot 2's ring its own too
// (previewableLEDs).
func (d *daemon) previewLEDs(state int) { d.previewLEDsFor(state, ledPreviewFor) }

// previewLEDsFor is previewLEDs for a time of its own (identify: seconds,
// not the web UI's 3 s). Only states that do not time their animation from
// the preview's length (ring.go ringPreview: error, lost, volume) belong
// here; the rest draw from the clock.
func (d *daemon) previewLEDsFor(state int, dur time.Duration) {
	d.mu.Lock()
	if !d.board.Headless() {
		state = max(ledListening, min(state, ledRinging))
	}
	d.hw.previewState = state
	d.hw.previewUntil = time.Now().Add(dur)
	d.mu.Unlock()
	d.ledRing.wake() // the Dot's ring has no ticker; nothing on the clock
}

// ledPreviewFor is how long a preview of an LED state lasts.
const ledPreviewFor = 3 * time.Second

// previewableLEDs reports whether led_preview may show state i: the five the
// clock's LEDs and the ring share, and on the Echo Dot 2 the ring's own that
// the "Light ring" card has a row for (ring.go).
func (d *daemon) previewableLEDs(i int) bool {
	if i >= ledListening && i <= ledRinging {
		return true
	}
	return d.board.Headless() && (i == ledError || i == ledSetup || i == ledLost || i == ledVolume)
}

// updateLEDs shows the assistant state on the status LEDs: the state's frame
// (ledFrame) on this device's LEDs, at the LED brightness (ledColors,
// setLEDs). Called straight after state changes too: on the Echo Dot 2 it
// only wakes the ring's loop, which draws in its own time; on the Smart
// Clock with Alexa without its LED chip it does nothing (runLEDs said so
// once).
func (d *daemon) updateLEDs() {
	if d.board.Headless() {
		d.ledRing.wake()
		return
	}
	if d.board == board.Iris && d.hw.leds5 == nil {
		return
	}
	state := d.ledState()
	d.mu.Lock()
	idle := d.hw.idleColour
	d.mu.Unlock()
	lc := d.cfg.Get().LEDs
	now := time.Duration(time.Now().UnixNano())
	fr := d.ledFrame(state, now, lc, idle)
	if state != ledRinging && (state != ledSpeaking || !lc.Animate || !lc.SpeakNightLight) {
		d.endNightLightPulse()
	}
	d.setLEDs(ledColors(fr, state, lc, ledsN(d.board)))
}

// ledFrame is the status LEDs' frame for a state at now: the state's colour
// and, for the animated states, the animation's levels (the speaking ones
// come from the answer's loudness: speakLevels; the night light follows
// them there).
func (d *daemon) ledFrame(state int, now time.Duration, lc config.LEDs, idle [4]hw.RGB) ledFrame {
	switch state {
	case ledError:
		return oneColour("#ff0000")
	case ledStock:
		// warm amber, one more LED every 3 s
		return ledFrame{spec: "#ff8000", lit: 1 + int(d.stockHeld()/(3*time.Second))}
	case ledRinging:
		// blink 0.5 s on / 0.5 s off at full brightness: it has to be noticed
		if (now/(500*time.Millisecond))%2 == 0 {
			return oneColour(lc.Ringing)
		}
		return thatColour([4]hw.RGB{})
	case ledListening:
		fr := oneColour(lc.Listening)
		if lc.Animate {
			fr.levels = spread(pulse(now))
		}
		return fr
	case ledThinking:
		fr := oneColour(lc.Thinking)
		if lc.Animate {
			fr.levels = chase(now)
		}
		return fr
	case ledSpeaking:
		fr := oneColour(lc.Responding)
		if lc.Animate {
			fr.levels = d.speakLevels(now)
			if lc.SpeakNightLight {
				d.pulseNightLight((fr.levels[1] + fr.levels[2]) / 2)
			}
		}
		return fr
	case ledNotify:
		return thatColour(d.notifyFrame(now))
	case ledMuted:
		if lc.Muted == "" {
			return thatColour(idle)
		}
		return oneColour(lc.Muted)
	}
	return thatColour(idle)
}

// Night light pulse while speaking: up to nlPulseDepth steps (of 255) above
// its own level, following the voice; gentler during the night schedule and
// never from off at night. The hardware is written directly, so Home
// Assistant's state and any fade keep their intended level.
const (
	nlPulseDepth      = 110
	nlPulseDepthNight = 35
)

func (d *daemon) pulseNightLight(v float64) {
	if !d.hasNightLight() {
		return
	}
	base := d.nightLevel()
	depth := nlPulseDepth
	if d.night != nil {
		if night, _ := d.night.State(); night {
			if base == 0 {
				d.endNightLightPulse()
				return
			}
			depth = nlPulseDepthNight
		}
	}
	v = max(0, min(v, 1))
	// near full brightness there is no room above: the pulse moves down so it
	// still spans its whole depth (at 255 it swings between 145 and 255)
	lo := min(base, 255-depth)
	if err := d.writeNightLight(lo + int(math.Round(float64(depth)*v))); err == nil {
		d.hw.nlPulsing.Store(true)
	}
}

func (d *daemon) endNightLightPulse() {
	if !d.hw.nlPulsing.Swap(false) {
		return
	}
	d.writeNightLight(d.nightLevel())
}

// notifyFrame is the notification's LED frame at time now (its style
// applied). Kept out of updateLEDs' switch: a "c, style :=" there declared a
// new c and wrote a dark frame (v1.6.4-1.6.14).
func (d *daemon) notifyFrame(now time.Duration) [4]hw.RGB {
	d.mu.Lock()
	c, style := d.hw.notifyColour, d.hw.notifyStyle
	d.mu.Unlock()
	switch style {
	case "blink":
		if (now/(500*time.Millisecond))%2 != 0 {
			c = [4]hw.RGB{}
		}
	case "solid":
	default: // pulse
		f := pulse(now)
		for i := range c {
			c[i] = c[i].Scale(f)
		}
	}
	return c
}

// notifyNames are the colour names led_notify takes besides #rrggbb.
var notifyNames = map[string]string{
	"red": "#ff0000", "orange": "#ff6000", "yellow": "#ffc000", "green": "#00ff00",
	"cyan": "#00ffff", "blue": "#0000ff", "purple": "#a000ff", "pink": "#ff40a0", "white": "#ffffff",
}

// notifyLEDs shows a colour on the status LEDs for secs seconds (Home
// Assistant's led_notify; 0 = 10 s, at most an hour): style "pulse" (also
// ""), "blink" or "solid". Alarms and voice turns show over it.
func (d *daemon) notifyLEDs(colour string, secs int, style string) error {
	colour = strings.ToLower(strings.TrimSpace(colour))
	if n, ok := notifyNames[colour]; ok {
		colour = n
	}
	var r, g, b uint8
	if n, err := fmt.Sscanf(colour, "#%02x%02x%02x", &r, &g, &b); err != nil || n != 3 || len(colour) != 7 {
		return fmt.Errorf("color %q: a name (red, orange, yellow, green, cyan, blue, purple, pink, white) or #rrggbb", colour)
	}
	switch style = strings.ToLower(strings.TrimSpace(style)); style {
	case "", "pulse", "blink", "solid":
	default:
		return fmt.Errorf("style %q: pulse, blink or solid", style)
	}
	if secs <= 0 {
		secs = 10
	}
	secs = min(secs, 3600)
	x := hw.RGB{R: r, G: g, B: b}
	d.mu.Lock()
	d.hw.notifyColour, d.hw.notifyStyle = [4]hw.RGB{x, x, x, x}, style
	d.hw.notifyUntil = time.Now().Add(time.Duration(secs) * time.Second)
	d.mu.Unlock()
	d.ledRing.wake() // the Dot's ring has no ticker; nothing on the clock
	d.log.Info("LED notification", "color", colour, "seconds", secs, "style", style)
	return nil
}

// clearLEDNotify ends a notification (led_clear); reports whether one showed.
func (d *daemon) clearLEDNotify() bool {
	d.mu.Lock()
	on := time.Now().Before(d.hw.notifyUntil)
	d.hw.notifyUntil = time.Time{}
	d.mu.Unlock()
	d.ledRing.wake() // the Dot's ring has no ticker; nothing on the clock
	return on
}

// flashError shows red on the status LEDs for a second.
func (d *daemon) flashError() {
	d.mu.Lock()
	d.hw.errorUntil = time.Now().Add(time.Second)
	d.mu.Unlock()
	d.updateLEDs()
	time.AfterFunc(1100*time.Millisecond, d.updateLEDs)
}

// wakeEventTypes is what the wake word event may report: each installed model's
// id and phrase (detection), plus near misses and the stop word.
func wakeEventTypes(d *daemon) []string {
	var ts []string
	for _, m := range d.allModels {
		ts = append(ts, m.ID, m.ID+"_near")
	}
	return append(ts, "stop", "stop_near")
}

// reportWake sends a detection (near = a near miss) to Home Assistant.
func (d *daemon) reportWake(id string, near bool) {
	if d.hw.wakeEv == nil {
		return
	}
	t := id
	if near {
		t += "_near"
	}
	ev := d.hw.wakeEv
	d.haSend(func() { ev.Trigger(t) }) // called from the mic goroutine
}
