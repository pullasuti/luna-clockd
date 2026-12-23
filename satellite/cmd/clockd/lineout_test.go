package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"lenovo-satellite/internal/board"
	"lenovo-satellite/internal/config"
	"lenovo-satellite/internal/output"
)

// The Echo Dot 2's line out: stereo by default; an old file's missing or
// unknown choice loads as stereo; the web API takes "" as stereo, refuses
// what is not a choice, and hands the choice to the playback at once; the
// channel test is the Dot's, and needs something plugged in.
func TestLineOutSetting(t *testing.T) {
	if config.Defaults().LineOut.Channels != config.LineOutStereo {
		t.Errorf("default: %q", config.Defaults().LineOut.Channels)
	}
	for file, want := range map[string]string{
		`{}`:                                 config.LineOutStereo,
		`{"line_out":{"channels":"mono"}}`:   config.LineOutMono,
		`{"line_out":{"channels":"stereo"}}`: config.LineOutStereo,
		`{"line_out":{"channels":"quad"}}`:   config.LineOutStereo,
	} {
		p := filepath.Join(t.TempDir(), "config.json")
		os.WriteFile(p, []byte(file), 0o600)
		s, err := config.Load(p)
		if err != nil {
			t.Fatal(err)
		}
		if got := s.Get().LineOut.Channels; got != want {
			t.Errorf("%s: %q, want %q", file, got, want)
		}
	}

	r := newProfileRig(t)
	for _, c := range []struct {
		in, want string
		mono     bool
	}{{"", config.LineOutStereo, false}, {config.LineOutMono, config.LineOutMono, true}, {config.LineOutStereo, config.LineOutStereo, false}} {
		cf := r.d.cfg.Get()
		cf.LineOut.Channels = c.in
		if err := r.b.ApplyConfig(cf); err != nil {
			t.Fatalf("%q: %v", c.in, err)
		}
		if got := r.d.cfg.Get().LineOut.Channels; got != c.want || r.d.out.JackMono() != c.mono {
			t.Errorf("%q: saved %q, mono %v", c.in, got, r.d.out.JackMono())
		}
	}
	cf := r.d.cfg.Get()
	cf.LineOut.Channels = "quad"
	if err := r.b.ApplyConfig(cf); err == nil || !strings.Contains(err.Error(), "line out") {
		t.Errorf("an unknown choice: %v", err)
	}

	r.d.board = board.Luna
	if err := r.b.Action("line_out_test", 0); err == nil || !strings.Contains(err.Error(), "Echo Dot 2") {
		t.Errorf("on the clock: %v", err)
	}
	r.d.board = board.Biscuit
	if err := r.b.Action("line_out_test", 0); err == nil || !strings.Contains(err.Error(), "plugged") {
		t.Errorf("nothing plugged in: %v", err)
	}
}

// A Channels change stops a running channel test (the beeps would change mode
// halfway); the same choice again, or a finished test, leaves it alone.
func TestLineOutTestStopsOnChannelsChange(t *testing.T) {
	r := newProfileRig(t)
	r.d.board = board.Biscuit
	play := func() *output.Voice {
		v := r.d.out.Play(output.NewSamples(output.ChannelTest(), 0), 1, "alert")
		r.d.mu.Lock()
		r.d.lineTest = v
		r.d.mu.Unlock()
		return v
	}
	r.d.setLineOutChannels(false)
	v := play()
	r.d.setLineOutChannels(false) // unchanged: plays on
	select {
	case <-v.Done():
		t.Fatal("stopped without a change")
	default:
	}
	r.d.setLineOutChannels(true)
	select {
	case <-v.Done():
	default:
		t.Fatal("still playing after Stereo -> Mono")
	}
	if !r.d.out.JackMono() || r.d.out.Voices("alert") != 0 {
		t.Errorf("mono %v, voices %d", r.d.out.JackMono(), r.d.out.Voices("alert"))
	}
	// through the web API too
	v = play()
	cf := r.d.cfg.Get()
	cf.LineOut.Channels = config.LineOutStereo
	if err := r.b.ApplyConfig(cf); err != nil {
		t.Fatal(err)
	}
	select {
	case <-v.Done():
	default:
		t.Fatal("ApplyConfig's change did not stop the test")
	}
}
