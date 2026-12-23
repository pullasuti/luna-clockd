// micprobe: the Echo Dot 2's capture device raw, hw:0,24c (9 channels,
// S24_3LE at 16 kHz: six ring mics, the centre mic, the playback loopback L
// and R), for looking at the nine channels without clockd's chain in the
// way. clockd must not be running: it holds the device. Per second and
// channel the dBFS (rms) and the loudest spectral line of the mics' average
// and of the loopback; -raw keeps the frames.
//
//	micprobe [-seconds 5] [-raw file.s24]
//
// The device is opened as clockd opens it (localmic.OpenArray): the first
// read asks for the whole buffer, or the stream never starts on this kernel.
// A helper build for the Dot, like actl.
package main

import (
	"context"
	"flag"
	"fmt"
	"math"
	"math/cmplx"
	"os"
	"time"

	"github.com/yobert/alsa"

	"lenovo-satellite/internal/localmic"
)

const rate = 16000

func main() {
	seconds := flag.Int("seconds", 5, "how long to record")
	raw := flag.String("raw", "", "write the raw S24_3LE frames to this file")
	flag.Parse()
	var out *os.File
	if *raw != "" {
		var err error
		if out, err = os.Create(*raw); err != nil {
			die(err)
		}
		defer out.Close()
	}
	dev, cards, err := localmic.OpenArray()
	if err != nil {
		die(err)
	}
	defer func() { dev.Close(); alsa.CloseCards(cards) }()
	fmt.Printf("hw:0,24c open: %d bytes a frame, period 320, buffer 2560\n", dev.BytesPerFrame())

	ctx, cancel := context.WithTimeout(context.Background(), time.Duration(*seconds)*time.Second+2*time.Second)
	defer cancel()
	t0 := time.Now()
	go func() { // a stall is the EIO case: the stream never started
		<-ctx.Done()
		dev.Close()
	}()

	frameBytes := dev.BytesPerFrame()
	first := make([]byte, 2560*frameBytes)
	buf := make([]byte, 320*frameBytes)
	ch := make([][]int32, 9)
	var names = []string{"ring0", "ring1", "ring2", "ring3", "ring4", "ring5", "centre", "loopL", "loopR"}
	fmt.Print("second " + fmtLine("%7s", names...) + "   loudest line (mics' average, loopback)\n")
	for sec := 0; sec < *seconds; sec++ {
		for i := range ch {
			ch[i] = ch[i][:0]
		}
		for frames := 0; frames < rate; {
			b := buf
			if sec == 0 && frames == 0 {
				b = first // the whole buffer: the start threshold
			}
			start := time.Now()
			if err := dev.Read(b); err != nil {
				die(fmt.Errorf("read after %v: %w", time.Since(start).Round(time.Millisecond), err))
			}
			if out != nil {
				out.Write(b)
			}
			for i := 0; i+frameBytes <= len(b); i += frameBytes {
				for c := 0; c < 9; c++ {
					o := i + c*3
					ch[c] = append(ch[c], int32(b[o])|int32(b[o+1])<<8|int32(int8(b[o+2]))<<16)
				}
			}
			frames += len(b) / frameBytes
		}
		if sec == 0 {
			fmt.Fprintf(os.Stderr, "first read: %v after the open\n", time.Since(t0).Round(time.Millisecond))
		}
		vals := make([]string, 9)
		for c := range ch {
			vals[c] = fmt.Sprintf("%.1f", dbfs(ch[c]))
		}
		avg := make([]int32, len(ch[0]))
		for i := range avg {
			var s int32
			for c := 0; c < 7; c++ {
				s += ch[c][i]
			}
			avg[i] = s / 7
		}
		fa, pa := loudest(avg)
		fl, pl := loudest(ch[7])
		fmt.Printf("%6d %s   %5.0f Hz %6.1f dBFS, %5.0f Hz %6.1f dBFS\n", sec+1, fmtLine("%7s", vals...), fa, pa, fl, pl)
	}
}

func fmtLine(prefix string, v ...string) string {
	s := ""
	for _, x := range v {
		s += fmt.Sprintf(prefix, x) + " "
	}
	return s
}

// dbfs: the rms of a 24-bit channel in dBFS.
func dbfs(s []int32) float64 {
	if len(s) == 0 {
		return -999
	}
	var sum float64
	for _, v := range s {
		sum += float64(v) * float64(v)
	}
	return 20 * math.Log10(math.Sqrt(sum/float64(len(s)))/(1<<23)+1e-12)
}

// loudest: the strongest spectral line above 50 Hz of the first 4096
// samples (a Hann window, a radix-2 FFT): its frequency and amplitude dBFS.
func loudest(s []int32) (hz, db float64) {
	const n = 4096
	if len(s) < n {
		return 0, -999
	}
	a := make([]complex128, n)
	var wsum float64
	for i := range a {
		w := 0.5 - 0.5*math.Cos(2*math.Pi*float64(i)/n) // Hann
		wsum += w
		a[i] = complex(w*float64(s[i])/(1<<23), 0)
	}
	fft(a)
	best, kBest := 0.0, 0
	for k := 50 * n / rate; k < n/2; k++ {
		if m := cmplx.Abs(a[k]); m > best {
			best, kBest = m, k
		}
	}
	return float64(kBest) * rate / n, 20 * math.Log10(2*best/wsum+1e-12) // a line: amplitude 2|X|/sum(w)
}

// fft: an in-place radix-2 complex FFT.
func fft(a []complex128) {
	n := len(a)
	for i, j := 1, 0; i < n; i++ {
		bit := n >> 1
		for ; j&bit != 0; bit >>= 1 {
			j ^= bit
		}
		j ^= bit
		if i < j {
			a[i], a[j] = a[j], a[i]
		}
	}
	for size := 2; size <= n; size <<= 1 {
		half := size / 2
		w := cmplx.Exp(complex(0, -2*math.Pi/float64(size)))
		for start := 0; start < n; start += size {
			wk := complex(1, 0)
			for k := 0; k < half; k++ {
				u, v := a[start+k], a[start+k+half]*wk
				a[start+k], a[start+k+half] = u+v, u-v
				wk *= w
			}
		}
	}
}

func die(err error) {
	fmt.Fprintln(os.Stderr, "micprobe:", err)
	os.Exit(1)
}
