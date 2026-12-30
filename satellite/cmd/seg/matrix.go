package main

import (
	"fmt"
	"os"
	"os/signal"
	"strconv"
	"syscall"
	"time"

	"lenovo-satellite/internal/display"
	"lenovo-satellite/internal/is31"
)

// matrix drives the Smart Clock with Alexa's face instead: an IS31FL3279
// behind its LED class, written two bytes per register (is31), where the
// Essential's face is two TM1652s on UARTs. One face register at 0xd4 with
// everything else off (seg -matrix 1a), all 84 of them (-matrix all), a walk
// through them (-matrix walk: 1.5 s each, the register and its name
// printed), or everything off (-matrix off). The status LEDs' registers
// (columns d-f, rows 0-4) light the same way; the chip's other registers are
// refused. Ctrl-C ends a walk with everything off.
func matrix(mode string) {
	chip, err := is31.Open(is31.Device, nil) // Open stops the driver's boot animation and writes every register off
	if err != nil {
		die("open: %v", err)
	}
	defer chip.Close()
	allOff := func() {
		for _, r := range display.FaceRegs {
			chip.Set(r.Addr, 0)
		}
		for _, r := range statusRegs {
			chip.Set(r, 0)
		}
	}
	one := func(reg byte) { // everything off but reg, at 0xd4
		allOff()
		if err := chip.Set(reg, 0xd4); err != nil {
			die("%v", err)
		}
	}
	switch mode {
	case "off":
		allOff()
	case "all":
		for _, r := range display.FaceRegs {
			if err := chip.Set(r.Addr, 0xd4); err != nil {
				die("%v", err)
			}
		}
		fmt.Println("all 84 face registers at 0xd4")
	case "walk":
		sig := make(chan os.Signal, 1)
		signal.Notify(sig, syscall.SIGINT, syscall.SIGTERM)
		for _, r := range display.FaceRegs {
			one(r.Addr)
			fmt.Printf("%#02x  %s\n", r.Addr, r.Name)
			select {
			case <-sig:
				allOff()
				fmt.Println("done")
				return
			case <-time.After(1500 * time.Millisecond):
			}
		}
		allOff()
		fmt.Println("done")
	default:
		reg, err := strconv.ParseUint(mode, 16, 8)
		if err != nil {
			die("register %q: two hex digits, or all, walk or off", mode)
		}
		one(byte(reg))
		fmt.Printf("%#02x  %s\n", reg, regName(byte(reg)))
	}
}

// statusRegs are the five status LEDs' registers: red, green, blue (columns
// d, e, f) of LED 5 (row 0) to LED 1 (row 4).
var statusRegs = func() (r []byte) {
	for row := 0; row < 5; row++ {
		for col := 0xd; col <= 0xf; col++ {
			r = append(r, is31.Reg(row, col))
		}
	}
	return r
}()

// regName is a register's name: a face register's, or a status LED's
// channel; "?" for one Open let through that is neither.
func regName(reg byte) string {
	for _, r := range display.FaceRegs {
		if r.Addr == reg {
			return r.Name
		}
	}
	if is31.LEDReg(reg) {
		return fmt.Sprintf("status LED %d, %s", 5-reg>>4, [...]string{"red", "green", "blue"}[reg&0xf-0xd])
	}
	return "?"
}
