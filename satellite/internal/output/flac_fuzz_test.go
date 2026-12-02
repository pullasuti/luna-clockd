package output

import (
	"bytes"
	"math"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

// The Sendspin chunk decoder on any header and any two chunks: no panic,
// stereo finite samples, the kept tail is the tail of what was fed, and
// two chunks give the samples that the same bytes in one chunk give (a
// frame may straddle a chunk boundary; that must not change the decode).
func FuzzFLACChunkDecode(f *testing.F) {
	raw, err := os.ReadFile(filepath.Join("testdata", "tone48m1.flac"))
	if err != nil {
		f.Fatal(err)
	}
	off := 4 // "fLaC" then the metadata blocks (splitFLAC's walk)
	for raw[off]&0x80 == 0 {
		off += 4 + int(raw[off+1])<<16 + int(raw[off+2])<<8 + int(raw[off+3])
	}
	off += 4 + int(raw[off+1])<<16 + int(raw[off+2])<<8 + int(raw[off+3])
	header, frames := raw[:off], raw[off:]
	f.Add(header, frames, []byte(nil))
	f.Add(header, frames[:4100], frames[4100:])
	f.Add(header, frames[:53], frames[53:6000])
	f.Add(header, frames[:20], frames[20:400])
	f.Add(header, []byte("fLaC"), frames[:400])
	f.Add([]byte("not a header"), frames, frames)
	f.Add(header, frames[:6000], append(bytes.Clone(frames[6000:9000]), 0xff))
	f.Fuzz(func(t *testing.T, header, a, b []byte) {
		d, err := NewFLACChunkDecoder(header)
		if err != nil {
			t.Skip()
		}
		first, err := d.Decode(a)
		if err != nil {
			return // a broken frame ends the stream; nothing more to say about it
		}
		checkStereo(t, first)
		if len(d.leftover) > len(a) || !bytes.HasSuffix(a, d.leftover) {
			t.Errorf("kept %d bytes that are not the tail of the chunk", len(d.leftover))
		}
		second, err := d.Decode(b)
		if err != nil {
			return
		}
		checkStereo(t, second)

		d2, _ := NewFLACChunkDecoder(header)
		whole, err := d2.Decode(append(append([]byte(nil), a...), b...))
		if err != nil {
			t.Fatalf("in two chunks the bytes decode, in one: %v", err)
		}
		both := append(append([]float32(nil), first...), second...)
		checkStereo(t, whole)
		if len(whole) != len(both) || !reflect.DeepEqual(whole, both) {
			t.Errorf("%d samples in two chunks, %d in one (first differ at %d)", len(both), len(whole), firstDiff(whole, both))
		}
	})
}

// checkStereo: interleaved pairs of finite samples.
func checkStereo(t *testing.T, s []float32) {
	t.Helper()
	if len(s)%2 != 0 {
		t.Errorf("%d samples: not stereo pairs", len(s))
	}
	for i, v := range s {
		if math.IsNaN(float64(v)) || math.IsInf(float64(v), 0) {
			t.Errorf("sample %d is %v", i, v)
			break
		}
	}
}

func firstDiff(a, b []float32) int {
	for i := 0; i < len(a) && i < len(b); i++ {
		if a[i] != b[i] {
			return i
		}
	}
	return min(len(a), len(b))
}
