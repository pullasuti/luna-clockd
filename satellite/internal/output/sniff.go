package output

import (
	"bytes"
	"time"
)

// Kind is what the first bytes of a file hold, by the rules Decode picks
// its decoder by: "mp3", "flac", "wav", or "" (nothing we play). A WAV must
// be a RIFF WAVE one; an MP3 starts with an ID3v2 tag or a frame (a frame
// followed by another one, see findMP3Sync).
func Kind(head []byte) string {
	switch {
	case bytes.HasPrefix(head, []byte("fLaC")):
		return "flac"
	case bytes.HasPrefix(head, []byte("RIFF")) && bytes.HasPrefix(head[8:], []byte("WAVE")):
		return "wav"
	case bytes.HasPrefix(head, []byte("ID3")):
		return "mp3"
	}
	if isMP3(head) || findMP3Sync(head) >= 0 {
		return "mp3"
	}
	return ""
}

// FLACHeadDuration is the length a FLAC file states in its STREAMINFO
// (always its first metadata block, right after "fLaC"): for judging a
// file by its head alone, where the other blocks (cover art) may run past
// it. ok is false when head is too short or says nothing.
func FLACHeadDuration(head []byte) (d time.Duration, ok bool) {
	if len(head) < 4+4+34 || string(head[:4]) != "fLaC" {
		return 0, false
	}
	b := head[8:] // the STREAMINFO body: sizes, then rate, channels, bits, samples
	rate := int(b[10])<<12 | int(b[11])<<4 | int(b[12])>>4
	total := uint64(b[13]&0x0F)<<32 | uint64(b[14])<<24 | uint64(b[15])<<16 | uint64(b[16])<<8 | uint64(b[17])
	if rate == 0 || total == 0 {
		return 0, false
	}
	return time.Duration(total) * time.Second / time.Duration(rate), true
}

// MP3HeadSize is the most the first limit of an MP3 takes, judged by its
// first frame's bitrate: the ID3v2 tag plus limit seconds of frames (a
// little over, for padding), never more than the tag and MP3Max. ok is
// false when head (the file's first bytes) shows a tag but no frame after
// it, or no frame at all: then only MP3Max is certain.
func MP3HeadSize(head []byte, limit time.Duration) (n int64, ok bool) {
	var tag int64
	rest := head
	if len(rest) >= 10 && string(rest[:3]) == "ID3" && rest[3] >= 2 && rest[3] <= 4 {
		tag = 10 + int64(synchsafe(rest[6:10]))
		if rest[5]&0x10 != 0 {
			tag += 10 // a footer
		}
		if int(tag) < len(rest) {
			rest = rest[tag:]
		} else {
			rest = nil // the tag fills head: no frame in sight
		}
	}
	i := findMP3Sync(rest)
	if i < 0 {
		return 0, false
	}
	f, _ := parseMP3Frame(rest[i:])
	audio := int64(limit.Seconds()*float64(f.bitrate)/8*1.01) + int64(f.size)
	return tag + min(audio, MP3Max), true
}
