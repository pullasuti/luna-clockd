// Command clocktui is the clock's web UI as a terminal program: the clock's
// face in ASCII digits, LED chips, the services and the next alarm, over
// clockd's web API. Nothing here tries to be the web page: text does what
// text does well (columns, lists, LEDs as [*] [ ] [?] [!]) and leaves the
// rest.
//
//	clocktui [-addr http://127.0.0.1:18080] [-login] [-no-session]
//	         [-no-color | -plain] [-no-motion] [-no-intro]
//	clocktui -render FILE [-size 80x24]      one frame as text, no terminal
//
// From a PC: adb -s <serial> forward tcp:18080 tcp:80, then clocktui (the
// default address). On the clock's own console: clocktui -addr http://127.0.0.1.
// The first run shows a code: hold the clock's action button to approve it.
package main

import (
	"os"

	"lenovo-satellite/internal/tuicmd"
)

// version is set at build time (-ldflags "-X main.version=1.7.5").
var version = "dev"

func main() {
	os.Exit(tuicmd.Main("clocktui", os.Args[1:], version, "http://127.0.0.1:18080"))
}
