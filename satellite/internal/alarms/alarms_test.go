package alarms

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNext(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Helsinki")
	if err != nil {
		t.Skip("no zoneinfo:", err)
	}
	wed := time.Date(2026, 11, 11, 6, 30, 0, 0, loc) // a Wednesday
	for _, c := range []struct {
		a    Alarm
		want time.Time
	}{
		{Alarm{Time: "07:00", On: true}, time.Date(2026, 11, 11, 7, 0, 0, 0, loc)},
		{Alarm{Time: "06:30", On: true}, time.Date(2026, 11, 12, 6, 30, 0, 0, loc)}, // not "now" again
		{Alarm{Time: "07:00", On: false}, time.Time{}},
		{Alarm{Time: "07:00", On: true, Days: []int{0, 6}}, time.Date(2026, 11, 14, 7, 0, 0, 0, loc)}, // weekend
		{Alarm{Time: "05:00", On: true, Days: []int{3}}, time.Date(2026, 11, 18, 5, 0, 0, 0, loc)},    // next Wednesday
		{Alarm{Time: "7:5", On: true}, time.Time{}},
	} {
		if got := c.a.Next(wed); !got.Equal(c.want) {
			t.Errorf("%+v: next %v, want %v", c.a, got, c.want)
		}
	}
	// spring forward: 03:30 does not exist on 2027-03-28 in Helsinki; it rings once, an hour on
	pre := time.Date(2027, 3, 28, 1, 0, 0, 0, loc)
	n := Alarm{Time: "03:30", On: true}.Next(pre)
	if n.IsZero() || n.Day() != 28 {
		t.Errorf("DST night: %v", n)
	}
}

// Across the DST nights in Helsinki (spring forward 2026-03-29, fall back
// 2026-10-25) the next ring is always later than now and the ring after a
// ring is a day later (23-25 h), whatever the wall clock does: the hour that
// comes twice rings once (the second 03:30, EET), the one that never comes
// rings an hour on (03:30 is 04:30 EEST). The list agrees with the alarm.
func TestNextAcrossDST(t *testing.T) {
	loc, err := time.LoadLocation("Europe/Helsinki")
	if err != nil {
		t.Skip("no zoneinfo:", err)
	}
	daily := Alarm{Time: "03:30", Days: []int{0, 1, 2, 3, 4, 5, 6}, On: true}
	for _, night := range []time.Time{time.Date(2026, 3, 29, 0, 0, 0, 0, loc), time.Date(2026, 10, 25, 0, 0, 0, 0, loc)} {
		for now := night.Add(2 * time.Hour); now.Before(night.Add(6 * time.Hour)); now = now.Add(15 * time.Minute) {
			n := daily.Next(now)
			if !n.After(now) {
				t.Fatalf("%s: next %v is not later", now.Format(time.RFC3339), n.Format(time.RFC3339))
			}
			if d := daily.Next(n).Sub(n); d < 23*time.Hour || d > 25*time.Hour {
				t.Fatalf("%s: the ring after %s comes %v later", now.Format(time.RFC3339), n.Format(time.RFC3339), d)
			}
			if lt, which, _ := (List{daily}).Next(now); !lt.Equal(n) || which.Time != "03:30" {
				t.Fatalf("%s: the list's next %v, the alarm's %v", now.Format(time.RFC3339), lt, n)
			}
		}
	}
	// the first 03:30 of the fall-back night (EEST, 00:30 UTC) is not the
	// ring: the second is (EET, 01:30 UTC); the 03:30 that never comes is
	// 04:30 EEST the same night
	first := time.Date(2026, 10, 25, 0, 30, 0, 0, time.UTC).In(loc) // 03:30 EEST
	if n := daily.Next(first); !n.Equal(first.Add(time.Hour)) {
		t.Errorf("fall back: from the first 03:30 the next ring is %s, want the second", n.Format(time.RFC3339))
	}
	gap := time.Date(2026, 3, 29, 0, 0, 0, 0, time.UTC).In(loc) // 02:00 EET
	if n := daily.Next(gap); !n.Equal(gap.Add(90 * time.Minute)) {
		t.Errorf("spring forward: from 02:00 the next ring is %s, want 04:30 EEST (01:30 UTC)", n.Format(time.RFC3339))
	}
}

