package localmic

import (
	"os"
	"strings"
	"testing"
	"time"

	"github.com/yobert/alsa"

	"lenovo-satellite/internal/output"
)

// On the Echo Dot 2 (CLOCKD_PCM=1, the capture device free: clockd
// stopped): the ring's sizes hw:0,24c takes, and an overrun recovered on
// the open PCM: PREPARE, then a read of the whole buffer starts the stream
// again, the period reads go on. Nothing is played.
func TestArrayXrunOnCard(t *testing.T) {
	if os.Getenv("CLOCKD_PCM") == "" {
		t.Skip("set CLOCKD_PCM=1 on the Dot to run it")
	}
	const proc = "/proc/asound/card0/pcm24c/sub0/"
	dev := &alsa.Device{Path: "/dev/snd/pcmC0D24c"}
	status := func() string {
		s, a := output.PCMStatus(dev)
		if a != "" {
			s += " avail_max=" + a
		}
		return s
	}
	for _, periods := range []int{8, 12, 16, 24, 32} {
		d, cards, err := openArray(dotPeriod, dotPeriod*periods)
		if err != nil {
			t.Logf("period %d x %d: %v", dotPeriod, periods, err)
			continue
		}
		hw, _ := os.ReadFile(proc + "hw_params")
		t.Logf("period %d x %d: %s", dotPeriod, periods, strings.Join(strings.Fields(string(hw)), " "))
		d.Close()
		alsa.CloseCards(cards)
	}

	opened, cards, err := OpenArray()
	if err != nil {
		t.Fatal(err)
	}
	defer alsa.CloseCards(cards)
	defer opened.Close()
	first := make([]byte, dotBuffer*DotFrameBytes)
	buf := make([]byte, dotPeriod*DotFrameBytes)
	read := func(b []byte) error {
		t0 := time.Now()
		err := opened.Read(b)
		if err == nil {
			t.Logf("read %d frames in %v: %s", len(b)/DotFrameBytes, time.Since(t0).Round(time.Millisecond), status())
		}
		return err
	}
	if err := read(first); err != nil { // the whole buffer: the stream starts
		t.Fatal(err)
	}
	for i := 0; i < 3; i++ {
		if err := read(buf); err != nil {
			t.Fatal(err)
		}
	}
	if s := status(); !strings.HasPrefix(s, "RUNNING") {
		t.Fatalf("state %s, want RUNNING", s)
	}
	// the reader stalls longer than the ring: the overrun
	time.Sleep(3 * dotBuffer * time.Second / Rate)
	err = read(buf)
	if err == nil {
		t.Fatal("no overrun after the stall")
	}
	s := status()
	t.Logf("after the stall: read %v, %s", err, s)
	if !strings.HasPrefix(s, "XRUN") {
		t.Errorf("state %s, want XRUN", s)
	}
	if err := output.RecoverPCM(opened); err != nil {
		t.Fatalf("recover: %v", err)
	}
	if s := status(); !strings.HasPrefix(s, "PREPARED") {
		t.Errorf("after prepare: %s, want PREPARED", s)
	}
	if err := read(first); err != nil { // the whole buffer again: started
		t.Fatalf("the first read after the recovery: %v", err)
	}
	for i := 0; i < 3; i++ {
		if err := read(buf); err != nil {
			t.Fatalf("read %d after the recovery: %v", i, err)
		}
	}
	if s := status(); !strings.HasPrefix(s, "RUNNING") {
		t.Errorf("state %s, want RUNNING", s)
	}
	hw, _ := os.ReadFile(proc + "hw_params")
	t.Logf("recovered on the open PCM: %s | %s", status(), strings.Join(strings.Fields(string(hw)), " "))
}
