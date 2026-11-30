// Package kv is the Table / State layer: a sorted key-value store. Store is
// the abstraction, and Open gives a Store on Pebble that reaches the disk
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
// The sections below are the contract of the Store on Pebble. They are the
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
// fills up, and when Flush or Close asks for it. When Flush returns nil,
// every batch whose Write returned before the call of Flush is durable.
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
// The space of the keys that DeleteRange removes comes back only after a
// flush writes the deletion to the disk. Pebble does not flush for a
// deletion: the deletion stays in memory until the memory for writes fills
// up, or until Flush or Close asks for a flush. After the flush, the
// compactions of Pebble drop the keys of the range and free their space,
// with no other write and no other call.
//
// # Checkpoints
//
// A checkpoint is a copy of the files of Pebble at one point. The Store has
// no method that makes one. A checkpoint holds only the batches that a flush
// wrote before it, because Pebble has no write-ahead log. So a checkpoint
// holds every batch of the Store only after a Flush. The applied record of a
// checkpoint is the record of the last batch in the checkpoint, and it can
// be older than the applied record of the Store.
package kv
