// Package logentry defines the log entry: the LSN, the entry, its mutations,
// and their encoding. The leader builds the entries, the Log Layer keeps
// their bytes, and the State Machine applies them. The package belongs to
// none of them, so that the Log Layer and the State Machine use these types
// and do not import each other.
//
// The encoding is the heaviest promise of compatibility: a build
// applies the entries that an earlier build wrote, and refuses an entry with
// a kind of mutation that it does not know.
package logentry
