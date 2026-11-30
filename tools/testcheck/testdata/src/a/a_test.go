package a

import (
	"context"
	. "context"
	"testing"
	"testing/synctest"
	"time"
)

func TestGoroutine(t *testing.T) {
	go func() {}()      // want `starts no goroutine`
	go helper(nil, nil) // want `starts no goroutine`
}

func TestSelect(t *testing.T) {
	a, b := make(chan int), make(chan int)
	select { // want `no select with two or more channel cases`
	case <-a:
	case <-b:
	}
	select { // want `no select with two or more channel cases`
	case <-a:
	case b <- 1:
	default:
	}
	// A select with one channel case does not choose between channels.
	select {
	case <-a:
	default:
	}
	select {
	case v := <-a:
		_ = v
	}
	select {}
}

func TestTimeLimit(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), time.Second) // want `gives no context a time limit`
	defer cancel()
	ctx, cancel = context.WithTimeoutCause(ctx, time.Second, nil) // want `gives no context a time limit`
	defer cancel()
	ctx, cancel = context.WithDeadline(ctx, time.Time{}) // want `gives no context a time limit`
	defer cancel()
	ctx, cancel = context.WithDeadlineCause(ctx, time.Time{}, nil) // want `gives no context a time limit`
	defer cancel()
	ctx, cancel = WithTimeout(ctx, time.Second) // want `gives no context a time limit`
	defer cancel()
	limit := context.WithTimeout // want `gives no context a time limit`
	_ = limit
	// A context without a time limit is not reported.
	ctx, cancel = context.WithCancel(ctx)
	defer cancel()
	<-ctx.Done()
}

func TestBubble(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		// In a bubble, the test waits for its goroutines without a race, and
		// on virtual time.
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		done := make(chan int)
		go func() {
			<-ctx.Done()
			close(done)
		}()
		synctest.Wait()
		select { // want `no select with two or more channel cases`
		case <-done:
		case <-ctx.Done():
		}
	})
	// A function literal that is no argument of synctest.Test is no bubble.
	func() {
		go func() {}() // want `starts no goroutine`
	}()
}

func TestAllowed(t *testing.T) {
	a, b := make(chan int), make(chan int)
	// A comment on the line above allows the place.
	//testcheck:allow the call does not return until the test ends it
	go func() {}()
	go func() {}() //testcheck:allow the call does not return until the test ends it
	//testcheck:allow the test waits for a process outside the test
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	//testcheck:allow the test wants the first of two answers
	select {
	case <-a:
	case <-b:
	case <-ctx.Done():
	}
}

func TestNotAllowed(t *testing.T) {
	// want +1 `needs the reason after it`
	//testcheck:allow
	go func() {}()

	//testcheck:allow the comment is two lines above the place // want `allows nothing here`

	go func() {}() // want `starts no goroutine`

	x := 1                //testcheck:allow the comment is at the end of another line // want `allows nothing here`
	go func() { _ = x }() // want `starts no goroutine`

	//testcheck:allowed is another word, and no comment of testcheck
	go func() {}() // want `starts no goroutine`

	// The comment allows only the line after it.
	//testcheck:allow the call does not return until the test ends it
	go func() {
		go func() {}() // want `starts no goroutine`
	}()
}
