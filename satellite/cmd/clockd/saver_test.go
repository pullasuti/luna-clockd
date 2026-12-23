package main

import (
	"slices"
	"sync"
	"testing"
	"testing/synctest"
	"time"
)

// The saver's timing runs on synctest's fake clock: a minute or an hour
// passes at once, the timers are the real ones. The writes come from the
// timer's goroutine, so the recorder guards them (synctest.Wait orders
// nothing the race detector can see).

// recorded is a saver's writes, in order.
type recorded struct {
	mu   sync.Mutex
	vals []int
}

func (r *recorded) add(v int) {
	r.mu.Lock()
	r.vals = append(r.vals, v)
	r.mu.Unlock()
}

func (r *recorded) get() []int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return slices.Clone(r.vals)
}

// recordingSaver paces like the daemon's savers and records every write.
func recordingSaver(r *recorded) *saver[int] {
	return newSaver(saveDebounce, saveInterval, r.add)
}

// A single change is written once, after the debounce (not before).
func TestSaverSingleChangeWrittenAfterDebounce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var rec recorded
		s := recordingSaver(&rec)
		s.Set(5)
		time.Sleep(saveDebounce - 10*time.Millisecond)
		synctest.Wait()
		if got := rec.get(); len(got) != 0 {
			t.Fatalf("written %v before the debounce ended", got)
		}
		time.Sleep(20 * time.Millisecond)
		synctest.Wait()
		if got := rec.get(); !slices.Equal(got, []int{5}) {
			t.Fatalf("writes %v, want [5]", got)
		}
	})
}

// A stream of values inside the debounce is one write, the last value.
func TestSaverStreamWritesOnce(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var rec recorded
		s := recordingSaver(&rec)
		for _, v := range []int{40, 55, 70, 85, 60} {
			s.Set(v)
			time.Sleep(400 * time.Millisecond)
		}
		synctest.Wait() // 1.6 s: the last change's 2 s end at 3.6 s
		if got := rec.get(); len(got) != 0 {
			t.Fatalf("written %v while the stream was still going", got)
		}
		time.Sleep(2 * time.Second)
		synctest.Wait()
		if got := rec.get(); !slices.Equal(got, []int{60}) {
			t.Fatalf("writes %v, want [60] (the last value)", got)
		}
	})
}

// A different value every minute for an hour (an automation): at most one
// write per 10-minute window, and the last value on disk at the end.
func TestSaverHourOfChanges(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var rec recorded
		s := recordingSaver(&rec)
		for v := 1; v <= 60; v++ {
			s.Set(v)
			time.Sleep(time.Minute)
		}
		synctest.Wait()
		time.Sleep(saveDebounce) // the last value leaves after its window
		synctest.Wait()
		got := rec.get()
		if len(got) > 7 {
			t.Fatalf("%d writes in an hour, want at most 7: %v", len(got), got)
		}
		if got[len(got)-1] != 60 {
			t.Errorf("last write %d, want 60 (the newest value)", got[len(got)-1])
		}
	})
}

// Flush writes a waiting value at once (the debounce or the window would
// have held it) and nothing when nothing waits; the write starts a window.
func TestSaverFlush(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var rec recorded
		s := recordingSaver(&rec)
		if _, ok := s.Flush(); ok {
			t.Fatal("a flush without a pending value wrote")
		}
		s.Set(5)
		s.Set(7)
		time.Sleep(time.Second) // still in its 2 s
		if v, ok := s.Flush(); !ok || v != 7 {
			t.Fatalf("flush wrote %d, %v; want 7", v, ok)
		}
		if _, ok := s.Flush(); ok {
			t.Error("a second flush wrote again")
		}
		if got := rec.get(); !slices.Equal(got, []int{7}) {
			t.Fatalf("writes %v, want [7]", got)
		}
		// the flushed write opened a window: the next change waits for its end
		s.Set(9)
		time.Sleep(5 * time.Minute)
		synctest.Wait()
		if got := rec.get(); len(got) != 1 {
			t.Fatalf("written inside the window: %v", got)
		}
		time.Sleep(5 * time.Minute)
		synctest.Wait()
		if got := rec.get(); !slices.Equal(got, []int{7, 9}) {
			t.Fatalf("writes %v, want [7 9]", got)
		}
		// a change held for its window goes out with a flush (shutdown)
		s.Set(10)
		if v, ok := s.Flush(); !ok || v != 10 {
			t.Fatalf("flush wrote %d, %v; want 10", v, ok)
		}
		if got := rec.get(); !slices.Equal(got, []int{7, 9, 10}) {
			t.Fatalf("writes %v, want [7 9 10]", got)
		}
	})
}

