package board

import "testing"

// The Echo Dot 2 as the survey of Dot #1 saw it (techo5's TWRP kernel; the
// serial is not the unit's). The device tree names the SoC only.
const dotModel = "MT8163\x00"

const dotCmdline = "console=tty0 console=ttyS0,921600n1 vmalloc=496M androidboot.hardware=mt8163 " +
	"androidboot.unlocked_kernel=true androidboot.secure_cpu=1 androidboot.prod=1 bootopt=64S3,32N2,32N2 " +
	"androidboot.selinux=permissive buildvariant=eng androidboot.slot_suffix=_b root=/dev/dm-0 " +
	"androidboot.serialno=0000000000000000 androidboot.bootreason=power_key"

func TestDetect(t *testing.T) {
	cases := []struct {
		name            string
		model, cmd, rel string
		want            Kind
	}{
		{"nothing (the PC)", "", "", "", Luna},
		{"Dot #1: model, cmdline, techo5-dot", dotModel, dotCmdline, "techo5-dot v1.0.89 (0f1e2d3)\n", Biscuit},
		{"device tree alone", dotModel, "", "", Biscuit},
		{"device tree, case and padding", " mt8163\n", "", "", Biscuit},
		{"device tree, a longer SoC name", "MediaTek MT8163B\n", "", "", Biscuit},
		{"cmdline alone", "", dotCmdline, "", Biscuit},
		{"cmdline, uppercase", "", "root=/dev/ram0 ANDROIDBOOT.HARDWARE=MT8163 androidboot.serialno=x", "", Biscuit},
		{"release file alone", "", "", "techo5-dot 2026-12-03 01:02\n", Biscuit},
		{"the Echo 2nd gen's image", "", "", "techo5-donut v1.0.89 (0f1e2d3)\n", Luna},
		{"another Dot's image", "", "", "techo5-cannoli v1.0.89 (0f1e2d3)\n", Luna},
		{"a release file that only mentions it", "", "", "Debian GNU/Linux 12 (techo5-dot)\n", Luna},
		{"a clock-like device tree", "Amlogic\n", "", "", Luna},
		{"a clock-like cmdline", "", "androidboot.hardware=amlogic androidboot.serialno=x", "", Luna},
		{"the clock with a release file", "Amlogic\n", "androidboot.hardware=amlogic", "12 (bookworm)\n", Luna},
	}
	for _, c := range cases {
		if got := detect(c.model, c.cmd, c.rel); got != c.want {
			t.Errorf("%s: detect = %v, want %v", c.name, got, c.want)
		}
	}
}

func TestNames(t *testing.T) {
	if Luna.String() != "luna" || Biscuit.String() != "halo" {
		t.Errorf("nicknames: %q, %q", Luna, Biscuit)
	}
	if Luna.Headless() || !Biscuit.Headless() {
		t.Error("only the Echo Dot 2 is headless")
	}
	// the zero value is the clock: a daemon built without a detection (the
	// tests) is never headless
	var zero Kind
	if zero != Luna || zero.Headless() {
		t.Error("the zero Kind must be Luna")
	}
}

// Detect and Current only read files: on any machine they agree, and the
// answer is read once.
func TestDetectOnThisMachine(t *testing.T) {
	k := Detect()
	if k != Luna && k != Biscuit {
		t.Errorf("Detect = %d", k)
	}
	if Current() != k || Current() != Current() {
		t.Errorf("Current = %v, Detect = %v", Current(), k)
	}
}

// CLOCKD_BOARD names the device for the PC rigs; anything else is ignored.
func TestBoardEnv(t *testing.T) {
	files := Detect()
	for v, want := range map[string]Kind{"halo": Biscuit, " Halo ": Biscuit, "LUNA": Luna, "biscuit": files, "": files, "x": files} {
		t.Setenv(boardEnv, v)
		if got := Detect(); got != want {
			t.Errorf("CLOCKD_BOARD=%q: Detect = %v, want %v", v, got, want)
		}
	}
}
