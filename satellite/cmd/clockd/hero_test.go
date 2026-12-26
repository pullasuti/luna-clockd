package main

import (
	"bytes"
	"errors"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	esphome "github.com/ygelfand/go-esphome-device"
	"github.com/ygelfand/go-esphome-device/api"

	"lenovo-satellite/internal/alarms"
	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/hw"
	"lenovo-satellite/internal/output"
)

// logBuf is a log that can be read back (lines come from several goroutines).
type logBuf struct {
	mu   sync.Mutex
	text bytes.Buffer
}

func (l *logBuf) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.Write(p)
}

func (l *logBuf) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.text.String()
}

// heroDaemon is a Dot (or a clock) as the front page's code needs it: the
// status daemon's parts plus what a turn and the buttons touch (the output,
// the player, the Home Assistant entities, the alarm list and its button view,
// the savers), with its log at Info level kept in a buffer. It returns the
// daemon's directory too: nothing of an exchange may end up in a file there.
func heroDaemon(t *testing.T, k board.Kind) (*daemon, *webBackend, *logBuf, string) {
	t.Helper()
	dir := t.TempDir()
	cfg, err := config.Load(filepath.Join(dir, "config.json"))
	if err != nil {
		t.Fatal(err)
	}
	buf := &logBuf{}
	log := slog.New(slog.NewTextHandler(buf, nil))
	d := &daemon{log: log, cfg: cfg, statePath: filepath.Join(dir, "state.json"),
		face: &face{kind: k}, board: k, sat: &esphome.VoiceSatellite{}, player: &esphome.MediaPlayer{},
		wx: &weather{log: log, cfg: cfg}, out: output.New(log)}
	d.amb = &ambient{d: d}
	d.freqs = newFreqStats()
	d.tk = newTimeKeeper(log, cfg, d.statePath)
	d.night = newNightCtl(d)
	d.night.sun = &sunInfo{log: log}
	d.dnd = newDNDCtl(d)
	d.initSavers()
	d.music.apply = func(g float32) { d.out.SetGroupGain("media", g) } // as main.go
	d.alarms = newAlarmCtl(d, filepath.Join(dir, "alarms.json"))
	d.alarmUI = newAlarmUI(d)
	d.buildPeripherals()
	return d, &webBackend{d: d, tk: d.tk}, buf, dir
}

// voiceTurn runs a voice turn's events as Home Assistant sends them: the wake word
// starts it, STT_END brings what was heard, INTENT_END and TTS_START what was
// answered; then it ends. begin is how long before now the turn started.
func (d *daemon) voiceTurn(phrase, heard, answered string, begin time.Duration) {
	d.mu.Lock()
	d.st, d.turnStarted = stListening, time.Now().Add(-begin)
	d.exchangeBegin(phrase)
	d.mu.Unlock()
	ev := func(kind esphome.VoiceEvent, data map[string]string) {
		d.onPipelineEvent(esphome.PipelineEvent{Type: kind, Data: data})
	}
	if heard != "" {
		ev(api.VoiceAssistantEvent_VOICE_ASSISTANT_STT_END, map[string]string{"text": heard})
	}
	if answered != "" {
		ev(api.VoiceAssistantEvent_VOICE_ASSISTANT_INTENT_END, map[string]string{"text": answered, "continue_conversation": "0"})
		ev(api.VoiceAssistantEvent_VOICE_ASSISTANT_TTS_START, map[string]string{"text": answered})
	}
	d.endTurn()
}

// filesWith walks dir and lists the files that contain any of the texts.
func filesWith(dir string, texts ...string) []string {
	var found []string
	fs.WalkDir(os.DirFS(dir), ".", func(p string, e fs.DirEntry, err error) error {
		if err != nil || e.IsDir() {
			return nil
		}
		b, _ := fs.ReadFile(os.DirFS(dir), p)
		for _, t := range texts {
			if strings.Contains(string(b), t) {
				found = append(found, p)
				break
			}
		}
		return nil
	})
	return found
}

