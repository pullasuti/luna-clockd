package main

import (
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	esphome "github.com/ygelfand/go-esphome-device"

	"lenovo-satellite/internal/hw"
)

// The Echo Dot 2's front page, the "hero" (docs/halo-hero.md): the Dot seen
// from above with its light ring and buttons that work as a remote, the "now"
// line, chips (the timers, the next alarm, what plays) and the last voice
// exchange. This file is clockd's side of it: the button presses of the page
// (pressButton) and what /api/status tells the page beyond the ring
// (heroStatus). The clock's page has no hero, so its status has none of these
// keys and it keeps no texts.

// remoteButtons maps the page's remote actions (POST /api/action/<name>) to
// the key they press: the Dot's buttons as the keypad reports them to onKey
// (dotbuttons.go translates its codes into the clock's).
var remoteButtons = map[string]uint16{
	"volume_up": hw.KeyVolumeUp, "volume_down": hw.KeyVolumeDown, "action_button": hw.KeyPlay,
}

// pressButton is a press and release of one of the buttons, from the page's
// remote: the two key events the keypad delivers, through the same handler
// (onKey), so the page's button does exactly what the button does (a volume
// step with its tick, the action button's turn, stop or snooze).
func (d *daemon) pressButton(code uint16) {
	d.onKey(hw.KeyEvent{Code: code, Value: 1})
	d.onKey(hw.KeyEvent{Code: code, Value: 0})
}

// maxExchangeRunes caps a kept text (what was heard, what was answered): the
// page shows a few lines of each, and a long answer is not kept whole.
const maxExchangeRunes = 600

// exchange is a voice turn that ended: what Home Assistant heard (STT_END's
// text) and what it answered (INTENT_END's text, the same as TTS_START's),
// when it ended and how long the turn took from its start. Kept in memory
// only (daemon.exLast): never written to a file, gone when clockd restarts,
// and never in the log at Info (pipelineLogData). With the setting
// voice.show_exchange off (keepsExchange), nothing of it is kept at all.
type exchange struct {
	Heard    string
	Answer   string
	At       time.Time
	Duration time.Duration
}

// keepsExchange reports whether the last exchange is kept: the setting, on the
// Dot (the clock's front page has nowhere to show it, so the clock keeps none).
func (d *daemon) keepsExchange() bool {
	return d.board.Headless() && d.cfg != nil && d.cfg.Get().Voice.ShowExchange
}

// exchangeBegin notes a turn starting (startTurn, d.mu held): phrase is the
// wake word that started it ("" = the action button). The word is the "now"
// line's, whatever the setting says; the texts are the exchange's.
func (d *daemon) exchangeBegin(phrase string) {
	d.exPhrase, d.exHeard, d.exAnswer = phrase, "", ""
}