// A dropped value is never written (a settings reset), and no window is
// opened: the next change goes out after its debounce.
func TestSaverDrop(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var rec recorded
		s := recordingSaver(&rec)
		s.Set(5)
		time.Sleep(time.Second)
		s.Drop()
		time.Sleep(10 * time.Minute)
		synctest.Wait()
		if got := rec.get(); len(got) != 0 {
			t.Fatalf("a dropped value was written: %v", got)
		}
		if _, ok := s.Flush(); ok {
			t.Error("a flush after a drop wrote")
		}
		s.Set(6)
		time.Sleep(time.Minute)
		synctest.Wait()
		if got := rec.get(); !slices.Equal(got, []int{6}) {
			t.Fatalf("writes %v, want [6]", got)
		}
	})
}

// blockingWrite is a saver whose write blocks until released, so a flush or
// a timer certainly overlaps it.
type blockingWrite struct {
	recorded
	started chan int      // the value whose write began
	release chan struct{} // closed: that write ends
	once    sync.Once
}

func newBlockingWrite() *blockingWrite {
	return &blockingWrite{started: make(chan int, 1), release: make(chan struct{})}
}

func (b *blockingWrite) write(v int) {
	b.started <- v
	<-b.release
	b.add(v)
}

// unblock ends the write in progress (and any later one).
func (b *blockingWrite) unblock() { b.once.Do(func() { close(b.release) }) }

// The timer firing while a write is still running (a flush's, or its own):
// one write of the value that left, never two; a change that arrives
// meanwhile is the next one waiting.
func TestSaverTimerDuringWrite(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newBlockingWrite()
		defer w.unblock()
		s := newSaver(saveDebounce, saveInterval, w.write)

		s.Set(1)
		time.Sleep(time.Second)
		s.Set(2)
		time.Sleep(2 * time.Second) // 3 s: the timer fires and writes 2 (the newest)
		synctest.Wait()
		if v := <-w.started; v != 2 {
			t.Fatalf("the timer wrote %d, want 2 (the newest value)", v)
		}
		if _, ok := s.Flush(); ok {
			t.Error("the flush wrote while the timer's write was running")
		}
		s.Set(3) // during the write: it waits for the window
		w.unblock()
		synctest.Wait()
		if got := w.get(); !slices.Equal(got, []int{2}) {
			t.Fatalf("writes %v, want [2]", got)
		}
		time.Sleep(saveInterval)
		synctest.Wait()
		if got := w.get(); !slices.Equal(got, []int{2, 3}) {
			t.Fatalf("writes %v, want [2 3]", got)
		}
	})
}

// The other order: a flush writes (and blocks), the window's timer fires
// meanwhile and finds nothing; a second flush neither.
func TestSaverFlushThenTimer(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		w := newBlockingWrite()
		defer w.unblock()
		s := newSaver(saveDebounce, saveInterval, w.write)
		flushed := make(chan bool, 1)
		s.Set(4)
		go func() { _, ok := s.Flush(); flushed <- ok }()
		synctest.Wait() // the flush is in its write
		if v := <-w.started; v != 4 {
			t.Fatalf("the flush wrote %d, want 4", v)
		}
		time.Sleep(saveInterval + saveDebounce) // the window's timer fires during the write
		synctest.Wait()
		w.unblock()
		synctest.Wait()
		if ok := <-flushed; !ok {
			t.Error("the flush did not write the pending value")
		}
		if got := w.get(); !slices.Equal(got, []int{4}) {
			t.Fatalf("writes %v, want [4]", got)
		}
		if _, ok := s.Flush(); ok {
			t.Error("a second flush wrote again")
		}
	})
}

// fire running after a later change re-armed the timer (its Stop lost the
// race with the firing): it arms again, and the value is written at the new
// due time, once.
func TestSaverTimerFiredAfterRearm(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var rec recorded
		s := recordingSaver(&rec)
		s.Set(1)
		time.Sleep(time.Second)
		s.Set(2)    // due at 3 s now; the 2 s timer is stopped
		go s.fire() // but it had fired already: this is its late run
		synctest.Wait()
		if got := rec.get(); len(got) != 0 {
			t.Fatalf("written %v before the new due time", got)
		}
		time.Sleep(2 * time.Second) // 3 s: both timers
		synctest.Wait()
		if got := rec.get(); !slices.Equal(got, []int{2}) {
			t.Fatalf("writes %v, want [2]", got)
		}
	})
}
