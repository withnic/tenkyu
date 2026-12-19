package uncworker

import "time"

// Clock abstracts time and timers so tests can drive timeouts deterministically.
type Clock interface {
	Now() time.Time
	NewTimer(d time.Duration) Timer
}

// Timer represents a single cancellable timeout channel.
type Timer interface {
	C() <-chan time.Time
	Stop() bool
}

// RealClock delegates to the standard library time package.
type RealClock struct{}

// Now returns the current wall-clock time.
func (RealClock) Now() time.Time {
	return time.Now()
}

// NewTimer creates a standard time.Timer wrapped for the Timer interface.
func (RealClock) NewTimer(d time.Duration) Timer {
	return &realTimer{t: time.NewTimer(d)}
}

type realTimer struct {
	t *time.Timer
}

func (r *realTimer) C() <-chan time.Time {
	return r.t.C
}

func (r *realTimer) Stop() bool {
	return r.t.Stop()
}