// exchangeEvent takes a pipeline event of the running turn (onPipelineEvent):
// STT_END's text is what was heard, INTENT_END's or TTS_START's text (the
// same) what was answered. Nothing is kept while the setting is off, and
// nothing of a turn that already ended (a late event).
func (d *daemon) exchangeEvent(e esphome.PipelineEvent) {
	t := e.Data["text"]
	if t == "" || !d.keepsExchange() {
		return
	}
	kind := e.Type.String()
	heard := kind == "VOICE_ASSISTANT_STT_END"
	if !heard && kind != "VOICE_ASSISTANT_INTENT_END" && kind != "VOICE_ASSISTANT_TTS_START" {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.st == stIdle {
		return
	}
	if heard {
		d.exHeard = cutExchange(t)
	} else if d.exAnswer == "" {
		d.exAnswer = cutExchange(t)
	}
}

// exchangeEnd closes the turn (endTurn, d.mu held): what was heard and
// answered becomes the last exchange; a turn without texts (cancelled before
// the speech arrived, refused) leaves the last one as it was.
func (d *daemon) exchangeEnd(now time.Time) {
	if d.exHeard != "" || d.exAnswer != "" {
		d.exLast = exchange{Heard: d.exHeard, Answer: d.exAnswer, At: now, Duration: now.Sub(d.turnStarted)}
	}
	d.exPhrase, d.exHeard, d.exAnswer = "", "", ""
}

// forgetExchange drops the kept texts at once (the setting switched off).
func (d *daemon) forgetExchange() {
	d.mu.Lock()
	d.exLast, d.exHeard, d.exAnswer = exchange{}, "", ""
	d.mu.Unlock()
}

// cutExchange trims a text and caps it at maxExchangeRunes.
func cutExchange(t string) string {
	t = strings.TrimSpace(t)
	if r := []rune(t); len(r) > maxExchangeRunes {
		return string(r[:maxExchangeRunes]) + "…"
	}
	return t
}

// pipelineLogData is a pipeline event's data for the Info log. The spoken
// texts are not logged at Info, on the clock or the Dot: STT_END's "text"
// (what was said) and INTENT_END's "speech" (the answer; Home Assistant sends
// it there, not as "text": the answers were in the log until 2026-12-08).
// Their length stands in, as TTS_START's always did (with -v they are).
// What was said stays out of a log that support asks for, unless the user
// asks for it: voice.log_texts ("Log what was said and answered").
func (d *daemon) pipelineLogData(e esphome.PipelineEvent) map[string]string {
	if d.cfg != nil && d.cfg.Get().Voice.LogTexts {
		return e.Data
	}
	var data map[string]string
	for _, k := range pipelineTextKeys {
		t, ok := e.Data[k]
		if !ok || t == "" {
			continue
		}
		if data == nil {
			data = make(map[string]string, len(e.Data))
			for k, v := range e.Data {
				data[k] = v
			}
		}
		data[k] = strconv.Itoa(utf8.RuneCountInString(t)) + " chars"
		d.log.Debug("pipeline", "event", strings.TrimPrefix(e.Type.String(), "VOICE_ASSISTANT_"), k, t)
	}
	if data == nil {
		return e.Data
	}
	return data
}

// pipelineTextKeys are the pipeline data keys that carry spoken text.
var pipelineTextKeys = []string{"text", "speech"}

// voiceTimer is a timer Home Assistant runs for this speaker, from its timer
// events (onTimer): started and updated with the seconds left, cancelled or
// finished (which rings, onTimer). Left is what the last event said, at At.
type voiceTimer struct {
	ID          string
	Name        string
	Total, Left uint32
	At          time.Time
}

// timerEvent keeps the list the front page's chips show (the ringing on
// FINISHED is onTimer's): a started or updated timer with its seconds left,
// a cancelled or finished one out, and any whose time is up.
func (d *daemon) timerEvent(t esphome.TimerEvent, now time.Time) {
	kind := t.Type.String()
	d.mu.Lock()
	defer d.mu.Unlock()
	var kept []voiceTimer
	for _, x := range d.timers {
		if x.ID != t.TimerID && now.Sub(x.At) < time.Duration(x.Left)*time.Second {
			kept = append(kept, x)
		}
	}
	if (kind == "VOICE_ASSISTANT_TIMER_STARTED" || kind == "VOICE_ASSISTANT_TIMER_UPDATED") && t.SecondsLeft > 0 {
		kept = append(kept, voiceTimer{ID: t.TimerID, Name: t.Name, Total: t.TotalSeconds, Left: t.SecondsLeft, At: now})
	}
	d.timers = kept
}

// timersStatus is the "timers" key of /api/status, the same list on both
// boards (the clock's front page and the Dot's hero chips, heroStatus): the
// running voice timers with their seconds left at now, counted on from the
// last event; nil when none runs.
func (d *daemon) timersStatus(now time.Time) []map[string]any {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.timersLocked(now)
}

// timersLocked is timersStatus with d.mu held: whole seconds, as the events
// say them, so a page's own count-down carries the number on from the event.
func (d *daemon) timersLocked(now time.Time) []map[string]any {
	var timers []map[string]any
	for _, t := range d.timers {
		if gone := int64(now.Sub(t.At) / time.Second); gone < int64(t.Left) {
			timers = append(timers, map[string]any{"id": t.ID, "name": t.Name, "total": t.Total, "left": int64(t.Left) - gone})
		}
	}
	return timers
}

// timerLeft is the soonest running voice timer's time left at now (ok = false:
// none, or Display.TimerOnFace off): what the face's small digits show in
// place of the temperature (face.go), from the same list. The face loop asks
// every pass: nothing is read or allocated while no timer runs.
func (d *daemon) timerLeft(now time.Time) (time.Duration, bool) {
	d.mu.Lock()
	var best time.Duration
	ok := false
	for _, t := range d.timers {
		if left := timerRemaining(t, now); left > 0 && (!ok || left < best) {
			best, ok = left, true
		}
	}
	d.mu.Unlock()
	if !ok || !d.cfg.Get().Display.TimerOnFace {
		return 0, false
	}
	return best, true
}

// timerTotal is the full length of the timer timerLeft counts (the soonest
// running one), for the weekday bar (display.timer_tick "bar"); 0 = none or
// unknown.
func (d *daemon) timerTotal(now time.Time) time.Duration {
	d.mu.Lock()
	defer d.mu.Unlock()
	var best, total time.Duration
	ok := false
	for _, t := range d.timers {
		if left := timerRemaining(t, now); left > 0 && (!ok || left < best) {
			best, total, ok = left, time.Duration(t.Total)*time.Second, true
		}
	}
	return total
}

// timerRemaining is a timer's time left at now: what its last event said,
// less the time since (negative: its time is up).
func timerRemaining(t voiceTimer, now time.Time) time.Duration {
	return time.Duration(t.Left)*time.Second - now.Sub(t.At)
}

// heroStatus adds what the Dot's front page shows beyond the ring; of these
// keys the clock's status has only "timers" (webui.go Status, both boards).
// The running turn (speaking: the answer plays, thinking before that;
// turn_phrase: the wake word that started it; turn_text: the answer so far,
// kept only with the exchange setting), what rings (a timer or an alarm),
// the timers, the next alarm and the last exchange. None of a kind: no key.
func (d *daemon) heroStatus(s map[string]any, now time.Time) {
	d.mu.Lock()
	speaking, phrase, text := d.speaking, d.exPhrase, d.exAnswer
	timers := d.timersLocked(now)
	if d.alarm != nil {
		kind := "timer" // the wake word or a button stops it
		if d.alarmID != "" {
			kind = "alarm" // a button snoozes it
		}
		s["ringing"] = kind
	}
	last, has := d.exLast, !d.exLast.At.IsZero()
	d.mu.Unlock()
	s["speaking"], s["turn_phrase"], s["turn_text"] = speaking, phrase, text
	s["rescue"] = d.rescue
	if timers != nil {
		s["timers"] = timers
	}
	if d.alarms != nil {
		if at, a, ok := d.alarms.Next(now); ok {
			s["next_alarm"] = map[string]any{"local": at.Format("2006-01-02 15:04"), "label": a.Label}
		}
	}
	if has && d.keepsExchange() {
		s["exchange"] = map[string]any{"heard": last.Heard, "answer": last.Answer,
			"age": now.Sub(last.At).Seconds(), "duration": last.Duration.Seconds()}
	}
}
