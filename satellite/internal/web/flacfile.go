package web

import (
	"crypto/md5"
	"encoding/binary"
	"fmt"
	"hash"
	"io"
)

// FLACFile is the lean encoder (flacstream.go) writing a FILE: 16-bit mono or
// stereo at rate Hz. Close writes the last (short) frame and completes
// STREAMINFO in place with the total samples and the MD5 of the audio, so
// decoders know the length and can seek (a live stream has neither).
type FLACFile struct {
	w   io.WriteSeeker
	f   *flacStream
	nch int
	n   uint64
	md5 hash.Hash
	pcm []byte // the samples as the MD5 is taken over them: little-endian, interleaved
}

// NewFLACFile starts a FLAC file on w (seekable).
func NewFLACFile(w io.WriteSeeker, rate, channels int) (*FLACFile, error) {
	if channels < 1 || channels > 2 {
		return nil, fmt.Errorf("flac: %d channels, want 1 or 2", channels)
	}
	f, err := newFLACStreamCh(w, rate, channels)
	if err != nil {
		return nil, err
	}
	return &FLACFile{w: w, f: f, nch: channels, md5: md5.New()}, nil
}

// Samples is how many samples per channel went in so far.
func (e *FLACFile) Samples() uint64 { return e.n }

// Write takes the next samples: l, and r with stereo.
func (e *FLACFile) Write(l, r []int16) error {
	if e.nch == 2 && len(r) != len(l) {
		return fmt.Errorf("flac: %d left and %d right samples", len(l), len(r))
	}
	e.pcm = e.pcm[:0]
	for i := range l {
		e.pcm = binary.LittleEndian.AppendUint16(e.pcm, uint16(l[i]))
		if e.nch == 2 {
			e.pcm = binary.LittleEndian.AppendUint16(e.pcm, uint16(r[i]))
		}
	}
	e.md5.Write(e.pcm)
	e.n += uint64(len(l))
	return e.f.write(l, r)
}

// Close writes the last (short) frame and completes STREAMINFO.
func (e *FLACFile) Close() error {
	if len(e.f.l) > 0 {
		if err := e.f.frame(); err != nil {
			return err
		}
	}
	if _, err := e.w.Seek(8, io.SeekStart); err != nil { // past "fLaC" and the block header
		return err
	}
	_, err := e.w.Write(streamInfo(e.f.rate, e.nch, e.n, e.md5.Sum(nil)))
	return err
}
