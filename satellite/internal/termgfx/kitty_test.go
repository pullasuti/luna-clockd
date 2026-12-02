package termgfx

import (
	"bytes"
	"encoding/base64"
	"image"
	"image/color"
	"image/png"
	"strings"
	"testing"
)

// tiny is a 2x2 picture: red, green, transparent and a translucent blue.
func tiny() *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	img.SetNRGBA(0, 0, color.NRGBA{R: 255, A: 255})
	img.SetNRGBA(1, 0, color.NRGBA{G: 255, A: 255})
	img.SetNRGBA(0, 1, color.NRGBA{})
	img.SetNRGBA(1, 1, color.NRGBA{B: 128, A: 128})
	return img
}

// noise is a 100x100 picture of pseudo-random bytes: a PNG of it is far
// more than one 4096-byte chunk.
func noise() *image.NRGBA {
	img := image.NewNRGBA(image.Rect(0, 0, 100, 100))
	var s uint32 = 1
	for i := range img.Pix {
		s = s*1103515245 + 12345
		img.Pix[i] = uint8(s >> 16)
	}
	return img
}

// kittyChunks splits codes into their keys (between ESC _G and ';') and
// their payloads (between ';' and ESC \).
func kittyChunks(t *testing.T, codes []byte) (keys, payloads []string) {
	t.Helper()
	for len(codes) > 0 {
		i := bytes.Index(codes, []byte(";"))
		end := bytes.Index(codes, []byte("\x1b\\"))
		if !bytes.HasPrefix(codes, []byte("\x1b_G")) || i < 3 || end < i {
			t.Fatalf("not a graphics code: %q", codes[:min(len(codes), 40)])
		}
		keys = append(keys, string(codes[3:i]))
		payloads = append(payloads, string(codes[i+1:end]))
		codes = codes[end+2:]
	}
	return keys, payloads
}

func decodePNG(t *testing.T, payload string) image.Image {
	t.Helper()
	raw, err := base64.StdEncoding.DecodeString(payload)
	if err != nil {
		t.Fatalf("base64: %v", err)
	}
	img, err := png.Decode(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("png: %v", err)
	}
	return img
}

func samePixels(t *testing.T, got, want image.Image) {
	t.Helper()
	if got.Bounds().Size() != want.Bounds().Size() {
		t.Fatalf("got %v, want %v pixels", got.Bounds().Size(), want.Bounds().Size())
	}
	for y := 0; y < want.Bounds().Dy(); y++ {
		for x := 0; x < want.Bounds().Dx(); x++ {
			g := color.NRGBAModel.Convert(got.At(x, y))
			w := color.NRGBAModel.Convert(want.At(x, y))
			if g != w {
				t.Fatalf("pixel %d,%d: got %v, want %v", x, y, g, w)
			}
		}
	}
}

func TestKittySmall(t *testing.T) {
	keys, payloads := kittyChunks(t, Kitty(tiny(), 7, 3, 2))
	if len(keys) != 1 || keys[0] != "a=T,f=100,i=7,c=3,r=2,q=2,m=0" {
		t.Fatalf("got keys %q, want one a=T,f=100,i=7,c=3,r=2,q=2,m=0", keys)
	}
	samePixels(t, decodePNG(t, payloads[0]), tiny())
}

func TestKittyNoBox(t *testing.T) {
	keys, _ := kittyChunks(t, Kitty(tiny(), 1, 0, 0))
	if len(keys) != 1 || keys[0] != "a=T,f=100,i=1,q=2,m=0" {
		t.Fatalf("got keys %q, want one a=T,f=100,i=1,q=2,m=0", keys)
	}
}

func TestKittyChunking(t *testing.T) {
	img := noise()
	keys, payloads := kittyChunks(t, Kitty(img, 9, 100, 50))
	if len(keys) < 3 {
		t.Fatalf("100x100 noise took %d chunks, want several", len(keys))
	}
	if keys[0] != "a=T,f=100,i=9,c=100,r=50,q=2,m=1" {
		t.Errorf("first keys %q, want a=T,f=100,i=9,c=100,r=50,q=2,m=1", keys[0])
	}
	for i, k := range keys[1:] {
		want := "m=1"
		if i == len(keys)-2 {
			want = "m=0"
		}
		if k != want {
			t.Errorf("chunk %d keys %q, want %q", i+1, k, want)
		}
	}
	for i, p := range payloads {
		if len(p) > KittyChunk || (i < len(payloads)-1 && len(p) != KittyChunk) {
			t.Errorf("chunk %d carries %d bytes, want %d (the last may be shorter)", i, len(p), KittyChunk)
		}
	}
	samePixels(t, decodePNG(t, strings.Join(payloads, "")), img)
}

func TestKittyPlaceAndDelete(t *testing.T) {
	if got := string(KittyPlace(7, 3, 2)); got != "\x1b_Ga=p,i=7,c=3,r=2,q=2\x1b\\" {
		t.Errorf("KittyPlace = %q", got)
	}
	if got := string(KittyPlace(7, 0, 0)); got != "\x1b_Ga=p,i=7,q=2\x1b\\" {
		t.Errorf("KittyPlace without a box = %q", got)
	}
	if got := string(KittyDelete(7)); got != "\x1b_Ga=d,d=I,i=7,q=2\x1b\\" {
		t.Errorf("KittyDelete = %q", got)
	}
}
