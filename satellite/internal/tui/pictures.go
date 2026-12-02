package tui

import (
	"fmt"
	"strconv"

	"lenovo-satellite/internal/faceimg"
	"lenovo-satellite/internal/termgfx"
)

// The face as a picture (Kitty graphics), after each frame's text: each
// look of the face is sent once and kept in the terminal under an id, so
// the colon's blink and a minute's change re-show a kept picture with a
// few bytes instead of sending a PNG twice a second. A picture leaves when
// the frame wants none (another tab, a list or dialog open, f), the screen
// was cleared (a resize, Ctrl-L), and on exit.

const maxPictures = 8 // looks kept in the terminal (the colon on and off, the last minutes)

type pictureCache struct {
	ids   map[string]uint32
	order []string // oldest first
	next  uint32
	shown string // what is on the screen now ("": nothing)
	used  bool   // a picture was ever sent: clean up on exit
}

// kitty control codes the encoder doesn't have
const (
	kittyHideAll  = "\x1b_Ga=d,d=a,q=2\x1b\\" // every placement goes, the pictures stay kept
	kittyForget   = "\x1b_Ga=d,d=A,q=2\x1b\\" // every placement and picture
	pictureIDBase = 7100                      // our ids, clear of other programs' low ones
)

// showPicture puts the frame's picture on the screen, or takes it away.
func (a *App) showPicture() {
	pc := &a.pics
	want := a.Model.Picture
	if a.rend.Cleared() {
		pc.shown = "" // a clear took it with it (or should have)
	}
	if want == nil {
		if pc.shown != "" {
			a.Out.Write([]byte(kittyHideAll))
			pc.shown = ""
		}
		return
	}
	f := want.Face
	look := fmt.Sprint(f.A, f.B, f.LEDs, f.Brightness, f.NightLight, want.PxW, want.Cols, want.Rows)
	spot := look + fmt.Sprint(want.X, want.Y)
	if spot == pc.shown {
		return
	}
	if pc.ids == nil {
		pc.ids = map[string]uint32{}
	}
	var out []byte
	if pc.shown != "" {
		out = append(out, kittyHideAll...)
	}
	out = append(out, "\x1b["...)
	out = strconv.AppendInt(out, int64(want.Y+1), 10)
	out = append(out, ';')
	out = strconv.AppendInt(out, int64(want.X+1), 10)
	out = append(out, 'H')
	if id, ok := pc.ids[look]; ok {
		out = append(out, termgfx.KittyPlace(id, want.Cols, want.Rows)...)
	} else {
		if len(pc.order) >= maxPictures { // the oldest look goes
			old := pc.order[0]
			pc.order = pc.order[1:]
			out = append(out, termgfx.KittyDelete(pc.ids[old])...)
			delete(pc.ids, old)
		}
		pc.next++
		id := pictureIDBase + pc.next
		th := faceimg.DefaultTheme
		th.Transparent, th.Body = true, true // the terminal's background around the clock, its own dark body inside
		out = append(out, termgfx.Kitty(faceimg.Render(f, want.PxW, th), id, want.Cols, want.Rows)...)
		pc.ids[look] = id
		pc.order = append(pc.order, look)
	}
	a.Out.Write(out)
	a.rend.CursorLost() // the terminal moved it past the picture
	pc.shown, pc.used = spot, true
}

// forgetPictures removes ours from the terminal (on exit).
func (a *App) forgetPictures() {
	if a.pics.used {
		a.Out.Write([]byte(kittyForget))
		a.pics = pictureCache{}
	}
}
