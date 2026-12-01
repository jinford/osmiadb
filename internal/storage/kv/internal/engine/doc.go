// Package engine is the storage engine: it takes batches into memtables,
// flushes them into data files, and reads a snapshot from the memtables and
// the files.
//
// # State
//
// The engine holds, under one lock:
//
//   - the state of the current manifest,
//   - the active memtable, which takes the batches, and at most one frozen
//     memtable, which waits for its flush,
//   - the number of the last batch, and its applied record.
//
// A batch gets the next number when Write takes it: the numbers start at 1
// at each open, and are only in memory. The applied record of the engine is
// the record of the last batch that has one, or the record of the manifest
// when no batch of this open has one. Each memtable keeps the record of its
// last batch that has one, for its flush.
//
// A snapshot holds the number of the last batch, the memtables, the state,
// and the applied record of one moment. View takes them under the lock, and
// takes a manifest.Hold of the state in the same critical section, so that
// the files of the state stay on the disk until the snapshot closes. The
// switch of a flush changes the state and the list of the memtables in one
// change under the same lock: it makes the new state current, and drops the
// flushed memtable. So a snapshot never holds the new state with the flushed
// memtable missing, nor the old state without it.
//
// # Calls
//
// The engine starts no goroutine. The owner has one goroutine that calls
// Step while Step reports that it ran a step. The only step is the flush of
// the frozen memtable. Write, Freeze, and Flush call the function Wake of
// the owner, so that it calls Step.
//
// Write freezes the active memtable before the batch when the memtable is
// full. When a memtable already waits for its flush, Write waits for that
// flush. A Write inserts its batch into the active memtable outside the
// lock, and publishes its number under the lock after the insert. A freeze
// does not run while a Write inserts: a freeze that is asked then runs at
// the end of the Write.
//
// Freeze asks for a freeze of the active memtable, and does not wait. When
// a memtable waits for its flush, the freeze runs in the change that ends
// that flush. Flush asks for the same freeze, and waits until the batches
// that a Write finished before it are durable. An active memtable with no
// batch is not frozen: its flush would make nothing durable. So Flush
// returns at once when the manifest already holds each finished batch.
//
// Close runs the flushes itself, in the goroutine of its caller, after the
// step that runs, and then closes the manifest and the open files. Step and
// Close take turns, so the owner may stop its goroutine before Close or not.
//
// Write refuses a delete of a range. The engine writes no value file, and
// reads no value reference: a data file that holds one breaks the engine.
//
// # Reads
//
// A get looks in one place at a time, from the newest, and stops at the
// first answer: the memtables from the newest, then the runs of level 0 from
// the newest, then the levels 1 to 6. In a memtable, the memtable decides
// from the write of the key and the deletes of ranges that hold it. In a
// run, the get finds the slice that holds the key, and asks the data file of
// the slice. It builds no iterator over the places.
//
// A walk has one source for each memtable and each run. It moves each
// source to its first item in the range. When one source has an item, the
// walk walks that source alone. Otherwise it merges the sources by key: for a
// key that several sources hold, the item of the newest source wins. An item
// with a delete mark hides the key.
//
// A data file is read through a datafile.Reader, which the engine opens on
// the first read of the file and keeps until the file leaves the disk. The
// Reader reads blocks through the cache of blocks, and the file through the
// cache of open files.
//
// # The flush
//
// The flush walks the newest item of each key of the frozen memtable. It
// drops a delete mark when no slice of the state holds its key, because no
// older item needs the mark to hide it. It writes the items into new data
// files under temporary names, and starts a new file when the file before it
// reached DataFileSizeTarget: a file ends after the item at which it reached
// the target. The number of a file in its step starts at 0, and the
// generation of a file is the generation of the manifest that the step
// writes. The files are one new run of level 0, the newest. The flush reads
// no existing file.
//
// The new state has the applied record of the last batch of the memtable
// that has one, or keeps the record of the state before. A memtable with no
// item to write adds no run: the flush only writes the manifest.
//
// The engine has no merge: the flush does not wait for the number of the
// runs of level 0.
//
// # Files
//
// A file leaves the disk once, under the lock of the manifest: at the end of
// the switch of a step, when no snapshot holds it, or at the Close of the
// last snapshot that holds it. Close of the engine and Close of a snapshot
// may run at the same time. Before a data file leaves the disk, the engine
// forgets its Reader and closes it in the cache of open files.
//
// # Snapshots and memory
//
// A snapshot holds the memtables that were in the list when View made it.
// The engine counts the snapshots that hold each memtable, under its lock. A
// memtable whose flush ended stays pinned while a snapshot holds it, and the
// switch of the flush counts its Size of that moment in the memory of the
// pinned memtables. The engine keeps the pinned memtables in the order of
// their flushes.
//
// When that memory is above PinnedMemtableMemoryMax, the oldest pinned
// memtable in memory moves to a file of the temporary area, and then the
// next oldest, until the memory is not above the limit. Only the switch of a
// flush adds to that memory, so the step that ran the flush makes the moves,
// in the goroutine of its caller, right after the switch: Step, or Close
// when it runs the flushes. A move is not a step: it does not change the
// durable state.
//
// The file is a data file of the format version 1 whose items are the moved
// form of the memtable, as package memtable writes it: every write with its
// number, and every range deletion. The generation of the file is the number
// of the last batch of the memtable, so no two moved memtables of one open
// have the same bytes. The move writes the file under that number and
// TempSuffix, syncs it each SyncInterval bytes and at its end, and renames
// it to its name, the SHA-256 of its bytes. The file is not part of the
// durable state: the manifest never names it, and the move syncs no
// directory for it. The open of a directory does not make the temporary
// area, so the first move of an open makes it when it does not exist, and
// syncs the directory of the engine after it, as for each name that the
// engine makes.
//
// A moved memtable reads its file through the cache of blocks. It opens the
// file for each read of a block that the cache does not hold, and closes it
// after the read, so no moved memtable keeps a file open. It keeps in memory
// the root and the properties of the file, and the number of its range
// deletions. A failed read and bytes that do not match their checksum break
// the engine, as for a data file of the state.
//
// The move writes the file with no lock of the engine held, so Write, View,
// and the Close of a snapshot do not wait for it. Then it changes the form
// that reads read in one atomic store, under the lock: a read takes the form
// once, and reads the memtable whole or its file whole. A read that took the
// memtable before the change goes on with it, and the memory leaves when no
// read uses it.
//
// The Close of the last snapshot that holds a pinned memtable drops it, and
// removes its file before it returns. When that Close runs while the
// memtable moves, the move removes the file that it wrote. Close of the
// engine drops each pinned memtable, and removes the files. The engine
// decides each removal under its lock, so it removes each file once. The
// open empties the temporary area, so no file of a moved memtable outlives
// the process that wrote it.
//
// PinnedBytes returns the two numbers of the bytes that snapshots keep out
// of the current state: the memory of the pinned memtables in memory, and
// the bytes on the disk, which are the files of the moved memtables and the
// data files and value files that only holds keep.
//
// # Failures
//
// The first failure of a write, a sync, a rename, a remove, or a read breaks
// the engine: the disk.FS keeps the first error. A defect that the engine
// finds breaks it in the same way, with an error that has no mark of the
// disk. The goroutine that breaks the engine tells the owner once, through
// OnBroken, which must not call the engine. After the break, each call
// returns the first error, a Write or a Flush that waits returns it, and the
// engine writes nothing and removes nothing. The files of a failed step stay
// under their temporary names, and the next open removes them.
package engine