func TestListNextAndClean(t *testing.T) {
	now := time.Date(2026, 11, 11, 8, 0, 0, 0, time.UTC)
	l, err := List{
		{Time: "7:00", On: true, Days: []int{5, 1, 1}},
		{Time: "09:15", On: true},
		{Time: "08:30", On: false},
	}.Clean(map[string]bool{"gentle": true})
	if err != nil {
		t.Fatal(err)
	}
	if l[0].Time != "07:00" || len(l[0].Days) != 2 || l[0].Days[0] != 1 || l[0].ID == "" || l[0].ID == l[1].ID {
		t.Errorf("clean: %+v", l)
	}
	at, a, ok := l.Next(now)
	if !ok || a.Time != "09:15" || at.Hour() != 9 {
		t.Errorf("next: %v %+v %v", at, a, ok)
	}
	for _, bad := range []List{
		{{Time: "24:00"}}, {{Time: "07:00", Days: []int{7}}}, {{Time: "07:00", Sound: "siren"}},
		make(List, Max+1),
	} {
		if _, err := bad.Clean(map[string]bool{"gentle": true}); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
}

func TestSaveLoad(t *testing.T) {
	p := filepath.Join(t.TempDir(), "alarms.json")
	if l, err := Load(p); err != nil || len(l) != 0 {
		t.Fatalf("missing file: %v %v", l, err)
	}
	in := List{{ID: "a", Time: "06:45", Days: []int{1, 2, 3, 4, 5}, On: true, Sunrise: true}}
	if err := Save(p, in); err != nil {
		t.Fatal(err)
	}
	out, err := Load(p)
	if err != nil || len(out) != 1 || out[0].Time != "06:45" || !out[0].Sunrise || len(out[0].Days) != 5 {
		t.Errorf("round trip: %+v %v", out, err)
	}
}

// a list that is what the file holds is not written again (each write is on
// the flash); a change is, and an empty list is the same file as nil
func TestSaveUnchangedSkipsWrite(t *testing.T) {
	p := filepath.Join(t.TempDir(), "alarms.json")
	in := List{{ID: "a", Time: "06:45", Days: []int{1, 2, 3, 4, 5}, On: true}}
	if err := Save(p, in); err != nil {
		t.Fatal(err)
	}
	old := time.Unix(1_000_000_000, 0)
	os.Chtimes(p, old, old)
	if err := Save(p, append(List{}, in...)); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(p); !fi.ModTime().Equal(old) {
		t.Errorf("unchanged alarms rewritten (mtime %v)", fi.ModTime())
	}
	in[0].On = false
	if err := Save(p, in); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(p); fi.ModTime().Equal(old) {
		t.Error("a real change was not written")
	}
	if l, err := Load(p); err != nil || l[0].On {
		t.Errorf("after the change: %+v %v", l, err)
	}
	os.Chtimes(p, old, old)
	if err := Save(p, List{}); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(p); fi.ModTime().Equal(old) {
		t.Error("emptying the list was not written")
	}
	os.Chtimes(p, old, old)
	if err := Save(p, nil); err != nil {
		t.Fatal(err)
	}
	if fi, _ := os.Stat(p); !fi.ModTime().Equal(old) {
		t.Errorf("nil and empty are the same file, rewritten (mtime %v)", fi.ModTime())
	}
}

// skip the next: that one day is left out, the one after rings; a weekly
// alarm then rings in two weeks; Clean checks the date
func TestSkipNext(t *testing.T) {
	loc := time.FixedZone("EET", 2*3600)
	now := time.Date(2026, 11, 23, 12, 0, 0, 0, loc) // a Monday
	wk := Alarm{Time: "06:45", Days: []int{1, 2, 3, 4, 5}, On: true}.SkipNext(now, true)
	if wk.Skip != "2026-11-24" || !wk.Skipping(now) {
		t.Fatalf("skip %q", wk.Skip)
	}
	if n := wk.Next(now); n.Format(time.DateTime) != "2026-11-25 06:45:00" {
		t.Errorf("next after the skipped Tuesday: %v", n)
	}
	if wk.Skipping(time.Date(2026, 11, 25, 7, 0, 0, 0, loc)) {
		t.Error("still skipping after the day")
	}
	mon := Alarm{Time: "08:00", Days: []int{1}, On: true}.SkipNext(now, true)
	if n := mon.Next(now); n.Format(time.DateOnly) != "2026-12-07" {
		t.Errorf("weekly with its next one skipped: %v", n)
	}
	if wk.SkipNext(now, false).Skip != "" {
		t.Error("unskip")
	}
	if _, err := (List{{Time: "07:00", Skip: "tomorrow"}}).Clean(nil); err == nil {
		t.Error("a bad skip date was accepted")
	}
	if l, err := (List{{Time: "07:00", Skip: "2026-11-24"}}).Clean(nil); err != nil || l[0].Skip != "2026-11-24" {
		t.Errorf("clean: %v %v", l, err)
	}
}

// Uploaded sounds: the "upload:<id>" shape is checked here (16 lowercase
// hex digits); whether the upload exists is clockd's call.
func TestCleanUploadSound(t *testing.T) {
	l := List{{Time: "7:00", On: true, Sound: "upload:0123456789abcdef"}}
	if out, err := l.Clean(map[string]bool{"bell": true}); err != nil || out[0].Sound != "upload:0123456789abcdef" {
		t.Errorf("a well-formed upload sound: %v %v", out, err)
	}
	for _, sound := range []string{"upload:", "upload:0123456789ABCDEF", "upload:0123456789abc", "upload:0123456789abcgef", "upload:nothex", "upload:/etc/passwd"} {
		l := List{{Time: "7:00", On: true, Sound: sound}}
		if _, err := l.Clean(map[string]bool{"bell": true}); err == nil || !strings.Contains(err.Error(), "upload:") {
			t.Errorf("%q: %v, want refused", sound, err)
		}
	}
	if id, ok := UploadIDOf("upload:0123456789abcdef"); !ok || id != "0123456789abcdef" {
		t.Errorf("UploadIDOf: %q %v", id, ok)
	}
	if _, ok := UploadIDOf("bell"); ok {
		t.Error("UploadIDOf on a timer sound")
	}
}

// The profile: "" (the clock's default), "none" or a profile's id; whether
// that profile exists is clockd's call (it knows the config).
func TestCleanProfile(t *testing.T) {
	clean := func(p string) (Alarm, error) {
		l, err := (List{{Time: "7:00", On: true, ID: "a", Profile: p}}).Clean(nil)
		if err != nil {
			return Alarm{}, err
		}
		return l[0], nil
	}
	for _, p := range []string{"", ProfileNone, "abc123", "000000", "zzzzzz"} {
		if a, err := clean(p); err != nil || a.Profile != p {
			t.Errorf("profile %q: %+v %v", p, a, err)
		}
	}
	for _, p := range []string{"None", "abc", "abc1234", "ABC123", "abc12 3", "none "} {
		if _, err := clean(p); err == nil || !strings.Contains(err.Error(), `profile "`) {
			t.Errorf("profile %q: %v, want refused", p, err)
		}
	}
	if !ProfileID("abc123") || ProfileID("ABC123") || ProfileID("abc1234") || ProfileID("") {
		t.Error("ProfileID")
	}
}

// Speech over the sound: "" (the clock's default), "off" or an uploaded
// clip's "upload:<id>"; the interval 0 (the default) or 20-600 seconds. A
// speech without an interval, or an interval without a speech, is fine
// (the other may come from the default).
func TestCleanSpeech(t *testing.T) {
	clean := func(speech string, every int) (Alarm, error) {
		l, err := (List{{Time: "7:00", On: true, ID: "a", Speech: speech, SpeechEvery: every}}).Clean(map[string]bool{"bell": true})
		if err != nil {
			return Alarm{}, err
		}
		return l[0], nil
	}
	for _, speech := range []string{"", "off", "upload:0123456789abcdef"} {
		a, err := clean(speech, 45)
		if err != nil || a.Speech != speech || a.SpeechEvery != 45 {
			t.Errorf("speech %q: %+v %v", speech, a, err)
		}
	}
	for _, speech := range []string{"bell", "OFF", "upload:", "upload:nothex", "upload:0123456789ABCDEF", "upload:0123456789abcdef.mp3"} {
		if _, err := clean(speech, 0); err == nil || !strings.Contains(err.Error(), "speech") {
			t.Errorf("speech %q: %v, want refused", speech, err)
		}
	}
	for _, every := range []int{0, SpeechEveryMin, 60, SpeechEveryMax} {
		a, err := clean("", every)
		if err != nil || a.SpeechEvery != every {
			t.Errorf("speech every %d: %+v %v", every, a, err)
		}
	}
	for _, every := range []int{-1, 1, 19, SpeechEveryMax + 1, 3600} {
		if _, err := clean("off", every); err == nil || !strings.Contains(err.Error(), "speech interval") {
			t.Errorf("speech every %d: %v, want refused", every, err)
		}
	}
	// saved and read back like the rest
	p := filepath.Join(t.TempDir(), "alarms.json")
	in := List{{ID: "a", Time: "07:00", On: true, Speech: "upload:0123456789abcdef", SpeechEvery: 90}}
	if err := Save(p, in); err != nil {
		t.Fatal(err)
	}
	out, err := Load(p)
	if err != nil || len(out) != 1 || out[0].Speech != in[0].Speech || out[0].SpeechEvery != 90 {
		t.Errorf("round trip: %+v %v", out, err)
	}
	if b := mustReadAlarms(t, p); !bytes.Contains(b, []byte(`"speech": "upload:0123456789abcdef"`)) || !bytes.Contains(b, []byte(`"speech_every": 90`)) {
		t.Errorf("json names: %s", b)
	}
	// an alarm without speech writes no empty fields
	if err := Save(p, List{{ID: "a", Time: "07:00", On: true}}); err != nil {
		t.Fatal(err)
	}
	if b := mustReadAlarms(t, p); bytes.Contains(b, []byte("speech")) {
		t.Errorf("empty speech written: %s", b)
	}
}

func mustReadAlarms(t *testing.T, p string) []byte {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}
