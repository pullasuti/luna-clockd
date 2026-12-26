package board

import "testing"

// The Echo Dot 2 as the survey of Dot #1 saw it (techo5's TWRP kernel; the
// serial is not the unit's). The device tree names the SoC only.
const dotModel = "MT8163\x00"

const dotCmdline = "console=tty0 console=ttyS0,921600n1 vmalloc=496M androidboot.hardware=mt8163 " +
	"androidboot.unlocked_kernel=true androidboot.secure_cpu=1 androidboot.prod=1 bootopt=64S3,32N2,32N2 " +
	"androidboot.selinux=permissive buildvariant=eng androidboot.slot_suffix=_b root=/dev/dm-0 " +
	"androidboot.serialno=0000000000000000 androidboot.bootreason=power_key"

// The Echo Dot 3 as the Dot 3 under techo5-donut showed it (2026-12-12; the
// serial is not the unit's): the model names the SoC, which the Echo Input
// shares; the compatible list and idme name the Dot 3.
const (
	donutModel      = "MT8167B\x00"
	donutCompatible = "amzn,donut-pvt\x00amzn,donut\x00"
	donutType       = "A32DOYMUN6DTXA\x00"
	donutCmdline    = "console=tty0 console=ttyMT0,921600n1 vmalloc=496M androidboot.hardware=mt8167 " +
		"androidboot.unlocked_kernel=true androidboot.prod=1 bootopt=64S3,32N2,64N2 buildvariant=userdebug " +
		"androidboot.slot_suffix=_a root=/dev/dm-0 leds-is31fl3236.ledcalibparams=1,0X00516E59,0X00C4FFD5 " +
		"androidboot.serialno=0000000000000000 androidboot.bootreason=wdt_by_pass_pwk"
	donutRelease = "techo5-donut v1.0.89 (57443e5)\n"
	// the Echo Input's device type (techo5-dot docs/hardware-cupcake.md)
	inputType = "A1JJ0KFC4ZPNJ3\x00"
)

func TestDetect(t *testing.T) {
	cases := []struct {
		name string
		s    signs
		want Kind
	}{
		{"nothing (the PC)", signs{}, Luna},
		{"Dot #1: model, cmdline, techo5-dot", signs{model: dotModel, cmdline: dotCmdline, release: "techo5-dot v1.0.89 (0f1e2d3)\n"}, Biscuit},
		{"device tree alone", signs{model: dotModel}, Biscuit},
		{"device tree, case and padding", signs{model: " mt8163\n"}, Biscuit},
		{"device tree, a longer SoC name", signs{model: "MediaTek MT8163B\n"}, Biscuit},
		{"cmdline alone", signs{cmdline: dotCmdline}, Biscuit},
		{"cmdline, uppercase", signs{cmdline: "root=/dev/ram0 ANDROIDBOOT.HARDWARE=MT8163 androidboot.serialno=x"}, Biscuit},
		{"release file alone", signs{release: "techo5-dot 2026-12-03 01:02\n"}, Biscuit},
		{"a release file that only mentions it", signs{release: "Debian GNU/Linux 12 (techo5-dot)\n"}, Luna},

		{"the Dot 3: every sign", signs{donutModel, donutCompatible, donutType, donutCmdline, donutRelease}, Donut},
		{"the Dot 3: compatible alone", signs{compatible: donutCompatible}, Donut},
		{"the Dot 3: compatible, the board revision only", signs{compatible: "amzn,donut-pvt\x00"}, Donut},
		{"the Dot 3: compatible, uppercase", signs{compatible: "AMZN,DONUT\x00"}, Donut},
		{"the Dot 3: device type alone", signs{deviceType: donutType}, Donut},
		{"the Dot 3: device type with a newline", signs{deviceType: "A32DOYMUN6DTXA\n"}, Donut},
		{"the Dot 3: model and device type", signs{model: donutModel, deviceType: donutType}, Donut},
		{"another name that starts like it", signs{model: donutModel, compatible: "amzn,donuts\x00"}, Unsupported},

		{"the Echo Input: the Dot 3's SoC, image and cmdline", signs{model: donutModel, deviceType: inputType, cmdline: donutCmdline, release: donutRelease}, Unsupported},
		{"MT8167 model alone", signs{model: donutModel}, Unsupported},
		{"MT8516 model", signs{model: "MediaTek MT8516\x00"}, Unsupported},
		{"MT8167 cmdline alone", signs{cmdline: donutCmdline}, Unsupported},
		{"the Dot 3's image alone (the Echo Input runs it too)", signs{release: donutRelease}, Unsupported},
		{"the Echo Dot 5's image", signs{release: "techo5-cannoli v1.0.89 (0f1e2d3)\n"}, Unsupported},

		{"a clock-like device tree", signs{model: "Amlogic\n"}, Luna},
		{"a clock-like compatible list", signs{model: "Amlogic\x00", compatible: "amlogic, axg\x00"}, Luna},
		{"a clock-like cmdline", signs{cmdline: "androidboot.hardware=amlogic androidboot.serialno=x"}, Luna},
		{"the clock with a release file", signs{model: "Amlogic\n", cmdline: "androidboot.hardware=amlogic", release: "12 (bookworm)\n"}, Luna},
	}
	for _, c := range cases {
		if got := detect(c.s); got != c.want {
			t.Errorf("%s: detect = %v (%d), want %v (%d)", c.name, got, got, c.want, c.want)
		}
	}
}

