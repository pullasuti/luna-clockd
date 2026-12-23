package apidrift

import (
	"fmt"
	"reflect"
	"sort"
	"strings"
	"testing"
	"time"
)

// fill makes a value of type t with every field set, recursively: a bool
// is true, a number counts its place, a string is its path, a slice has
// two elements, a map one entry, a pointer a value; unexported fields
// stay zero. An int64/uint64 is filled above 2^53, which a float64 cannot
// hold exactly: a number the TUI squeezes through map[string]any (JSON
// numbers decode as float64 there) shows as changed. A plain int is a
// setting (small, and the clock checks its range), so it stays small.
func fill(t reflect.Type, path string, seed int) reflect.Value {
	switch t.Kind() {
	case reflect.Bool:
		return reflect.ValueOf(true).Convert(t)
	case reflect.Int, reflect.Int8, reflect.Int16, reflect.Int32, reflect.Int64:
		n := int64(seed%97) + 1
		if t.Kind() == reflect.Int64 {
			n = 1<<53 + int64(seed)
		}
		return reflect.ValueOf(n).Convert(t)
	case reflect.Uint, reflect.Uint8, reflect.Uint16, reflect.Uint32, reflect.Uint64:
		n := uint64(seed%97) + 1
		if t.Kind() == reflect.Uint64 {
			n = 1<<53 + uint64(seed)
		}
		return reflect.ValueOf(n).Convert(t)
	case reflect.Float32, reflect.Float64:
		return reflect.ValueOf(float64(seed) + 0.5).Convert(t)
	case reflect.String:
		return reflect.ValueOf(fmt.Sprintf("%s#%d", path, seed)).Convert(t)
	case reflect.Slice:
		v := reflect.MakeSlice(t, 2, 2)
		for i := 0; i < 2; i++ {
			v.Index(i).Set(fill(t.Elem(), fmt.Sprintf("%s[%d]", path, i), seed+i))
		}
		return v
	case reflect.Array:
		v := reflect.New(t).Elem()
		for i := 0; i < t.Len(); i++ {
			v.Index(i).Set(fill(t.Elem(), fmt.Sprintf("%s[%d]", path, i), seed+i))
		}
		return v
	case reflect.Map:
		v := reflect.MakeMap(t)
		// a string key carries no dots: the TUI flattens the settings object
		// into dotted keys and back (client.go flatten/nest), so a dot in a
		// key would not survive that round trip. The config's one map
		// (Voice.WakeThresholds) is keyed by wake word model ids, which the
		// upload's name rule keeps free of dots (cmd/clockd modelID).
		key := fill(t.Key(), path+".key", seed)
		if t.Key().Kind() == reflect.String {
			key = reflect.ValueOf(fmt.Sprintf("key_%d", seed)).Convert(t.Key())
		}
		v.SetMapIndex(key, fill(t.Elem(), path+".val", seed))
		return v
	case reflect.Ptr:
		v := reflect.New(t.Elem())
		v.Elem().Set(fill(t.Elem(), path, seed))
		return v
	case reflect.Struct:
		if t == reflect.TypeOf(time.Time{}) {
			return reflect.ValueOf(time.Date(2026, 12, 2, 10, 11, 12, 0, time.UTC))
		}
		v := reflect.New(t).Elem()
		for i := 0; i < t.NumField(); i++ {
			if f := t.Field(i); f.IsExported() {
				v.Field(i).Set(fill(f.Type, path+"."+f.Name, seed+i+1))
			}
		}
		return v
	case reflect.Interface:
		if t.NumMethod() == 0 {
			return reflect.ValueOf(fmt.Sprintf("%s.any#%d", path, seed))
		}
	}
	panic(fmt.Errorf("apidrift: cannot fill %s (%s)", path, t))
}

// filled is fill for a sample value of a server type.
func filled(t *testing.T, sample any, path string) any {
	t.Helper()
	return fill(reflect.TypeOf(sample), path, 1).Interface()
}

