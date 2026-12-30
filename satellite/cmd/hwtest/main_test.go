package main

import (
	"encoding/binary"
	"math"
	"testing"

	"github.com/yobert/alsa"
)

// The WAV header matches the format rec wrote: 16 or 32 bits a sample, the
// channel count and the rate in the byte rate and the block align, and the
// data's size in both places; and the samples read back as they were
// written, 16-bit in the top of a float, 32-bit at full scale.
func TestWavHeader(t *testing.T) {
	for _, c := range []struct {
		width, ch, rate, n int
	}{
		{4, 2, 16000, 4096 * 8}, {2, 3, 48000, 320 * 3 * 2}, {2, 1, 16000, 160 * 2}, {4, 1, 48000, 1024 * 4},
	} {
		h := wavHeader(c.n, c.ch, c.rate, c.width)
		if string(h[:4]) != "RIFF" || binary.LittleEndian.Uint32(h[4:]) != uint32(36+c.n) || string(h[8:16]) != "WAVEfmt " || string(h[36:40]) != "data" {
			t.Errorf("%d bytes, %d ch, %d Hz: the frame's sizes %d and %d", c.width, c.ch, c.rate, binary.LittleEndian.Uint32(h[4:]), binary.LittleEndian.Uint32(h[40:]))
		}
		if binary.LittleEndian.Uint32(h[16:]) != 16 || binary.LittleEndian.Uint16(h[20:]) != 1 || binary.LittleEndian.Uint16(h[22:]) != uint16(c.ch) ||
			binary.LittleEndian.Uint32(h[24:]) != uint32(c.rate) || binary.LittleEndian.Uint32(h[28:]) != uint32(c.rate*c.ch*c.width) ||
			binary.LittleEndian.Uint16(h[32:]) != uint16(c.ch*c.width) || binary.LittleEndian.Uint16(h[34:]) != uint16(8*c.width) ||
			binary.LittleEndian.Uint32(h[40:]) != uint32(c.n) {
			t.Errorf("%d bytes, %d ch, %d Hz: header %v", c.width, c.ch, c.rate, h)
		}
	}

	data := make([]byte, 8)
	binary.LittleEndian.PutUint32(data, uint32(int32(math.Round(0.5*2147483647))))
	binary.LittleEndian.PutUint32(data[4:], uint32(int32(math.Round(-0.25*2147483647))))
	r := sampleReader(data, 4)
	if v := r(0) / 2147483648; math.Abs(v-0.5) > 1e-6 {
		t.Errorf("32-bit sample 0: %v, want 0.5", v)
	}
	if v := r(1) / 2147483648; math.Abs(v+0.25) > 1e-6 {
		t.Errorf("32-bit sample 1: %v, want -0.25", v)
	}
	binary.LittleEndian.PutUint16(data, uint16(int16(math.Round(0.5*32767))))
	binary.LittleEndian.PutUint16(data[2:], uint16(int16(math.Round(-0.25*32767))))
	r = sampleReader(data, 2)
	if v := r(0) / 32768; math.Abs(v-0.5) > 1e-4 {
		t.Errorf("16-bit sample 0: %v, want 0.5", v)
	}
	if v := r(1) / 32768; math.Abs(v+0.25) > 1e-4 {
		t.Errorf("16-bit sample 1: %v, want -0.25", v)
	}
}

// rec's format: S32_LE without an argument, as it always recorded, and the
// name given otherwise; the bytes a sample of each.
func TestRecFormat(t *testing.T) {
	if f := recFormat(nil); f != alsa.S32_LE || sampleBytes(f) != 4 {
		t.Errorf("without an argument: %v (%d bytes)", f, sampleBytes(f))
	}
	for _, s := range []string{"S16_LE", "s16_le"} {
		if f := recFormat([]string{s}); f != alsa.S16_LE || sampleBytes(f) != 2 {
			t.Errorf("%q: %v (%d bytes)", s, f, sampleBytes(f))
		}
	}
	if f := recFormat([]string{"S32_LE"}); f != alsa.S32_LE {
		t.Errorf("S32_LE: %v", f)
	}
}
