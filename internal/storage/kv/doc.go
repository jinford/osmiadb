// Package kv is the Table / State layer: a sorted key-value store. Store is
// the abstraction. Open gives a Store on Pebble, and OpenEngine gives a Store
// on the storage engine of this module, EngineStore. Both reach the disk
// through an internal/vfs FS. A Store on vfs.Mem keeps nothing on a disk,
// for a server that does not persist its data.
//
// The State Machine writes each entry as one Batch. Each batch carries an
// applied record: opaque bytes that name the entry. The Store keeps the
// applied record of the last batch apart from the keys, so that Get and Scan
// never show it.
//
// # Contract
//
// The sections below, up to the store on the storage engine, are the
// contract of the Store on Pebble. They are the
// properties of Pebble that the callers of the Store rely on. The contract
// tests of this package check each property against Pebble. So a new
// version of Pebble that changes a property fails a test before the change
// reaches the data.
//
// # Durability
//
// Write does not make a batch durable. Pebble runs without its own
// write-ahead log, because the Log Layer keeps the entries. Pebble writes the
// batches to the disk when it flushes. It flushes when its memory for writes
// fills up, when Flush or Close asks for it, and before the Store compacts a
// deleted range, as the section on the space of a range deletion says. When
// Flush returns nil, every batch whose Write returned before the call of
// Flush is durable.
//
// A flush writes whole batches, in the order of the writes. So after a
// crash, the Store holds every batch up to the last Flush, and any prefix of
// the batches that it got after that Flush. It never holds a part of a
// batch. Its applied record is the record of the last batch in it that had
// one.
//
// # Failed writes
//
// A failed write or sync of the disk breaks the Store, as Store says. The
// error has the mark diskerr.ErrWriteFailed. Pebble does not stop after such
// a failure: it tries a failed flush or compaction again with no end, and it
// panics after some failures. So while the Store is open, the failure does
// not go back to Pebble. The goroutine of Pebble that met the failure waits
// until the process ends. The failed operation does not run again, and no
// later write of the Store reaches the disk.
//
// The disk keeps every batch that a Flush made durable before the failure.
// It can lose the batches after that Flush, so the owner of the Store stops
// the process. The next start gets those batches from the Log Layer again.
//
// # Space of a range deletion
//
// The space of the keys that DeleteRange removes comes back with no other
// write and no other call. Pebble frees that space only in a compaction of
// the range after a flush of the deletion. Pebble does not flush for a
// deletion, and it chooses its own compactions by the amount of the writes,
// so the Store compacts each deleted range itself, in its own goroutine.
// That compaction flushes the deletion, and rewrites each file that holds a
// part of the range, also in the last level of Pebble. After it, no file of
// the Store holds the keys of the range or their values.
//
// A View that was open when the Write of the deletion returned reads the
// keys of the range, so the compaction waits until each such View closed.
// Until then, the files keep the keys. A View that the Store made after the
// Write does not delay the compaction.
//
// Close ends the compactions that did not end, and flushes the deletions.
// Open compacts the range of each file that holds a deletion. So a deletion
// that a Flush made durable gets its compaction after the next Open, also
// after a crash.
//
// # Checkpoints
//
// A checkpoint is a copy of the files of Pebble at one point. The Store has
// no method that makes one. A checkpoint holds only the batches that a flush
// wrote before it, because Pebble has no write-ahead log. So a checkpoint
// holds every batch of the Store only after a Flush. The applied record of a
// checkpoint is the record of the last batch in the checkpoint, and it can
// be older than the applied record of the Store.
//
// # The store on the storage engine
//
// EngineStore keeps the contract of Store, and the contract tests check it
// as they check the Store on Pebble. It differs from the Store on Pebble in
// the points below.
//
// A batch is durable when a flush of the storage engine wrote its memtable.
// Flush freezes the active memtable and waits until the batches that a
// Write finished before it are durable. Freeze freezes the active memtable
// and does not wait, and DurableApplied returns the applied record of the
// durable state, so that a checkpoint waits for the durability with no stop
// of the writes. A flush writes whole memtables, in the order of the
// batches, so after a crash the store holds exactly the batches of the last
// flush that ended, and the model test checks it with the option Exact.
//
// A failure breaks the store: a failed write, sync, rename, remove, or read
// of the disk, bytes that do not match their checksum, and a defect that
// the storage engine finds. The storage engine calls a function of the store
// from the goroutine that found the failure, which can hold a lock of the
// storage engine. That function keeps the error and wakes the owner
// goroutine, with no wait, so a failed read of an idle store also reaches
// it. The owner goroutine calls OnBroken once, with no lock held, and ends.
// OnBroken may call the store, also Close. Each call after the break returns
// the first error, and a Write or a Flush that waits returns it. No write
// reaches the disk after the failure, and no goroutine of the store remains.
//
// The space of a deleted range comes back with no other call. The batch of
// the delete freezes its memtable, and the owner goroutine flushes it at
// once. The flush takes each data file and value file that the deleted
// range holds whole out of the state, and the files leave the disk when no
// View holds them. A file that the range holds in part stays until its
// rewrite, when the time of the deletion is RewriteStartAge old on the clock
// of the store, or earlier through a merge. WaitingRanges returns the number
// of such files. It has no limit of its own.
//
// # The owner goroutine
//
// The store has one goroutine, the owner of the storage engine, which runs
// the steps one after another. Before a step, it reads the free space of the
// disk, and does not start a step that may write more bytes than that: the
// storage engine reports no room, and does not break. Then the owner waits
// for a Write that freezes a memtable or asks for a freeze, a Freeze, a
// Flush, the Close of a View, or retryRoom on the clock of the store, and
// reads the free space again: another process can free space with no wake
// of the owner.
//
// After a step, the owner waits for the bytes that the step read and wrote
// divided by BackgroundSpeed, on the clock of the store, before the next
// step. It does not wait when the next step is urgent: a frozen memtable
// waits for its flush, or the row 2 or the row 3 of the order of the steps
// holds. A Write wakes the owner only when it freezes a memtable or asks for
// a freeze, and each Freeze and Flush wakes it. A wake ends the wait when
// the next step is then urgent; otherwise the owner keeps the rest of the
// wait. So a flush never waits for the background speed, and the writes
// that freeze no memtable do not end the wait of the background steps, and
// do not wake the owner. With no step, the owner waits for a Write that
// freezes a memtable or asks for a freeze, a Freeze, a Flush, the Close of a
// View, or the time at which the next rewrite starts.
//
// Close stops the owner goroutine and waits for it, and then runs the
// flushes itself. After a break, Close does not wait for the owner
// goroutine, which ends after OnBroken returns, so that OnBroken may call
// Close.
//
// The cache of blocks takes its size from the memory limit of the Go
// runtime, as the fixed values say. Stats returns the numbers of the
// metrics of the store.
package kv
