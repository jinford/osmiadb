//go:build osmiatest

package engine

import (
	"errors"
	"syscall"
	"testing"
	"testing/synctest"

	"github.com/osmiadb/osmia/internal/environment/diskerr"
	"github.com/osmiadb/osmia/internal/environment/vfs"
)

// TestAWaitingWriteAndFlushReturnTheFirstError makes a Write and a Flush
// wait for the flush of a memtable, and fails the first write of that flush
// on the goroutine of the owner. The goroutine of the owner tells the owner
// of the break once, and the Write and the Flush that wait return the first
// error. No goroutine of the engine remains.
func TestAWaitingWriteAndFlushReturnTheFirstError(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		o := newOwner()
		f := testFixed()
		f.MemtableSize = 8 << 10
		d := newFaultDisk(vfs.NewMem(), vfs.ClassWrite, 1)
		b := &breaks{}
		opts := options(d.fs, f, b)
		opts.Wake = o.wakeUp
		e, err := Open(opts)
		if err != nil {
			t.Fatal(err)
		}
		go o.run(e)
		fill(t, e, "a")
		mustWrite(t, e, "", set("b", "1"))
		fill(t, e, "c")
		var writeErr, flushErr error
		written, flushed := make(chan struct{}), make(chan struct{})
		go func() {
			writeErr = e.Write(nil, []byte("last"))
			close(written)
		}()
		go func() {
			flushErr = e.Flush()
			close(flushed)
		}()
		synctest.Wait()
		if returned(written) || returned(flushed) {
			t.Fatal("the Write or the Flush returned before the flush ran")
		}
		d.inj.set(true)
		o.open()
		synctest.Wait()
		<-o.done
		first := o.err
		if !errors.Is(first, diskerr.ErrWriteFailed) || !errors.Is(first, syscall.EIO) {
			t.Fatalf("the step of the owner = %v, want the failed write", first)
		}
		if !returned(written) || !returned(flushed) || !errors.Is(writeErr, first) || !errors.Is(flushErr, first) {
			t.Fatalf("after the break, the Write returned %t with %v, and the Flush %t with %v, want the first error", returned(written), writeErr, returned(flushed), flushErr)
		}
		if b.count() != 1 {
			t.Fatalf("the owner heard of the break %d times, want once", b.count())
		}
		if err := e.Close(); !errors.Is(err, first) {
			t.Fatalf("Close after the break = %v, want the first error", err)
		}
	})
}
