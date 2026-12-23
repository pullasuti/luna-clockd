package localmic

import (
	"errors"
	"testing"
)

type setRec struct {
	writes [][2]any
	fail   string
}

func (r *setRec) SetInt(name string, v int64) error {
	r.writes = append(r.writes, [2]any{name, v})
	if name == r.fail {
		return errors.New("no such control")
	}
	return nil
}

// Every control is written twice, the other way first, and ends at its value;
// the PGA ends at 20 dB; a failing control does not stop the rest.
func TestRouteArray(t *testing.T) {
	r := &setRec{}
	if err := routeArray(r); err != nil {
		t.Fatal(err)
	}
	want := arrayRoute()
	if len(want) != 28 || len(r.writes) != 2*len(want) {
		t.Fatalf("%d controls, %d writes", len(want), len(r.writes))
	}
	last := map[string]int64{}
	for i, w := range r.writes {
		name, v := w[0].(string), w[1].(int64)
		if i%2 == 0 && v == want[i/2][1].(int64) {
			t.Errorf("%s: the first write is already the value (%d)", name, v)
		}
		last[name] = v
	}
	for _, c := range want {
		if last[c[0].(string)] != c[1].(int64) {
			t.Errorf("%s ends at %d, want %d", c[0], last[c[0].(string)], c[1])
		}
	}
	if last["ADC_C MICPGA Volume Ctrl"] != 40 || last["ADC_B Left Ip Select ADC_B DIF1_L switch"] != 1 || last["ADC_D DIF1_R Input Gain"] != 0 {
		t.Errorf("routing: %v", last)
	}

	r = &setRec{fail: "ADC_A Left Mute"}
	if err := routeArray(r); err == nil {
		t.Fatal("a failing control is not reported")
	}
	if len(r.writes) != 2*len(want) {
		t.Errorf("stopped after a failure: %d writes", len(r.writes))
	}
}
