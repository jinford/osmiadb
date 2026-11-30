// Package suite is under test/, so every file of it is test code.
package suite

import (
	"context"
	"time"
)

func wait(a, b chan int) {
	go func() {}() // want `starts no goroutine`
	select {       // want `no select with two or more channel cases`
	case <-a:
	case <-b:
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second) // want `gives no context a time limit`
	defer cancel()
	<-ctx.Done()
}