// The last exchange: a Dot keeps what was heard and what was answered from the
// pipeline events, with the turn's duration, in memory only: not in the Info
// log, not in any file. The clock keeps nothing.
func TestExchangeKept(t *testing.T) {
	for _, k := range []board.Kind{board.Biscuit, board.Luna} {
		d, b, buf, dir := heroDaemon(t, k)
		// mid-turn the running turn's texts are the page's (Dot only), no exchange yet
		d.mu.Lock()
		d.st, d.turnStarted = stListening, time.Now().Add(-time.Second)
		d.exchangeBegin("Okay Nabu")
		d.mu.Unlock()
		d.onPipelineEvent(esphome.PipelineEvent{Type: api.VoiceAssistantEvent_VOICE_ASSISTANT_STT_END,
			Data: map[string]string{"text": "  turn off the kitchen lights "}})
		s := b.Status()
		if _, has := s["exchange"]; has {
			t.Errorf("%v: an exchange while the turn runs: %v", k, s["exchange"])
		}
		if phrase, _ := s["turn_phrase"].(string); phrase != map[bool]string{true: "Okay Nabu", false: ""}[k == board.Biscuit] {
			t.Errorf("%v: turn_phrase %q mid-turn", k, phrase)
		}
		if _, has := s["turn_text"]; k == board.Biscuit && (has && s["turn_text"] != "") {
			t.Errorf("%v: turn_text %v before the answer", k, s["turn_text"])
		}
		d.onPipelineEvent(esphome.PipelineEvent{Type: api.VoiceAssistantEvent_VOICE_ASSISTANT_INTENT_END,
			Data: map[string]string{"text": "Turned off the light.", "continue_conversation": "0"}})
		if k == board.Biscuit {
			if s := b.Status(); s["turn_text"] != "Turned off the light." {
				t.Errorf("the running turn's answer %v", s["turn_text"])
			}
		} else if _, has := b.Status()["turn_text"]; has {
			t.Error("the clock's status has turn_text")
		}
		// the same text again (TTS_START) changes nothing
		d.onPipelineEvent(esphome.PipelineEvent{Type: api.VoiceAssistantEvent_VOICE_ASSISTANT_TTS_START,
			Data: map[string]string{"text": "Turned off the light."}})
		d.endTurn()
		time.Sleep(50 * time.Millisecond)
		s = b.Status()
		if phrase, _ := s["turn_phrase"].(string); phrase != "" {
			t.Errorf("%v: turn_phrase %q after the turn", k, phrase)
		}
		ex, _ := s["exchange"].(map[string]any)
		if k == board.Luna {
			if ex != nil {
				t.Errorf("the clock keeps an exchange: %v", ex)
			}
		} else {
			if ex == nil {
				t.Fatalf("no exchange in the status: %v", s)
			}
			if ex["heard"] != "turn off the kitchen lights" || ex["answer"] != "Turned off the light." {
				t.Errorf("heard %q, answered %q", ex["heard"], ex["answer"])
			}
			if dur, _ := ex["duration"].(float64); dur < 0.9 || dur > 3 {
				t.Errorf("the turn's duration %v s (it started a second before its end)", ex["duration"])
			}
			if age, _ := ex["age"].(float64); age < 0 || age > 5 {
				t.Errorf("age %v", ex["age"])
			}
		}
		// a late event of the ended turn, and a turn without texts, leave the last one
		d.onPipelineEvent(esphome.PipelineEvent{Type: api.VoiceAssistantEvent_VOICE_ASSISTANT_INTENT_END,
			Data: map[string]string{"text": "late answer"}})
		d.voiceTurn("", "", "", time.Second)
		if k == board.Biscuit {
			if ex := b.Status()["exchange"].(map[string]any); ex["answer"] != "Turned off the light." || ex["heard"] != "turn off the kitchen lights" {
				t.Errorf("the last exchange changed: %v", ex)
			}
		} else if b.Status()["exchange"] != nil {
			t.Error("the clock keeps an exchange after a turn")
		}
		// neither text is in the Info log of the Dot (the clock's log line is as
		// before: it carries the texts) nor in a file
		if k == board.Biscuit {
			if l := buf.String(); strings.Contains(l, "kitchen") || strings.Contains(l, "Turned off") || strings.Contains(l, "late answer") {
				t.Errorf("%v: the texts are in the Info log:\n%s", k, l)
			} else if !strings.Contains(l, "STT_END") || !strings.Contains(l, "30 chars") {
				t.Errorf("%v: the pipeline line is gone or does not tell the length:\n%s", k, l)
			}
		}
		if files := filesWith(dir, "kitchen", "Turned off", "late answer"); len(files) > 0 {
			t.Errorf("%v: the texts are in %v", k, files)
		}
		// a cancelled turn keeps what was heard, without an answer
		d.voiceTurn("Okay Nabu", "stop the music", "", 2*time.Second)
		if k == board.Biscuit {
			ex := b.Status()["exchange"].(map[string]any)
			if ex["heard"] != "stop the music" || ex["answer"] != "" {
				t.Errorf("a cancelled turn: %v", ex)
			}
		}
	}
}

