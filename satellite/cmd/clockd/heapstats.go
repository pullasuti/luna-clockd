package main

import (
	"math"
	"runtime/metrics"
)

// heapStats is the Go runtime's view of clockd's memory, for the status page
// and the soak monitor (tools/soak): the heap's live size (what the last
// collection kept: a leak grows this), the heap goal it collects at (GOGC:
// twice the live size by default, so RSS may sit anywhere between the two
// without anything leaking), everything the runtime took from the OS, and
// the number of collections so far. Cheap: counters, no collection, no
// stop-the-world worth mentioning.
func heapStats() (liveMB, goalMB, totalMB float64, cycles uint64) {
	s := []metrics.Sample{
		{Name: "/gc/heap/live:bytes"},
		{Name: "/gc/heap/goal:bytes"},
		{Name: "/memory/classes/total:bytes"},
		{Name: "/gc/cycles/total:gc-cycles"},
	}
	metrics.Read(s)
	const mib = float64(1 << 20)
	mb := func(v uint64) float64 { return math.Round(float64(v)/mib*10) / 10 }
	return mb(s[0].Value.Uint64()), mb(s[1].Value.Uint64()), mb(s[2].Value.Uint64()), s[3].Value.Uint64()
}
