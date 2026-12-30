package board

import "testing"

// The Smart Clock with Alexa (board.Iris) is named by Amlogic's board id in
// the device tree, read from the live unit: "axg_s420_v03", NUL-terminated.
// The Essential's id is the same with "gva" on the end, so the match is on
// the whole id; the other signs are as on the Essential (the SoC's name in
// the model, "Amlogic" in the bootloader's hardware name).
const (
	irisID    = "axg_s420_v03\x00"
	essential = "axg_s420_v03gva\x00"
)

func TestDetectIris(t *testing.T) {
	cases := []struct {
		name string
		s    signs
		want Kind
	}{
		{"the board id, NUL-terminated", signs{dtID: irisID}, Iris},
		{"the board id with spaces around", signs{dtID: " axg_s420_v03 \x00"}, Iris},
		{"the board id with a newline", signs{dtID: "axg_s420_v03\n"}, Iris},
		{"the Essential as its unit shows it", signs{model: "Amlogic\x00", cmdline: "androidboot.hardware=amlogic androidboot.serialno=x", dtID: essential}, Luna},
		{"the Essential's id alone", signs{dtID: essential}, Luna},
		{"the Essential's id without its NUL", signs{dtID: "axg_s420_v03gva"}, Luna},
		{"a longer id that starts like it", signs{dtID: "axg_s420_v03x\x00"}, Luna},
		{"a prefix of the id", signs{dtID: "axg_s420_v0\x00"}, Luna},
		{"the id with something after the NUL", signs{dtID: "axg_s420_v03\x00axg_s420_v03gva\x00"}, Luna},
		{"an empty id", signs{dtID: "\x00"}, Luna},
		{"no id at all", signs{}, Luna},
		{"the board id in uppercase", signs{dtID: "AXG_S420_V03\x00"}, Luna},
		{"a clock-like device tree without the id", signs{model: "Amlogic\x00", compatible: "amlogic, axg\x00"}, Luna},
	}
	for _, c := range cases {
		if got := detect(c.s); got != c.want {
			t.Errorf("%s: detect = %v (%d), want %v (%d)", c.name, got, got, c.want, c.want)
		}
	}
}

// Every kind says whether it has a face and whether it is a Dot: the Dots
// and a board clockd refuses have none; the Essential, the Smart Clock with
// Alexa and anything not recognised have one (an unknown box counts as the
// Essential). Only the Dots are Dots.
func TestKinds(t *testing.T) {
	for k, want := range map[Kind]bool{Luna: false, Iris: false, Kind(9): false, Biscuit: true, Donut: true, Unsupported: true} {
		if got := k.Headless(); got != want {
			t.Errorf("%v (%d): Headless = %v, want %v", k, k, got, want)
		}
	}
	for k, want := range map[Kind]bool{Luna: false, Iris: false, Kind(9): false, Biscuit: true, Donut: true, Unsupported: false} {
		if got := k.Dot(); got != want {
			t.Errorf("%v (%d): Dot = %v, want %v", k, k, got, want)
		}
	}
	if Iris.String() != "iris" || Iris.Product() != "Lenovo Smart Clock (Alexa)" {
		t.Errorf("the Smart Clock with Alexa: %q, %q", Iris, Iris.Product())
	}
	// the Essential's answers are as before, also for what is not recognised
	for _, k := range []Kind{Luna, Kind(9)} {
		if k.String() != "luna" || k.Product() != "Lenovo Smart Clock" {
			t.Errorf("%d: %q, %q, want the Essential's", k, k, k.Product())
		}
	}
}

// CLOCKD_BOARD=iris names the Smart Clock with Alexa for the PC rigs, like
// the other names.
func TestBoardEnvIris(t *testing.T) {
	for v, want := range map[string]Kind{"iris": Iris, " IRIS ": Iris, "Iris": Iris} {
		t.Setenv(boardEnv, v)
		if got := Detect(); got != want {
			t.Errorf("CLOCKD_BOARD=%q: Detect = %v, want %v", v, got, want)
		}
	}
}
