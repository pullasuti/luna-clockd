package tui

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"os"
	"reflect"
	"slices"
	"sort"
	"strings"
	"time"
)

// Settings backup, as the web page's Backup card: the settings saved to a
// file on this computer ({"clockd_backup":1, ..., "config": {...}}), and a
// file read back with a preview of what would change before it is applied.
// A restore takes only the settings this clock has, each in its own type
// (the page's mergeKnown), and skips wake words not installed here. The one
// map setting, voice.wake_thresholds (thresholdsKey), goes as one value.

// thresholdsKey is the map setting Voice.WakeThresholds: wake word model id
// -> threshold. Flattened, the overlay below would restore only the words
// this clock already has an entry for; restored as one value (like a list),
// the backup's entries for the words installed here all come.
const thresholdsKey = "voice.wake_thresholds"

// Restore is a read backup waiting for Apply.
type Restore struct {
	File    string
	From    string         // the backup's date and version
	Changed []string       // "key: old → new"
	Next    map[string]any // the settings to post (flat)
	Notes   []string
}

// backupSave writes the clock's settings to path.
func backupSave(ctx context.Context, c *Client, path string) error {
	cfg, _, err := c.ConfigMap(ctx)
	if err != nil {
		return err
	}
	st, _ := c.Status(ctx)
	f := map[string]any{"clockd_backup": 1, "saved": time.Now().UTC().Format(time.RFC3339), "config": nest(cfg)}
	if st != nil {
		f["version"], f["name"] = st.Version, st.EsphomeName
	}
	b, err := json.MarshalIndent(f, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(path, append(b, '\n'), 0o600)
}

// backupRead reads a backup (or a bare config.json) and works out what
// would change on the clock.
func backupRead(ctx context.Context, c *Client, path string) (*Restore, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	var j map[string]any
	if json.Unmarshal(raw, &j) != nil {
		return nil, errors.New("that file is not a settings backup")
	}
	b := j
	if cfg, ok := j["config"].(map[string]any); ok && j["clockd_backup"] != nil {
		b = cfg
	}
	if b["display"] == nil && b["voice"] == nil && b["wake_words"] == nil {
		return nil, errors.New("that file is not a settings backup")
	}
	cur, _, err := c.ConfigMap(ctx)
	if err != nil {
		return nil, err
	}
	models, _ := c.WakeModels(ctx)
	return restorePlan(cur, flatten(b), models, j), nil
}

// restorePlan: the clock's settings with the backup's known ones on top.
func restorePlan(cur, b map[string]any, models []WakeModel, j map[string]any) *Restore {
	r := &Restore{Next: map[string]any{}}
	cur = maps.Clone(cur) // the thresholds' leaves are gathered below
	if m := oneMap(cur, thresholdsKey); m != nil {
		cur[thresholdsKey] = m
	}
	for k, v := range cur {
		r.Next[k] = v
		bv, ok := b[k]
		if !ok {
			continue
		}
		if v == nil || bv == nil || reflect.TypeOf(v) == reflect.TypeOf(bv) {
			r.Next[k] = bv
		}
	}
	have := map[string]bool{}
	if models != nil {
		for _, m := range models {
			have[m.ID] = true
		}
	}
	if ww, ok := r.Next["wake_words"].([]any); ok && models != nil {
		var keep []any
		var missing []string
		for _, w := range ww {
			if id, _ := w.(string); have[id] {
				keep = append(keep, w)
			} else {
				missing = append(missing, id)
			}
		}
		if len(missing) > 0 {
			if len(keep) == 0 {
				keep, _ = cur["wake_words"].([]any)
			}
			r.Next["wake_words"] = keep
			r.Notes = append(r.Notes, "Not installed here, so skipped: "+strings.Join(missing, ", ")+" (add it under More wake words on the web page, then restore again).")
		}
	}
	// the thresholds map: the backup's entries for the words installed here
	// as one value, replacing the clock's (like wake_words); the other words
	// are listed as skipped. Nothing to keep: the clock's own stay.
	if models != nil {
		var kept map[string]any
		var missing []string
		for k, v := range b {
			w, ok := strings.CutPrefix(k, thresholdsKey+".")
			if !ok {
				continue
			}
			if t, ok := v.(float64); ok && have[w] {
				if kept == nil {
					kept = map[string]any{}
				}
				kept[w] = t
			} else {
				missing = append(missing, w)
			}
		}
		if len(missing) > 0 {
			sort.Strings(missing)
			r.Notes = append(r.Notes, "Wake thresholds not installed here, so skipped: "+strings.Join(missing, ", ")+" (add the word under More wake words on the web page, then restore again).")
		}
		if kept != nil {
			r.Next[thresholdsKey] = kept
		}
	}
	show := func(v any) string {
		switch x := v.(type) {
		case nil:
			return "(none)"
		case map[string]any: // the thresholds: word -> value, in word order
			p := make([]string, 0, len(x))
			for _, k := range slices.Sorted(maps.Keys(x)) {
				p = append(p, k+": "+formatJSON(x[k]))
			}
			if len(p) == 0 {
				return "(none)"
			}
			return "{" + strings.Join(p, ", ") + "}"
		case string:
			if x == "" {
				return "(empty)"
			}
			return x
		case []any:
			var p []string
			for _, e := range x {
				p = append(p, formatJSON(e))
			}
			if len(p) == 0 {
				return "(none)"
			}
			return strings.Join(p, ", ")
		}
		return formatJSON(v)
	}
	for k, v := range r.Next {
		a, _ := json.Marshal(cur[k])
		n, _ := json.Marshal(v)
		if string(a) != string(n) {
			r.Changed = append(r.Changed, k+": "+show(cur[k])+" → "+show(v))
			if strings.HasPrefix(k, "sendspin.enabled") || strings.HasPrefix(k, "sendspin.name") {
				r.Notes = append(r.Notes, "Music Assistant on/off and name take effect after a restart.")
			}
		}
	}
	sort.Strings(r.Changed)
	if s, _ := j["saved"].(string); len(s) >= 10 {
		r.From = "backup from " + s[:10]
		if v, _ := j["version"].(string); v != "" {
			r.From += ", clockd " + v
		}
	}
	return r
}

// oneMap gathers a map setting's flattened leaves (prefix.word -> value)
// from flat into one map and drops them from flat: a map is one value, like
// a list (the page sends the whole map too). Nil without a leaf.
func oneMap(flat map[string]any, prefix string) map[string]any {
	var m map[string]any
	for k, v := range flat {
		if w, ok := strings.CutPrefix(k, prefix+"."); ok {
			if m == nil {
				m = map[string]any{}
			}
			m[w] = v
			delete(flat, k)
		}
	}
	return m
}