// A long text is cut; the texts are trimmed.
func TestExchangeCut(t *testing.T) {
	d, b, _, _ := heroDaemon(t, board.Biscuit)
	long := strings.Repeat("a", maxExchangeRunes+50)
	d.voiceTurn("", " "+strings.Repeat("ö", maxExchangeRunes+10)+" ", long, time.Second)
	ex := b.Status()["exchange"].(map[string]any)
	if heard, _ := ex["heard"].(string); len([]rune(heard)) != maxExchangeRunes+1 || !strings.HasSuffix(heard, "…") {
		t.Errorf("heard: %d runes", len([]rune(heard)))
	}
	if answer, _ := ex["answer"].(string); len([]rune(answer)) != maxExchangeRunes+1 {
		t.Errorf("answer: %d runes", len([]rune(answer)))
	}
}

// The setting: on by default, a file from before it loads on; off, nothing is
// kept at all, and switching it off forgets what was kept through the page's
// own save (ApplyConfig).
func TestExchangeSettingOff(t *testing.T) {
	if !config.Defaults().Voice.ShowExchange {
		t.Error("the default is off")
	}
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	if err := os.WriteFile(path, []byte(`{"wake_words":["okay_nabu"]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if st, err := config.Load(path); err != nil || !st.Get().Voice.ShowExchange {
		t.Errorf("a file from before the setting: on %v (%v)", st.Get().Voice.ShowExchange, err)
	}
	d, b, buf, dir := heroDaemon(t, board.Biscuit)
	d.cfg.Update(func(c *config.Config) { c.Voice.ShowExchange = false })
	d.voiceTurn("Okay Nabu", "what's the weather in Oulu", "Sunny, five degrees.", 4*time.Second)
	s := b.Status()
	if _, has := s["exchange"]; has {
		t.Errorf("off: an exchange in the status: %v", s["exchange"])
	}
	if s["turn_text"] != "" {
		t.Errorf("off: turn_text %q", s["turn_text"])
	}
	if !d.exLast.At.IsZero() || d.exHeard != "" || d.exAnswer != "" {
		t.Errorf("off: texts kept: %+v %q %q", d.exLast, d.exHeard, d.exAnswer)
	}
	if l := buf.String(); strings.Contains(l, "Oulu") || strings.Contains(l, "five degrees") {
		t.Errorf("the texts are in the Info log:\n%s", l)
	}
	if files := filesWith(dir, "Oulu", "five degrees"); len(files) > 0 {
		t.Errorf("the texts are in %v", files)
	}
	if phrase, _ := s["turn_phrase"].(string); phrase != "" {
		t.Errorf("turn_phrase after the turn: %q", phrase)
	}
	// the setting off through the page's save forgets a kept exchange at once
	r := newProfileRig(t)
	r.d.board = board.Biscuit
	r.d.music.apply = func(g float32) { r.d.out.SetGroupGain("media", g) }
	r.d.voiceTurn("Okay Nabu", "turn on the lamp", "Turned on the lamp.", time.Second)
	hero := func() map[string]any { s := map[string]any{}; r.d.heroStatus(s, time.Now()); return s }
	if hero()["exchange"] == nil {
		t.Fatal("the rig's Dot keeps no exchange")
	}
	c := r.d.cfg.Get()
	c.Voice.ShowExchange = false
	if err := r.b.ApplyConfig(c); err != nil {
		t.Fatal(err)
	}
	if _, has := hero()["exchange"]; has || !r.d.exLast.At.IsZero() {
		t.Errorf("the save with the setting off left the exchange: %v", r.d.exLast)
	}
	if st := r.d.cfg.Get(); st.Voice.ShowExchange || !strings.Contains(fileOf(t, r.d.cfg.Path), `"show_exchange": false`) {
		t.Errorf("the file does not tell the setting off: %+v", st.Voice)
	}
	// and back on: the setting is saved, nothing comes back
	c.Voice.ShowExchange = true
	if err := r.b.ApplyConfig(c); err != nil {
		t.Fatal(err)
	}
	if _, has := hero()["exchange"]; has {
		t.Error("an exchange came back with the setting")
	}
}

func fileOf(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

// The status fields of the hero are the Dot's; the clock's status has none of
// them but "timers", and each is there only when there is something to tell.
func TestHeroStatusPerBoard(t *testing.T) {
	for _, k := range []board.Kind{board.Biscuit, board.Luna} {
		d, b, _, _ := heroDaemon(t, k)
		s := b.Status()
		for _, key := range []string{"speaking", "turn_phrase", "turn_text", "rescue"} {
			if _, has := s[key]; has != (k == board.Biscuit) {
				t.Errorf("%v: %s in the status %v", k, key, has)
			}
		}
		for _, key := range []string{"timers", "next_alarm", "exchange", "ringing"} {
			if _, has := s[key]; has {
				t.Errorf("%v: %s in the status with nothing to tell: %v", k, key, s[key])
			}
		}
		// timers: started, updated, counting down from the event, cancelled: the
		// same list on both boards (the clock's front page shows the chips too)
		on := api.VoiceAssistantTimerEvent_VOICE_ASSISTANT_TIMER_STARTED
		up := api.VoiceAssistantTimerEvent_VOICE_ASSISTANT_TIMER_UPDATED
		off := api.VoiceAssistantTimerEvent_VOICE_ASSISTANT_TIMER_CANCELLED
		d.timerEvent(esphome.TimerEvent{Type: on, TimerID: "t1", Name: "Pasta", TotalSeconds: 300, SecondsLeft: 300}, time.Now().Add(-90*time.Second))
		d.timerEvent(esphome.TimerEvent{Type: up, TimerID: "t2", Name: "", TotalSeconds: 60, SecondsLeft: 10}, time.Now().Add(-12*time.Second)) // over already
		timers, _ := b.Status()["timers"].([]map[string]any)
		if len(timers) != 1 || timers[0]["id"] != "t1" || timers[0]["name"] != "Pasta" || timers[0]["total"] != uint32(300) {
			t.Fatalf("%v: timers %v", k, timers)
		}
		if left := timers[0]["left"]; left != int64(210) {
			t.Errorf("%v: Pasta has %v s left (300 said 90 s ago)", k, left)
		}
		d.onTimer(esphome.TimerEvent{Type: off, TimerID: "t1"})
		if _, has := b.Status()["timers"]; has {
			t.Errorf("%v: a cancelled timer is still listed", k)
		}
		if k == board.Luna {
			continue
		}
		if s["rescue"] != false || s["speaking"] != false {
			t.Errorf("rescue %v, speaking %v", s["rescue"], s["speaking"])
		}
		// the next alarm: its local time and label; none with every alarm off
		if err := d.alarms.Set(alarms.List{{ID: "a", Time: "07:00", Days: []int{0, 1, 2, 3, 4, 5, 6}, On: true, Label: "Work"}}); err != nil {
			t.Fatal(err)
		}
		n, _ := b.Status()["next_alarm"].(map[string]any)
		if n == nil || n["label"] != "Work" || !strings.HasSuffix(n["local"].(string), " 07:00") {
			t.Errorf("next_alarm %v", n)
		}
		if err := d.setAlarmsOff(true); err != nil {
			t.Fatal(err)
		}
		if _, has := b.Status()["next_alarm"]; has {
			t.Error("a next alarm with every alarm off")
		}
		// what rings: a timer or an alarm
		d.mu.Lock()
		d.alarm, d.alarmID = &output.Voice{}, ""
		d.mu.Unlock()
		if b.Status()["ringing"] != "timer" {
			t.Error("a ringing timer is not told")
		}
		d.mu.Lock()
		d.alarmID = "a"
		d.mu.Unlock()
		if b.Status()["ringing"] != "alarm" {
			t.Error("a ringing alarm is not told")
		}
		d.mu.Lock()
		d.alarm, d.alarmID = nil, ""
		d.mu.Unlock()
		// rescue mode (the Dot's -rescue) is told
		d.rescue = true
		if b.Status()["rescue"] != true {
			t.Error("rescue mode is not told")
		}
	}
}

// The page's remote presses the Dot's buttons through the key handler: a
// volume step is the button's (+-5 %), and the action button does what it does
// (stop what plays; a turn by hand when nothing does).
func TestRemoteButtons(t *testing.T) {
	d, b, _, _ := heroDaemon(t, board.Biscuit)
	d.setVolume(0.5)
	if err := b.Action("volume_up", 0); err != nil {
		t.Fatal(err)
	}
	if v := d.player.Volume(); v != 0.55 {
		t.Errorf("volume up from the page: %v", v)
	}
	if err := b.Action("volume_down", 0); err != nil {
		t.Fatal(err)
	}
	if v := d.player.Volume(); v != 0.5 {
		t.Errorf("volume down from the page: %v", v)
	}
	// the keypad's press and release: the same step
	d.onKey(hw.KeyEvent{Code: hw.KeyVolumeUp, Value: 1})
	d.onKey(hw.KeyEvent{Code: hw.KeyVolumeUp, Value: 0})
	if v := d.player.Volume(); v != 0.55 {
		t.Errorf("volume up from the key: %v", v)
	}
	d.onKey(hw.KeyEvent{Code: hw.KeyVolumeDown, Value: 1})
	d.onKey(hw.KeyEvent{Code: hw.KeyVolumeDown, Value: 0})
	if v := d.player.Volume(); v != 0.5 {
		t.Errorf("volume down from the key: %v", v)
	}
	// a press and release leave nothing down (the combos read these)
	d.mu.Lock()
	down := d.volUpDown || d.volDnDown || d.resetAction || d.resetVolDn || d.stockVolDn || !d.playDown.IsZero()
	d.mu.Unlock()
	if down {
		t.Error("a button is still down after the page's press")
	}
	// the action button stops what plays, as the key does
	playing := func() *output.Voice {
		v := d.out.Play(output.NewBuffer(5), 1, "media")
		d.mu.Lock()
		d.media, d.mediaName, d.mediaSrc = v, "Test answer", "url"
		d.mu.Unlock()
		return v
	}
	v := playing()
	if err := b.Action("action_button", 0); err != nil {
		t.Fatal(err)
	}
	d.mu.Lock()
	stopped := d.media == nil
	d.mu.Unlock()
	if !stopped {
		t.Error("the action button from the page left the media playing")
	}
	d.out.Stop(v)
	v = playing()
	d.onKey(hw.KeyEvent{Code: hw.KeyPlay, Value: 1})
	d.onKey(hw.KeyEvent{Code: hw.KeyPlay, Value: 0})
	d.mu.Lock()
	stopped = d.media == nil
	d.mu.Unlock()
	if !stopped {
		t.Error("the action key left the media playing")
	}
	d.out.Stop(v)
	// nothing playing, Home Assistant away: the button asks for a turn, which
	// is refused with the error cue, exactly as the key's is
	d.mu.Lock()
	d.hw.errorUntil = time.Time{}
	d.mu.Unlock()
	if err := b.Action("action_button", 0); err != nil {
		t.Fatal(err)
	}
	var errAt bool
	for range 50 { // the turn starts on its own goroutine (startTurn)
		time.Sleep(20 * time.Millisecond)
		d.mu.Lock()
		errAt = !d.hw.errorUntil.IsZero()
		d.mu.Unlock()
		if errAt {
			break
		}
	}
	if !errAt {
		t.Error("the action button from the page did not ask for a turn (no error cue without Home Assistant)")
	}
	// an unknown action is still refused
	if err := b.Action("volume_sideways", 0); err == nil {
		t.Error("an unknown action was taken")
	}
}

// The spoken texts stay out of the Info log on both devices: their length stands in.
func TestPipelineLogDataHidesTexts(t *testing.T) {
	for _, k := range []board.Kind{board.Luna, board.Biscuit, board.Donut} {
		d := &daemon{board: k, log: slog.New(slog.NewTextHandler(&bytes.Buffer{}, nil))}
		got := d.pipelineLogData(esphome.PipelineEvent{Type: api.VoiceAssistantEvent_VOICE_ASSISTANT_STT_END,
			Data: map[string]string{"text": "turn off the kitchen lights"}})
		if got["text"] != "27 chars" {
			t.Errorf("%v: text logged as %q", k, got["text"])
		}
		got = d.pipelineLogData(esphome.PipelineEvent{Type: api.VoiceAssistantEvent_VOICE_ASSISTANT_INTENT_END,
			Data: map[string]string{"speech": "[warm] It is one o'clock.", "continue_conversation": "1", "conversation_id": "01M9"}})
		if got["speech"] != "25 chars" || got["continue_conversation"] != "1" || got["conversation_id"] != "01M9" {
			t.Errorf("%v: INTENT_END logged as %v", k, got)
		}
		in := map[string]string{"url": "x"}
		if got := d.pipelineLogData(esphome.PipelineEvent{Type: api.VoiceAssistantEvent_VOICE_ASSISTANT_TTS_END, Data: in}); got["url"] != "x" {
			t.Errorf("%v: data without a text changed: %v", k, got)
		}
	}
}

// A failed answer (nothing played) ends the conversation instead of listening
// again; an answer over the API (no buffer) or one that played continues.
func TestUnheardAnswer(t *testing.T) {
	if unheard(nil) {
		t.Error("an answer over the API counts as unheard")
	}
	b := output.NewBuffer(5)
	b.Close(errors.New("500 Internal Server Error"))
	if !unheard(b) {
		t.Error("an answer that played nothing is not unheard")
	}
	b = output.NewBuffer(5)
	b.Write(make([]float32, 480))
	b.Close(nil)
	if unheard(b) {
		t.Error("an answer that played counts as unheard")
	}
}

// voice.log_texts puts the texts back into the Info log, as they came.
func TestPipelineLogDataOptIn(t *testing.T) {
	d := statusDaemon(t, board.Luna)
	d.cfg.Update(func(c *config.Config) { c.Voice.LogTexts = true })
	in := map[string]string{"text": "turn off the kitchen lights"}
	if got := d.pipelineLogData(esphome.PipelineEvent{Type: api.VoiceAssistantEvent_VOICE_ASSISTANT_STT_END, Data: in}); got["text"] != "turn off the kitchen lights" {
		t.Errorf("opted in: %v", got)
	}
	d.cfg.Update(func(c *config.Config) { c.Voice.LogTexts = false })
	if got := d.pipelineLogData(esphome.PipelineEvent{Type: api.VoiceAssistantEvent_VOICE_ASSISTANT_STT_END, Data: in}); got["text"] != "27 chars" {
		t.Errorf("opted out again: %v", got)
	}
}
