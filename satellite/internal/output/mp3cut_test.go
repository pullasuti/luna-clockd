package output

import (
	"bytes"
	"errors"
	"os"
	"testing"
	"time"
)

// mp3Header4 makes a Layer III frame header: ver is 3 (MPEG-1), 2 (MPEG-2)
// or 0 (MPEG-2.5); kbit the bitrate, rate the sample rate; no CRC.
func mp3Header4(ver byte, kbit, rate int, pad, mono bool) [4]byte {
	vi := map[byte]int{3: 0, 2: 1, 0: 2}[ver]
	bi, ri := byte(0), byte(0)
	for i, v := range mp3BitrateL[boolInt(ver != 3)] {
		if i > 0 && v == kbit {
			bi = byte(i)
		}
	}
	for i, v := range mp3Rates[vi] {
		if v == rate {
			ri = byte(i)
		}
	}
	h := [4]byte{0xFF, 0xE0 | ver<<3 | 0x02 | 0x01, bi<<4 | ri<<2, 0}
	if pad {
		h[2] |= 2
	}
	if mono {
		h[3] = 0xC0
	}
	return h
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

// frames4 makes n frames with header h, filled with a pattern.
func frames4(n int, h [4]byte) []byte {
	f, _ := parseMP3Frame(h[:])
	var out []byte
	for i := range n {
		fr := append([]byte{}, h[:]...)
		for len(fr) < f.size {
			fr = append(fr, byte(i+1), byte(len(fr)*3))
		}
		out = append(out, fr[:f.size]...)
	}
	return out
}

func cutTo(t *testing.T, in []byte, limit time.Duration) ([]byte, bool, error) {
	t.Helper()
	var out bytes.Buffer
	n, cut, err := CutMP3(&out, bytes.NewReader(in), limit)
	if err == nil && int64(out.Len()) != n {
		t.Fatalf("wrote %d, reports %d", out.Len(), n)
	}
	return out.Bytes(), cut, err
}

var errFull = errors.New("no room")

// limitWriter takes left bytes, then fails (a budget's cap, a full disk).
type limitWriter struct{ left int64 }

func (l *limitWriter) Write(p []byte) (int, error) {
	if int64(len(p)) > l.left {
		return 0, errFull
	}
	l.left -= int64(len(p))
	return len(p), nil
}

// A write that fails comes back as that error, never as the file's end: a
// cut short by the writer must not pass for a complete copy.
func TestCutMP3WriteError(t *testing.T) {
	h := mp3Header4(3, 128, 44100, false, false)
	f, _ := parseMP3Frame(h[:])
	in := append(id3v2([]byte("tag"), false), frames4(10, h)...)
	in = append(in, append([]byte("TAG"), make([]byte, 125)...)...) // an ID3v1 tag at the end
	for _, left := range []int64{0, 20, 102, 102 + int64(f.size)*3, int64(len(in)) - 1} {
		if _, _, err := CutMP3(&limitWriter{left: left}, bytes.NewReader(in), time.Hour); !errors.Is(err, errFull) {
			t.Errorf("room for %d bytes: %v, want the write error", left, err)
		}
	}
	if _, _, err := CutMP3(&limitWriter{left: int64(len(in))}, bytes.NewReader(in), time.Hour); err != nil {
		t.Errorf("room for all: %v", err)
	}
}

// id3v2 is an ID3v2.3 tag: the header, the body and (with the footer flag) the
// footer, a copy of the header.
func id3v2(body []byte, footer bool) []byte {
	n := len(body)
	tag := []byte{'I', 'D', '3', 3, 0, 0, byte(n >> 21 & 0x7F), byte(n >> 14 & 0x7F), byte(n >> 7 & 0x7F), byte(n & 0x7F)}
	if footer {
		tag[5] = 0x10
	}
	tag = append(tag, body...)
	if footer {
		tag = append(tag, tag[:10]...)
	}
	return tag
}

var id3v1 = append([]byte("TAG"), make([]byte, 125)...)

func frameDur(h [4]byte) time.Duration {
	f, _ := parseMP3Frame(h[:])
	return time.Duration(f.samples) * time.Second / time.Duration(f.rate)
}

func TestCutMP3CBR(t *testing.T) {
	h := mp3Header4(3, 128, 44100, false, false)
	in := frames4(10, h) // 10 x 1152 samples = 261 ms
	f, _ := parseMP3Frame(h[:])
	one := frameDur(h)
	// short file: whole, byte for byte
	if out, cut, err := cutTo(t, in, time.Hour); err != nil || cut || !bytes.Equal(out, in) {
		t.Errorf("whole: cut=%v err=%v equal=%v", cut, err, bytes.Equal(out, in))
	}
	// the cut falls on the first frame boundary at or after the limit
	for _, tc := range []struct {
		limit  time.Duration
		frames int
	}{
		{one, 1},         // exactly on a boundary
		{one * 3 / 2, 2}, // mid-frame: a frame that starts before the limit counts whole
		{one * 9, 9},     // one less than the file
		{one * 10, 10},   // the whole file: no cut
		{one * 11, 10},   // past the end
	} {
		out, cut, err := cutTo(t, in, tc.limit)
		if err != nil || !bytes.Equal(out, in[:tc.frames*f.size]) || cut != (tc.frames < 10) {
			t.Errorf("limit %v: %d bytes (want %d), cut=%v (want %v), err=%v", tc.limit, len(out), tc.frames*f.size, cut, tc.frames < 10, err)
		}
	}
	// five minutes at 320 kbit/s: about MP3Max bytes of frames (one frame
	// may start just before the mark)
	h320 := mp3Header4(3, 320, 32000, false, false)
	long := frames4(5*60*32000/1152+5, h320)
	out, cut, err := cutTo(t, long, 5*time.Minute)
	if f, _ := parseMP3Frame(h320[:]); err != nil || !cut || int64(len(out)) > MP3Max+int64(f.size) || int64(len(out)) < MP3Max-int64(f.size) {
		t.Errorf("5 min: %d bytes (about %d), cut=%v, err=%v", len(out), MP3Max, cut, err)
	}
}

func TestCutMP3VBR(t *testing.T) {
	// bitrates 8..320 and padding mixed; MPEG-1 stereo, MPEG-2 and 2.5 mono:
	// every frame keeps its own size
	hs := [][4]byte{mp3Header4(3, 320, 44100, true, false), mp3Header4(3, 32, 44100, false, false),
		mp3Header4(3, 192, 48000, false, true), mp3Header4(2, 64, 22050, false, true), mp3Header4(0, 8, 11025, true, true)}
	var in []byte
	var ends []int // byte offset of each frame's end
	var durs []time.Duration
	for i := range 40 {
		in = append(in, frames4(1, hs[i%len(hs)])...)
		ends = append(ends, len(in))
		durs = append(durs, frameDur(hs[i%len(hs)]))
	}
	if out, cut, err := cutTo(t, in, time.Hour); err != nil || cut || !bytes.Equal(out, in) {
		t.Errorf("whole: cut=%v err=%v equal=%v", cut, err, bytes.Equal(out, in))
	}
	var seven time.Duration // when the 8th frame starts
	for _, d := range durs[:7] {
		seven += d
	}
	for _, tc := range []struct {
		limit  time.Duration
		frames int
	}{
		{seven - time.Nanosecond, 7}, {seven, 7}, {seven + durs[7]/2, 8}, {seven + durs[7] - time.Nanosecond, 8},
	} {
		out, cut, err := cutTo(t, in, tc.limit)
		if err != nil || !cut || !bytes.Equal(out, in[:ends[tc.frames-1]]) {
			t.Errorf("limit %v: %d bytes, want %d (%d frames); cut=%v err=%v", tc.limit, len(out), ends[tc.frames-1], tc.frames, cut, err)
		}
	}
}

func TestCutMP3Tags(t *testing.T) {
	h := mp3Header4(3, 128, 44100, false, false)
	frames := frames4(6, h)
	f, _ := parseMP3Frame(h[:])
	three := 3 * frameDur(h)
	for _, footer := range []bool{false, true} {
		tag := id3v2(bytes.Repeat([]byte("x"), 300), footer)
		in := append(append([]byte{}, tag...), frames...)
		out, cut, err := cutTo(t, in, time.Hour)
		if err != nil || cut || !bytes.Equal(out, in) {
			t.Errorf("v2 footer=%v whole: cut=%v err=%v equal=%v", footer, cut, err, bytes.Equal(out, in))
		}
		want := append(append([]byte{}, tag...), frames[:3*f.size]...)
		if out, cut, err = cutTo(t, in, three); err != nil || !cut || !bytes.Equal(out, want) {
			t.Errorf("v2 footer=%v cut: %d bytes, want %d; cut=%v err=%v", footer, len(out), len(want), cut, err)
		}
	}
	// ID3v1: kept with a complete copy, dropped with a cut
	in := append(append([]byte{}, frames...), id3v1...)
	if out, cut, err := cutTo(t, in, time.Hour); err != nil || cut || !bytes.Equal(out, in) {
		t.Errorf("v1 whole: cut=%v err=%v equal=%v", cut, err, bytes.Equal(out, in))
	}
	if out, cut, err := cutTo(t, in, three); err != nil || !cut || !bytes.Equal(out, frames[:3*f.size]) {
		t.Errorf("v1 cut: %d bytes, cut=%v err=%v", len(out), cut, err)
	}
	// both tags, whole
	in = append(append(id3v2([]byte("abc"), false), frames...), id3v1...)
	if out, cut, err := cutTo(t, in, time.Hour); err != nil || cut || !bytes.Equal(out, in) {
		t.Errorf("v2+v1 whole: cut=%v err=%v equal=%v", cut, err, bytes.Equal(out, in))
	}
	// a tag longer than the file
	if _, _, err := cutTo(t, id3v2([]byte("abc"), false)[:10], time.Hour); err == nil {
		t.Error("a truncated tag accepted")
	}
}

func TestCutMP3Junk(t *testing.T) {
	h := mp3Header4(3, 128, 44100, false, false)
	f, _ := parseMP3Frame(h[:])
	frames := frames4(6, h)
	// junk before the first frame, with a false sync that nothing follows
	junk := append([]byte("junk before the music \xff\xfb\x90\x00 and more junk "), frames...)
	if out, cut, err := cutTo(t, junk, time.Hour); err != nil || cut || !bytes.Equal(out, frames) {
		t.Errorf("junk before: %d bytes, cut=%v err=%v", len(out), cut, err)
	}
	// a torn frame in the middle: skipped to the next header
	in := append([]byte{}, frames[:2*f.size]...)
	in = append(in, frames[2*f.size : 3*f.size][:100]...)
	in = append(in, frames[3*f.size:]...)
	want := append(append([]byte{}, frames[:2*f.size]...), frames[3*f.size:]...)
	if out, _, err := cutTo(t, in, time.Hour); err != nil || !bytes.Equal(out, want) {
		t.Errorf("torn: %d bytes err=%v", len(out), err)
	}
	// the source ends inside a frame: that is what there is, no error
	if out, cut, err := cutTo(t, frames[:4*f.size+50], time.Hour); err != nil || cut || !bytes.Equal(out, frames[:4*f.size+50]) {
		t.Errorf("truncated source: %d bytes cut=%v err=%v", len(out), cut, err)
	}
	// nothing that is audio
	for _, in := range [][]byte{{}, []byte("no frames here at all"), id3v2([]byte("abc"), false),
		append([]byte("ID3\x03\x00\x00\x00\x00\x00\x00\x00"), []byte("junk")...), frames4(1, h)[:3]} {
		if _, _, err := cutTo(t, in, time.Hour); !errors.Is(err, ErrNoFrame) {
			t.Errorf("%q: err=%v, want ErrNoFrame", in, err)
		}
	}
}

// The fixtures: a cut copy is a byte prefix of the file ending on a frame
// boundary, decodes to the cut length and keeps the tone; no limit copies
// the file as it is.
func TestCutMP3Fixtures(t *testing.T) {
	for _, tc := range []struct {
		name string
		hz   float64
	}{
		{"tone44s2.mp3", 1000}, {"vbr22m1.mp3", 440}, {"cbr48v1.mp3", 1000},
	} {
		in, err := os.ReadFile("testdata/" + tc.name)
		if err != nil {
			t.Fatal(err)
		}
		if out, cut, err := cutTo(t, in, time.Hour); err != nil || cut || !bytes.Equal(out, in) {
			t.Errorf("%s whole: cut=%v err=%v equal=%v", tc.name, cut, err, bytes.Equal(out, in))
		}
		out, cut, err := cutTo(t, in, time.Second)
		if err != nil || !cut || !bytes.HasPrefix(in, out) {
			t.Fatalf("%s cut: %d of %d bytes, cut=%v err=%v prefix=%v", tc.name, len(out), len(in), cut, err, bytes.HasPrefix(in, out))
		}
		if _, ok := parseMP3Frame(in[len(out):]); !ok { // a boundary: the next header follows at once
			t.Errorf("%s: the cut is not at a frame boundary", tc.name)
		}
		b := NewBuffer(30)
		if err := Decode(bytes.NewReader(out), b); err != nil {
			t.Fatalf("%s: decode: %v", tc.name, err)
		}
		pcm := drain(b)
		if sec := float64(len(pcm)/2) / Rate; sec < 1.0 || sec > 1.05 {
			t.Errorf("%s: the cut copy is %.3f s, want 1.0-1.05", tc.name, sec)
		}
		if r := toneRatio(pcm, tc.hz); r < 0.9 {
			t.Errorf("%s: %.0f Hz holds %.2f of the power", tc.name, tc.hz, r)
		}
	}
}