func TestNames(t *testing.T) {
	if Luna.String() != "luna" || Biscuit.String() != "halo" || Donut.String() != "halo" || Unsupported.String() != "unsupported" {
		t.Errorf("nicknames: %q, %q, %q, %q", Luna, Biscuit, Donut, Unsupported)
	}
	if Luna.Headless() || !Biscuit.Headless() || !Donut.Headless() || !Unsupported.Headless() {
		t.Error("only the clock has a face")
	}
	if Luna.Dot() || !Biscuit.Dot() || !Donut.Dot() || Unsupported.Dot() {
		t.Error("the Dots are the Echo Dot 2 and 3")
	}
	for k, want := range map[Kind]string{Luna: "Lenovo Smart Clock", Biscuit: "Echo Dot 2", Donut: "Echo Dot 3", Unsupported: "unsupported Echo device"} {
		if k.Product() != want {
			t.Errorf("%d: Product = %q, want %q", k, k.Product(), want)
		}
	}
	// the zero value is the clock: a daemon built without a detection (the
	// tests) is never headless
	var zero Kind
	if zero != Luna || zero.Headless() || zero.Dot() {
		t.Error("the zero Kind must be Luna")
	}
}

// Detect and Current only read files: on any machine they agree, and the
// answer is read once.
func TestDetectOnThisMachine(t *testing.T) {
	k := Detect()
	if k != Luna && k != Biscuit && k != Donut {
		t.Errorf("Detect = %d", k)
	}
	if Current() != k || Current() != Current() {
		t.Errorf("Current = %v, Detect = %v", Current(), k)
	}
}

// CLOCKD_BOARD names the device for the PC rigs; anything else is ignored.
func TestBoardEnv(t *testing.T) {
	files := Detect()
	for v, want := range map[string]Kind{"halo": Biscuit, " Halo ": Biscuit, "donut": Donut, " DONUT ": Donut, "LUNA": Luna,
		"biscuit": files, "unsupported": files, "": files, "x": files} {
		t.Setenv(boardEnv, v)
		if got := Detect(); got != want {
			t.Errorf("CLOCKD_BOARD=%q: Detect = %v, want %v", v, got, want)
		}
	}
}

// The name the web API and the logs use.
func TestLunaName(t *testing.T) {
	if got := Luna.String(); got != "luna" {
		t.Errorf("the clock is called %q", got)
	}
}
