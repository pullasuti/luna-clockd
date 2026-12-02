package tui

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

// A restore plan on any two JSON documents (the clock's settings, the
// backup): no panic, the plan holds the clock's keys and no others, every
// change names a key of the plan, each value is the clock's or the
// backup's in the clock's type, and the wake words are a list of the
// clock's or the backup's keeping only the installed ones (the clock's
// list when nothing is).
func FuzzRestorePlan(f *testing.F) {
	f.Add([]byte(`{"display.eyes":true,"voice.snooze_minutes":10,"wake_words":["okay_nabu"],"sendspin.enabled":false,"x":null}`),
		[]byte(`{"clockd_backup":1,"saved":"2026-11-30T10:00:00Z","version":"1.7.5","config":{"display":{"eyes":false},"voice":{"snooze_minutes":"5"},"wake_words":["hey_luna","okay_nabu",1,null],"unknown":{"key":1}}}`))
	f.Add([]byte(`{}`), []byte(`{"config":null,"wake_words":[]}`))
	f.Add([]byte(`{"wake_words":"x"}`), []byte(`{"wake_words":[1,2,{"a":1},null,"okay_nabu"]}`))
	f.Add([]byte(`{"wake_words":["hey_jarvis","okay_nabu"],"display":{"eyes":"true","brightness":16}}`),
		[]byte(`{"clockd_backup":1,"saved":"x","config":{"display":{"eyes":true,"brightness":"16","brightness_min":1.5},"wake_words":["stop","okay_nabu"]}}`))
	// the backup has no wake words: the plan still drops the clock's word
	// that is not installed (reported, W30)
	f.Add([]byte(`{"wake_words":["hey_jarvis","okay_nabu"],"display":{"eyes":"true","brightness":16}}`), []byte(`{}`))
	f.Add([]byte(`null`), []byte(`{"saved":123,"version":["1"]}`))
	f.Fuzz(func(t *testing.T, curData, bakData []byte) {
		var cur, j map[string]any
		if json.Unmarshal(curData, &cur) != nil || json.Unmarshal(bakData, &j) != nil || j == nil {
			t.Skip()
		}
		b := j
		if cfg, ok := j["config"].(map[string]any); ok && j["clockd_backup"] != nil {
			b = cfg
		}
		flat := flatten(b)
		for _, models := range [][]WakeModel{{{ID: "okay_nabu"}}, nil} {
			r := restorePlan(cur, flat, models, j)
			if len(r.Next) != len(cur) {
				t.Errorf("plan has %d keys, the clock %d", len(r.Next), len(cur))
			}
			for k, v := range r.Next {
				cv, ok := cur[k]
				if !ok {
					t.Errorf("plan invents key %q", k)
					continue
				}
				bv := flat[k]
				switch {
				case reflect.DeepEqual(v, cv), reflect.DeepEqual(v, bv) && (cv == nil || bv == nil || reflect.TypeOf(cv) == reflect.TypeOf(bv)):
				case k == "wake_words" && models != nil && fromLists(v, cv, bv):
				default:
					t.Errorf("%q: plan value %#v is neither the clock's %#v nor the backup's %#v", k, v, cv, bv)
				}
			}
			for _, c := range r.Changed {
				k, _, ok := strings.Cut(c, ": ")
				if !ok {
					t.Errorf("change %q does not name a key", c)
					continue
				}
				if _, ok := r.Next[k]; !ok {
					t.Errorf("change %q names a key the plan does not have", c)
				}
			}
			if r.From != "" && !strings.HasPrefix(r.From, "backup from ") {
				t.Errorf("from %q", r.From)
			}
			if models != nil {
				// every wake word kept is installed here, or it is the clock's own list
				ww, _ := r.Next["wake_words"].([]any)
				if len(ww) > 0 && !allInstalled(ww) {
					cw, _ := cur["wake_words"].([]any)
					if !reflect.DeepEqual(ww, cw) {
						t.Errorf("wake words %#v are not all installed", ww)
					}
				}
			}
		}
	})
}

// fromLists: a wake word list that is the backup's or the clock's with
// the not-installed entries dropped, in order — what the plan keeps.
func fromLists(v, cv, bv any) bool {
	vv, ok := v.([]any)
	if !ok {
		return false
	}
	for _, src := range []any{bv, cv} {
		ss, _ := src.([]any)
		var keep []any
		for _, w := range ss {
			if id, _ := w.(string); id == "okay_nabu" {
				keep = append(keep, w)
			}
		}
		if len(keep) > 0 && reflect.DeepEqual(vv, keep) {
			return true
		}
	}
	// nothing kept and the clock has no list: the plan's nil list
	return len(vv) == 0 && cv == nil
}

func allInstalled(ww []any) bool {
	for _, w := range ww {
		if id, _ := w.(string); id != "okay_nabu" {
			return false
		}
	}
	return true
}
