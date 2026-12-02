package output

import (
	"bufio"
	"errors"
	"io"
	"time"
)

// ErrNoFrame: an MP3 without a single Layer III frame.
var ErrNoFrame = errors.New("mp3: no frame found")

// MP3Max is the most the frames of a five-minute MP3 take: 320 kbit/s. A tag
// comes on top.
const MP3Max = 5 * 60 * 320_000 / 8

// CutMP3 copies the start of an MP3 to w without re-encoding: the ID3v2 tag,
// then whole frames, every frame that begins before limit (so a long file is
// cut at a frame boundary at or after limit). A file that fits is copied
// whole, its ID3v1 tag included. A frame only counts when another frame (or
// the ID3v1 tag, or the end of the file) follows it: a header with anything
// else after it is a chance sync in junk or a torn frame, and the bytes up to
// the next header are skipped. Reports how many bytes were written and
// whether the file had more audio past the cut. A file without any frame is
// ErrNoFrame.
func CutMP3(w io.Writer, r io.Reader, limit time.Duration) (n int64, cut bool, err error) {
	br := bufio.NewReaderSize(r, 64<<10)
	if b, err := br.Peek(10); err == nil && string(b[:3]) == "ID3" && b[3] >= 2 && b[3] <= 4 {
		tag := int64(10 + synchsafe(b[6:10]))
		if b[5]&0x10 != 0 {
			tag += 10 // a footer
		}
		m, err := io.CopyN(w, br, tag)
		n += m
		if err != nil {
			if errors.Is(err, io.EOF) {
				return n, false, errors.New("mp3: the ID3v2 tag is longer than the file")
			}
			return n, false, err // the write failed
		}
	}
	var elapsed float64 // seconds of audio copied
	frames := 0
	for {
		b, err := br.Peek(4)
		if err != nil {
			if frames == 0 {
				return n, false, ErrNoFrame
			}
			return n, false, nil // the end
		}
		h, ok := parseMP3Frame(b)
		if ok {
			if nb, err := br.Peek(h.size + 4); err == nil { // else the file ends with this frame
				next := nb[h.size:] // what follows the frame (header included)
				if _, ok2 := parseMP3Frame(next); !ok2 && string(next[:3]) != "TAG" {
					ok = false
				}
			}
		}
		if !ok {
			if string(b[:3]) == "TAG" {
				if _, err := br.Peek(128); err == nil {
					m, werr := io.CopyN(w, br, 128)
					n += m
					if werr != nil && !errors.Is(werr, io.EOF) {
						return n, false, werr
					}
					return n, false, nil // the ID3v1 tag ends a complete file
				}
			}
			br.Discard(1)
			continue
		}
		if limit > 0 && elapsed >= limit.Seconds() {
			return n, true, nil // a frame starts here: there is more
		}
		m, err := io.CopyN(w, br, int64(h.size))
		n += m
		if err != nil {
			if errors.Is(err, io.EOF) {
				return n, false, nil // the file ends inside this frame: that is what there is
			}
			return n, false, err // the write failed
		}
		elapsed += float64(h.samples) / float64(h.rate)
		frames++
	}
}
