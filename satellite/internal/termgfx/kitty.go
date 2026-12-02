package termgfx

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/png"
	"strconv"
)

// The Kitty graphics protocol, experimental: kitty, ghostty, wezterm and
// konsole show pixel images this way, xterm and the Linux console do not.
// The codes are APC sequences that other terminals ignore, so the worst
// case is nothing shown, not a broken screen. Nothing here writes to a
// terminal: the TUI sends the bytes it gets, in one write.
//
// An image is not part of the text grid, so the cell renderer must leave
// its cells alone: write them once (spaces, or the text a view wants under
// a transparent image) and never repaint them while the image shows, or
// text lands on top of it. Send the image when it changes, not every frame:
// it is a PNG in 4 KB chunks. Delete it (KittyDelete) on a resize, a view
// change and on exit, before the next full redraw, or it stays where the
// terminal last put it. After any of these writes the TUI's idea of the
// cursor is stale: the terminal moves it after the image, so the next text
// must move the cursor first.

// KittyChunk is the largest base64 payload per escape code: the protocol's
// safe size for every terminal, and a multiple of 4.
const KittyChunk = 4096

// Kitty returns the codes that transmit img as a PNG (f=100) and display
// it at the cursor position, in cols x rows cells (0: the image's own
// size). id is the caller's image id, 1 to 4294967295, unique per image it
// may place again or delete (0: the terminal picks one, and it can do
// neither). The PNG goes in KittyChunk-byte base64 chunks with m=1 until
// the last one, m=0; the keys travel with the first code only; q=2
// silences the terminal's replies. The image appears when the last chunk
// arrives, so the cursor must be on the cell for its top-left corner by
// then: move it there first and write nothing in between.
func Kitty(img image.Image, id uint32, cols, rows int) []byte {
	var buf bytes.Buffer
	_ = png.Encode(&buf, img) // a bytes.Buffer cannot fail
	data := base64.StdEncoding.EncodeToString(buf.Bytes())
	out := make([]byte, 0, len(data)+len(data)/KittyChunk*8+64)
	for first := true; len(data) > 0; first = false {
		n := min(len(data), KittyChunk)
		out = append(out, "\x1b_G"...)
		if first {
			out = append(out, "a=T,f=100,i="...)
			out = strconv.AppendUint(out, uint64(id), 10)
			out = appendCells(out, cols, rows)
			out = append(out, ",q=2,m="...)
		} else {
			// the later codes carry the m key only, with no leading comma
			out = append(out, 'm', '=')
		}
		if n == len(data) {
			out = append(out, '0')
		} else {
			out = append(out, '1')
		}
		out = append(out, ';')
		out = append(out, data[:n]...)
		out = append(out, "\x1b\\"...)
		data = data[n:]
	}
	return out
}

// KittyPlace shows an image transmitted earlier as id again, at the
// cursor, in cols x rows cells (0: the image's own size), without resending
// its data (a=p). The terminal no longer has it after KittyDelete or its
// own restart: that answer is silenced, and the caller notices and sends
// Kitty again.
func KittyPlace(id uint32, cols, rows int) []byte {
	out := append([]byte(nil), "\x1b_Ga=p,i="...)
	out = strconv.AppendUint(out, uint64(id), 10)
	out = appendCells(out, cols, rows)
	return append(out, ",q=2\x1b\\"...)
}

// KittyDelete removes every placement of the image id from the screen and
// frees its data (d=I): KittyPlace cannot show it again, Kitty can.
func KittyDelete(id uint32) []byte {
	out := append([]byte(nil), "\x1b_Ga=d,d=I,i="...)
	out = strconv.AppendUint(out, uint64(id), 10)
	return append(out, ",q=2\x1b\\"...)
}

// appendCells adds c and r keys for a cell box, when given.
func appendCells(out []byte, cols, rows int) []byte {
	if cols > 0 {
		out = append(out, ",c="...)
		out = strconv.AppendInt(out, int64(cols), 10)
	}
	if rows > 0 {
		out = append(out, ",r="...)
		out = strconv.AppendInt(out, int64(rows), 10)
	}
	return out
}
