package clock_test

import (
	"context"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/osmiadb/osmia/internal/environment/clock"
)

// sleep waits for d of the virtual time of the bubble of t.
func sleep(t *testing.T, d time.Duration) {
	//testcheck:allow only tests in a bubble of testing/synctest call sleep, so the limit is virtual time
	ctx, cancel := context.WithTimeout(t.Context(), d)
	defer cancel()
	<-ctx.Done()
}

// fired reports whether the channel of tm has a value, without waiting.
func fired(tm clock.Timer) bool {
	select {
	case <-tm.C():
		return true
	default:
		return false
	}
}

// TestATimerOfTheOperatingSystemFiresWhenItsDurationPassed waits on the
// virtual time of a bubble. The timer does not fire before its duration,
// and fires with the time at which the duration passed.
func TestATimerOfTheOperatingSystemFiresWhenItsDurationPassed(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		start := clock.Real{}.Now()
		tm := clock.NewTimer(clock.Real{}, time.Minute)
		sleep(t, time.Minute-time.Nanosecond)
		if fired(tm) {
			t.Fatal("the timer of a minute fired before the minute passed")
		}
		at := <-tm.C()
		if got := at.Sub(start); got != time.Minute {
			t.Errorf("the timer of a minute fired %s after its start, want a minute", got)
		}
	})
}

// TestAStoppedTimerNeverFires stops a timer before its duration passed. Its
// channel gets no value after the duration.
func TestAStoppedTimerNeverFires(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		tm := clock.NewTimer(clock.Real{}, time.Minute)
		if !tm.Stop() {
			t.Fatal("Stop of a timer that did not fire reported that it did not stop it")
		}
		sleep(t, 2*time.Minute)
		if fired(tm) {
			t.Error("a stopped timer fired")
		}
		if tm.Stop() {
			t.Error("a second Stop reported that it stopped the timer")
		}
	})
}

// t0 is a time of the clocks of the tests.
var t0 = time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)

// stepClock is a clock that moves only when the test moves it, and fires
// each timer whose time it passes.
type stepClock struct {
	mu     sync.Mutex
	now    time.Time
	timers []*stepTimer
}

func (c *stepClock) Now() time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.now
}

func (c *stepClock) NewTimer(d time.Duration) clock.Timer {
	c.mu.Lock()
	defer c.mu.Unlock()
	tm := &stepTimer{at: c.now.Add(d), c: make(chan time.Time, 1)}
	c.timers = append(c.timers, tm)
	return tm
}

// advance moves the clock by d, and fires each timer whose time it passed.
func (c *stepClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.now = c.now.Add(d)
	for _, tm := range c.timers {
		if !tm.at.After(c.now) && !tm.done {
			tm.done = true
			tm.c <- c.now
		}
	}
}

type stepTimer struct {
	at   time.Time
	c    chan time.Time
	done bool
}

func (s *stepTimer) C() <-chan time.Time { return s.c }

func (s *stepTimer) Stop() bool {
	stopped := !s.done
	s.done = true
	return stopped
}

// TestNewTimerTakesTheTimerOfAClockThatMakesTimers makes a timer on a clock
// that moves when the test moves it. The timer follows that clock, and not
// the time of the operating system.
func TestNewTimerTakesTheTimerOfAClockThatMakesTimers(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		c := &stepClock{now: t0}
		tm := clock.NewTimer(c, time.Hour)
		sleep(t, 2*time.Hour)
		if fired(tm) {
			t.Fatal("the timer fired on the time of the operating system, not on the time of its clock")
		}
		c.advance(time.Hour)
		if at := <-tm.C(); !at.Equal(t0.Add(time.Hour)) {
			t.Errorf("the timer fired at %s, want %s", at, t0.Add(time.Hour))
		}
	})
}
