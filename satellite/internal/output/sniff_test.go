package output

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func testHead(t *testing.T, name string, n int) []byte {
	t.Helper()
	b, err := os.ReadFile(filepath.Join("testdata", name))
	if err != nil {
		t.Fatal(err)
	}
	return b[:min(n, len(b))]
}

// Kind names the three formats by their first bytes and nothing else; an
// MP3 is also known without its tag (a frame right at the start, as a
// cut copy has) and by the frame after an unknown tag.
func TestKind(t *testing.T) {
	wav := make([]byte, 64)
	copy(wav, "RIFF")
	copy(wav[8:], "WAVE")
	riff := make([]byte, 64)
	copy(riff, "RIFF")
	copy(riff[8:], "AVI ")
	mp3, _ := os.ReadFile(filepath.Join("testdata", "tone44s2.mp3"))
	tag := 10 + int(synchsafe(mp3[6:10])) // its ID3v2 tag
	for _, tc := range []struct {
		name string
		head []byte
		want string
	}{
		{"tone44s2.mp3", testHead(t, "tone44s2.mp3", 16<<10), "mp3"},
		{"tone44s2.flac", testHead(t, "tone44s2.flac", 16<<10), "flac"},
		{"tone48s2_24.flac", testHead(t, "tone48s2_24.flac", 100), "flac"},
		{"cbr48v1.mp3", testHead(t, "cbr48v1.mp3", 16<<10), "mp3"},
		{"wav", wav, "wav"},
		{"mp3 without tag", mp3[tag:], "mp3"},
		{"mp3 past junk", append(make([]byte, 700), mp3[tag:]...), "mp3"},
		{"riff but not wave", riff, ""},
		{"text", []byte("this is not music, not at all, not at all"), ""},
		{"empty", nil, ""},
	} {
		if got := Kind(tc.head); got != tc.want {
			t.Errorf("%s: %q, want %q", tc.name, got, tc.want)
		}
	}
}

// MP3HeadSize: the CBR 128 kbit/s test file is judged at its tag plus five
// minutes of frames (just over), a 320 kbit/s header at MP3Max, and no
// frame is no estimate.
func TestMP3HeadSize(t *testing.T) {
	mp3 := testHead(t, "tone44s2.mp3", 16<<10)
	n, ok := MP3HeadSize(mp3, 5*time.Minute)
	if !ok {
		t.Fatal("no estimate for an MP3 with a tag and frames")
	}
	want := int64(10+synchsafe(mp3[6:10])) + 5*60*128_000/8
	if n < want || n > want+want/50 {
		t.Errorf("128 kbit/s: %d, want about %d", n, want)
	}
	if n, ok := MP3HeadSize(mp3[102:], 5*time.Minute); !ok || n > 5*60*128_000/8*102/100 {
		t.Errorf("without the tag: %d %v", n, ok)
	}
	// a 320 kbit/s frame header: the most five minutes take
	h320 := mp3Header4(3, 320, 44100, false, false)
	f320, _ := parseMP3Frame(h320[:])
	frames := frames4(3, h320)
	n, ok = MP3HeadSize(frames, 5*time.Minute)
	if !ok || n < MP3Max || n > MP3Max+int64(f320.size) {
		t.Errorf("320 kbit/s: %d %v", n, ok)
	}
	// a short limit scales with the bitrate
	if n, _ = MP3HeadSize(frames, 30*time.Second); n > 30*320_000/8*102/100+int64(f320.size) {
		t.Errorf("30 s: %d", n)
	}
	if _, ok := MP3HeadSize([]byte("ID3\x03\x00\x00\x00\x00\x00\x00"), 5*time.Minute); ok {
		t.Error("a tag without a frame gave an estimate")
	}
	if _, ok := MP3HeadSize([]byte("not music at all, really not"), 5*time.Minute); ok {
		t.Error("junk gave an estimate")
	}
}

// FLACHeadDuration reads the length from STREAMINFO alone: the test files
// state what decoding them gives (1 s, 0.5 s and 0.4 s of 48 kHz frames).
func TestFLACHeadDuration(t *testing.T) {
	for name, want := range map[string]time.Duration{"tone44s2.flac": time.Second, "tone48m1.flac": 500 * time.Millisecond, "tone48s2_24.flac": 400 * time.Millisecond} {
		head := testHead(t, name, 4+4+34)
		d, ok := FLACHeadDuration(head)
		if !ok || d != want {
			t.Errorf("%s: %v %v, want %v", name, d, ok, want)
		}
	}
	if _, ok := FLACHeadDuration(testHead(t, "tone44s2.flac", 30)); ok {
		t.Error("a head too short for STREAMINFO gave a length")
	}
	if _, ok := FLACHeadDuration(testHead(t, "tone44s2.mp3", 64)); ok {
		t.Error("an MP3 gave a FLAC length")
	}
}
