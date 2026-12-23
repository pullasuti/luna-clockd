package main

import (
	"sync"
	"time"
)

// saver paces the flash writes of one setting whose new value takes effect
// at once (the caller applies it) and is written later: debounce after the
// last change (a slider drag, a volume button held), and at most once per
// minInterval. A setting an automation keeps changing (a different value
// every minute) is therefore written when the window ends, with the newest
// value, not on every value; a single change after a quiet time is still
// written debounce after it. Flush writes a waiting value now (shutdown).
// /data is UBIFS on the clock's raw NAND, nothing to spare: every write
// counts, and the stores skip unchanged content anyway.
//
// The write runs without the lock held, so it can overlap a Flush or a Set:
// the value leaves the saver before the write starts (the window starts
// there too, also when the write fails: the next change carries the value
// again), and a change that arrives meanwhile is simply the next one waiting.
type saver[T any] struct {
	debounce    time.Duration
	minInterval time.Duration
	write       func(T)

	mu        sync.Mutex
	val       T // the newest value not yet written
	pending   bool
	due       time.Time // when val is due
	lastWrite time.Time // when the last write started (zero: none)
	timer     *time.Timer
}

func newSaver[T any](debounce, minInterval time.Duration, write func(T)) *saver[T] {
	return &saver[T]{debounce: debounce, minInterval: minInterval, write: write}
}

// Set records a new value and schedules its write.
func (s *saver[T]) Set(v T) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	s.val, s.pending = v, true
	s.due = now.Add(s.debounce) // quiet so far: once the stream settles
	if window := s.lastWrite.Add(s.minInterval); !s.lastWrite.IsZero() && now.Before(window) {
		s.due = window // written recently: the newest value goes out when the window ends
	}
	if s.timer != nil {
		s.timer.Stop()
	}
	s.timer = time.AfterFunc(s.due.Sub(now), s.fire)
}

// Flush writes a waiting value now (a clean shutdown must not lose a change
// in its debounce or held for its window); it reports the value, if any.
func (s *saver[T]) Flush() (T, bool) {
	s.mu.Lock()
	if !s.pending {
		var zero T
		s.mu.Unlock()
		return zero, false
	}
	v := s.val
	s.sent()
	s.mu.Unlock()
	s.write(v)
	return v, true
}

// sent: the waiting value leaves for its write and the window starts; a
// timer that fired meanwhile finds nothing to do.
func (s *saver[T]) sent() {
	s.pending = false
	s.lastWrite = time.Now()
	if s.timer != nil {
		s.timer.Stop()
	}
}

// Drop forgets a waiting value without writing it (a settings reset: the
// old value must not come back), and starts no window: the next change is
// written after its debounce.
func (s *saver[T]) Drop() {
	s.mu.Lock()
	s.pending = false
	if s.timer != nil {
		s.timer.Stop()
	}
	s.mu.Unlock()
}

// fire is the timer: the value is due, or a later change moved the due time
// (its Stop lost the race with this firing) and the timer is armed again.
func (s *saver[T]) fire() {
	s.mu.Lock()
	if !s.pending {
		s.mu.Unlock()
		return
	}
	now := time.Now()
	if now.Before(s.due) {
		s.timer = time.AfterFunc(s.due.Sub(now), s.fire)
		s.mu.Unlock()
		return
	}
	v := s.val
	s.sent()
	s.mu.Unlock()
	s.write(v)
}
