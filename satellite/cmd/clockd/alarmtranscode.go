package main

import (
	"errors"
	"fmt"
	"io"
	"os"
	"time"

	"lenovo-satellite/internal/output"
	"lenovo-satellite/internal/web"
)

// errBadAudio wraps a decoder's verdict on a file: trying it again would
// fail the same way, so the copy is not retried until the file changes.
var errBadAudio = errors.New("no audio in the file")

// toFLAC24 writes the first limit of a WAV or FLAC file as mono 24 kHz
// 16-bit FLAC: through the player's own decoder (48 kHz stereo, so every
// format and rate it plays works here too), mixed to mono, the half-band
// (web.HalfBand24) and our encoder (web.FLACFile). cut: the file had more
// past limit. The decoder fills a 2 s buffer beside the encoder; once the
// limit is reached (or on an error) the buffer is aborted, which stops the
// decoder. A decoder error is errBadAudio unless it is a read error (the
// drive went), which comes through as it is.
func toFLAC24(src io.Reader, w io.WriteSeeker, limit time.Duration) (cut bool, err error) {
	buf := output.NewBuffer(2)
	done := make(chan error, 1)
	go func() { done <- output.Decode(src, buf) }()
	defer func() {
		buf.Abort() // a no-op once the decoder finished
		if derr := <-done; derr != nil && err == nil && !cut {
			var perr *os.PathError
			if errors.As(derr, &perr) {
				err = derr
			} else {
				err = fmt.Errorf("%w: %v", errBadAudio, derr)
			}
		}
	}()
	enc, err := web.NewFLACFile(w, 24000, 1)
	if err != nil {
		return false, err
	}
	hb := web.NewHalfBand24()
	want := int64(limit/time.Second)*24000 + int64(limit%time.Second)*24000/int64(time.Second)
	in := make([]float32, 9600*2) // 100 ms of stereo
	var mono []float32
	var out []int16
	eof := false
	for int64(enc.Samples()) < want && !eof {
		started := time.Now()
		n, ok := buf.Read(in)
		mono = mono[:0]
		for i := 0; i+1 < n; i += 2 {
			mono = append(mono, (in[i]+in[i+1])/2)
		}
		out = hb.Process(mono, out[:0])
		if eof = !ok; eof {
			out = hb.Flush(out) // the inputs the last outputs wait for count as silence
		}
		if k := min(int64(len(out)), want-int64(enc.Samples())); k > 0 {
			if err := enc.Write(out[:k], nil); err != nil {
				return false, err
			}
		}
		if n == 0 && !eof {
			time.Sleep(5 * time.Millisecond)
		} else if work := time.Since(started); work > 0 {
			// next to the voice pipeline on a 4x A53: at most about half a core
			time.Sleep(min(work, 50*time.Millisecond))
		}
	}
	cut = !eof
	return cut, enc.Close()
}
