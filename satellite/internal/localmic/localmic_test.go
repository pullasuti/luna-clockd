package localmic

import (
	"math"
	"math/rand"
	"testing"
)

func TestDecimator(t *testing.T) {
	var d decimator
	total := 0
	var last []float32
	for p := 0; p < 50; p++ { // 50 periods of 10 ms, a 1 kHz tone
		mix := make([]float32, 480*2)
		for i := 0; i < 480; i++ {
			v := float32(0.5 * math.Sin(2*math.Pi*1000*float64(p*480+i)/48000))
			mix[2*i], mix[2*i+1] = v, v
		}
		last = d.process(mix)
		total += len(last)
	}
	if want := 50 * 160; total < want-20 || total > want {
		t.Fatalf("got %d samples, want ~%d", total, want)
	}
	var peak float32
	for _, v := range last {
		peak = max(peak, v)
	}
	if peak < 0.45 || peak > 0.52 {
		t.Errorf("1 kHz passes at %.3f, want ~0.5", peak)
	}
	// 12 kHz must be filtered out (it would alias at 16 kHz)
	var d2 decimator
	var hi float32
	for p := 0; p < 10; p++ {
		mix := make([]float32, 480*2)
		for i := 0; i < 480; i++ {
			v := float32(0.5 * math.Sin(2*math.Pi*12000*float64(p*480+i)/48000))
			mix[2*i], mix[2*i+1] = v, v
		}
		for _, v := range d2.process(mix) {
			if p > 1 {
				hi = max(hi, float32(math.Abs(float64(v))))
			}
		}
	}
	if hi > 0.01 {
		t.Errorf("12 kHz leaks at %.3f", hi)
	}
}

func TestRefQueue(t *testing.T) {
	m := &Mic{}
	m.onMix(make([]float32, 480*2*20)) // 200 ms at once
	dst := make([]int16, vqeHop)
	n := len(m.ref) // the decimator keeps a few samples
	if m.takeRef(dst, 5) || len(m.ref) != n-vqeHop {
		t.Fatalf("blocks wait: the queue is theirs, %d left", len(m.ref))
	}
	if !m.takeRef(dst, 0) || len(m.ref) != refKeep {
		t.Fatalf("no block waits: trimmed, %d left", len(m.ref))
	}
	for i := 0; i < 20; i++ {
		m.takeRef(dst, 0) // runs dry: zeros, no panic, one step
	}
	if n := m.RefSteps(); n != 2 {
		t.Fatalf("%d steps, want 2 (a dry spell is one)", n)
	}
	m.onMix(make([]float32, 480*2*300)) // 3 s nobody takes
	if len(m.ref) > refCap {
		t.Fatalf("queue %d > %d", len(m.ref), refCap)
	}
}

// The reference stays in step with the microphones through what a busy clock
// does: the microphones in chunks of 32 ms, playback periods up to 15 ms late,
// and a canceller that stands still for 150 ms now and then. Every reference
// sample is its own number here, so a move shows.
func TestRefStaysInStep(t *testing.T) {
	const hop = 160
	m := &Mic{}
	rng := rand.New(rand.NewSource(1))
	var played, heard, taken, waiting int // samples; blocks
	due := 0.0                            // when the next playback period arrives, ms
	dst := make([]int16, hop)
	last, moves := -1, 0
	for ms := 0; ms < 60000; ms++ {
		for float64(ms) >= due {
			m.mu.Lock()
			for i := 0; i < hop; i++ {
				m.ref = append(m.ref, int16(played%30000+1))
				played++
			}
			m.refFed = true
			m.mu.Unlock()
			due = float64(played)/16 + 15*rng.Float64()
		}
		if ms%32 == 31 {
			heard += readChunk
			waiting = heard/hop - taken
		}
		if ms%10000 >= 5000 && ms%10000 < 5150 {
			continue // the canceller stands still
		}
		for ; waiting > 0; waiting-- {
			m.takeRef(dst, waiting-1)
			at := taken * hop
			taken++
			if dst[0] == 0 || dst[hop-1] == 0 {
				continue // silence put in
			}
			if d := ((at-int(dst[0])+1)%30000 + 30000) % 30000; d != last {
				last = d
				if ms > 1000 {
					moves++
					t.Logf("at %d ms: now %.1f ms", ms, float64(d)/16)
				}
			}
		}
	}
	if moves > 0 {
		t.Errorf("the reference moved %d times after the first second", moves)
	}
}

func TestAGC(t *testing.T) {
	a := newAGC(12)
	quiet := make([]int16, vqeHop)
	for i := range quiet {
		quiet[i] = int16(100 * math.Sin(float64(i)))
	}
	for i := 0; i < 400; i++ { // ~6.4 s: fully risen
		b := append([]int16(nil), quiet...)
		a.apply(b, 1)
	}
	if a.gainDB != 12 {
		t.Fatalf("gain %.1f dB after quiet input, want 12", a.gainDB)
	}
	loud := make([]int16, vqeHop)
	for i := range loud {
		loud[i] = int16(20000 * math.Sin(float64(i)))
	}
	a.apply(loud, 1)
	var peak int16
	for _, v := range loud {
		peak = max(peak, v)
	}
	if a.gainDB != 0 || peak < 19000 || peak == 32767 {
		t.Fatalf("loud block: gain %.1f dB, peak %d (want 0 dB, unclipped)", a.gainDB, peak)
	}
}
