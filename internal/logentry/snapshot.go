package logentry

// Snapshot is the state at one LSN. The State Machine writes it. The Log
// Layer keeps it, and passes it to a State Machine that starts before its
// LSN.
//
// The Data that the State Machine writes is the encoding of one entry that
// builds the state from the empty state: the leader time of the state, a
// TablePut for each key of the Table / State layer in the order of the keys,
// and then a StreamAppend at position 0 with all the events of each stream,
// in the order of the streams. So a snapshot has the forward compatible
// encoding of an entry: a build skips the fields that it does not know, and
// refuses a kind of mutation that it does not know.
type Snapshot struct {
	// LSN is the LSN of the last entry in the state.
	LSN LSN
	// Data is what the State Machine needs to restore the state. The Log
	// Layer does not read it.
	Data []byte
}
