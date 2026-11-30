// Package a is not test code, so testcheck reports nothing in this file.
package a

import (
	"context"
	"time"
)

func helper(a, b chan int) {
	go func() {}()
	select {
	case <-a:
	case <-b:
	}
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	<-ctx.Done()
}

func marked() {
	//testcheck:allow the helper runs beside the test // want `allows nothing here`
	go func() {}()
}