// leaves flattens a value into its leaf paths (".Voice.AlarmProfiles[0].ID")
// and their values; nil and empty slices and maps are leaves of their own.
func leaves(v reflect.Value, path string, out map[string]string) {
	if !v.IsValid() {
		out[path] = "<invalid>"
		return
	}
	switch v.Kind() {
	case reflect.Ptr, reflect.Interface:
		if v.IsNil() {
			out[path] = "nil"
			return
		}
		leaves(v.Elem(), path, out)
	case reflect.Struct:
		if v.Type() == reflect.TypeOf(time.Time{}) {
			out[path] = v.Interface().(time.Time).Format(time.RFC3339Nano)
			return
		}
		for i := 0; i < v.NumField(); i++ {
			if f := v.Type().Field(i); f.IsExported() {
				leaves(v.Field(i), path+"."+f.Name, out)
			}
		}
	case reflect.Slice, reflect.Array:
		if v.Kind() == reflect.Slice && v.IsNil() {
			out[path] = "nil"
			return
		}
		if v.Len() == 0 {
			out[path] = "[]"
			return
		}
		for i := 0; i < v.Len(); i++ {
			leaves(v.Index(i), fmt.Sprintf("%s[%d]", path, i), out)
		}
	case reflect.Map:
		if v.IsNil() {
			out[path] = "nil"
			return
		}
		if v.Len() == 0 {
			out[path] = "{}"
			return
		}
		keys := v.MapKeys()
		sort.Slice(keys, func(i, j int) bool { return fmt.Sprint(keys[i].Interface()) < fmt.Sprint(keys[j].Interface()) })
		for _, k := range keys {
			leaves(v.MapIndex(k), fmt.Sprintf("%s[%v]", path, k.Interface()), out)
		}
	default:
		out[path] = fmt.Sprintf("%v", v.Interface())
	}
}

// diff lists how got differs from want, leaf by leaf: a leaf want has and
// got lacks is LOST (dropped on the way), and so is one that came back at
// its type's zero value (what the clock decodes a dropped key into);
// anything else that differs is changed.
func diff(want, got any) []string {
	if reflect.DeepEqual(want, got) {
		return nil
	}
	wl, gl := map[string]string{}, map[string]string{}
	leaves(reflect.ValueOf(want), "", wl)
	leaves(reflect.ValueOf(got), "", gl)
	var lines []string
	for p, wv := range wl {
		gv, ok := gl[p]
		switch {
		case !ok:
			lines = append(lines, "LOST "+p+" = "+wv)
		case gv != wv && zero(gv):
			lines = append(lines, "LOST "+p+" = "+wv+" (zeroed on the way)")
		case gv != wv:
			lines = append(lines, "changed "+p+": "+wv+" -> "+gv)
		}
	}
	for p, gv := range gl {
		if _, ok := wl[p]; !ok {
			lines = append(lines, "added "+p+" = "+gv)
		}
	}
	if len(lines) == 0 {
		lines = []string{fmt.Sprintf("want %#v\ngot  %#v", want, got)}
	}
	sort.Strings(lines)
	return lines
}

// zero: a leaf as leaves writes a type's zero value ("", "0", "false",
// "nil"; an empty slice or map is written "[]" or "{}" and is not zero:
// null decodes to nil, and nil and empty are the same to the clock only
// sometimes, so those stay "changed").
func zero(s string) bool {
	return s == "" || s == "0" || s == "false" || s == "nil"
}

// checkEqual fails the test when got is not want, naming every leaf that
// the way through the TUI lost or changed.
func checkEqual(t *testing.T, what string, want, got any) {
	t.Helper()
	if l := diff(want, got); len(l) > 0 {
		t.Errorf("%s: the round trip through the TUI changed what the clock keeps:\n\t%s", what, strings.Join(l, "\n\t"))
	}
}
