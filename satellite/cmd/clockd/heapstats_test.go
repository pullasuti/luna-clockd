package main

import (
	"runtime"
	"testing"
)

func TestHeapStats(t *testing.T) {
	runtime.GC()
	live, goal, total, cycles := heapStats()
	if cycles < 1 {
		t.Fatalf("%d collections after runtime.GC()", cycles)
	}
	if live <= 0 || goal < live {
		t.Fatalf("live %.1f MB, goal %.1f MB: the goal is below the live heap", live, goal)
	}
	if total < goal {
		t.Fatalf("goal %.1f MB but the runtime holds only %.1f MB in total", goal, total)
	}
}
