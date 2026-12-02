package web

import (
	"bytes"
	"crypto/md5"
	"encoding/binary"
	"io"
	"math"
	"math/rand"
	"os"
	"path/filepath"
	"testing"

	"github.com/mewkiz/flac"
)

// encodeFile writes l (and r) through FLACFile into a new file in dir and
// returns the file's bytes.
func encodeFile(t *testing.T, dir string, nch int, l, r []int16) []byte {
	t.Helper()
	p := filepath.Join(dir, "a.flac")
	f, err := os.Create(p)
	if err != nil {
		t.Fatal(err)
	}
	enc, err := NewFLACFile(f, 24000, nch)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < len(l); i += 1000 { // pieces that don't line up with frames
		k := min(i+1000, len(l))
		if err := enc.Write(l[i:k], r[i:k]); err != nil {
			t.Fatal(err)
		}
	}
	if enc.Samples() != uint64(len(l)) {
		t.Errorf("%d channels: %d samples counted, want %d", nch, enc.Samples(), len(l))
	}
	if err := enc.Close(); err != nil {
		t.Fatal(err)
	}
	f.Close()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	return b
}

// A mono and a stereo file come out of a reference decoder sample for sample,
// and STREAMINFO says the length, the channels and the audio's MD5.
func TestFLACFile(t *testing.T) {
	dir := t.TempDir()
	for _, nch := range []int{1, 2} {
		const n = 2*flacBlock + 123
		rng := rand.New(rand.NewSource(int64(nch)))
		l, r := make([]int16, n), make([]int16, n)
		for i := range l {
			a := 12000 * math.Sin(2*math.Pi*440*float64(i)/24000)
			b := 9000*math.Sin(2*math.Pi*660*float64(i)/24000) - float64(i%7)
			switch i / flacBlock {
			case 1:
				b = a
				if nch == 1 {
					a = 0
				}
			case 2:
				a, b = rng.NormFloat64()*3000, rng.NormFloat64()*3000
			}
			l[i], r[i] = int16(a), int16(b)
		}
		want := md5.New()
		for i := range l {
			var b [4]byte
			binary.LittleEndian.PutUint16(b[:2], uint16(l[i]))
			want.Write(b[:2])
			if nch == 2 {
				binary.LittleEndian.PutUint16(b[2:], uint16(r[i]))
				want.Write(b[2:])
			}
		}
		data := encodeFile(t, dir, nch, l, r)
		st, err := flac.New(bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		si := st.Info
		if si.SampleRate != 24000 || int(si.NChannels) != nch || si.BitsPerSample != 16 || si.NSamples != n {
			t.Errorf("%d channels: STREAMINFO %+v", nch, si)
		}
		if !bytes.Equal(si.MD5sum[:], want.Sum(nil)) {
			t.Errorf("%d channels: MD5 %x, want %x", nch, si.MD5sum, want.Sum(nil))
		}
		k := 0
		for {
			fr, err := st.ParseNext() // checks both CRCs
			if err == io.EOF {
				break
			}
			if err != nil {
				t.Fatalf("%d channels, frame after %d samples: %v", nch, k, err)
			}
			if len(fr.Subframes) != nch {
				t.Fatalf("%d channels: a frame with %d subframes", nch, len(fr.Subframes))
			}
			for j := 0; j < fr.Subframes[0].NSamples; j++ {
				if int32(l[k]) != fr.Subframes[0].Samples[j] || (nch == 2 && int32(r[k]) != fr.Subframes[1].Samples[j]) {
					t.Fatalf("%d channels, sample %d: got %v, want %d/%d", nch, k, fr.Subframes[0].Samples[j], l[k], r[k])
				}
				k++
			}
		}
		if k != n {
			t.Errorf("%d channels: %d samples decoded, want %d", nch, k, n)
		}
		t.Logf("%d channels: FLAC %d bytes = %.0f %% of 16-bit PCM", nch, len(data), 100*float64(len(data))/float64(2*nch*k))
	}
}

// an empty file is a valid FLAC of length 0; bad channel counts are refused
func TestFLACFileEmpty(t *testing.T) {
	data := encodeFile(t, t.TempDir(), 1, nil, nil)
	st, err := flac.New(bytes.NewReader(data))
	if err != nil || st.Info.NSamples != 0 {
		t.Fatalf("empty file: %v %+v", err, st)
	}
	if _, err := NewFLACFile(nil, 24000, 3); err == nil {
		t.Error("3 channels accepted")
	}
	f, _ := os.Create(filepath.Join(t.TempDir(), "x.flac"))
	defer f.Close()
	enc, _ := NewFLACFile(f, 24000, 2)
	if err := enc.Write([]int16{1, 2}, []int16{1}); err == nil {
		t.Error("unequal channels accepted")
	}
}
