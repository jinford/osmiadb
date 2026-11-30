// Package diskerr marks the errors of the disk after which the process
// stops: a write that could not be made durable, and data that could not be
// read correctly. Each layer that keeps data on a disk marks its errors with
// it: the Log Layer, the Table / State layer, and the Stream layer. The stop
// path tells the cases apart by the marks.
//
// A mark keeps the error that it marks. errors.Is reports the mark, and the
// causes of the error.
package diskerr

import "errors"

// ErrWriteFailed marks a write or a sync that failed. The layer cannot tell
// whether the data reached the disk, and a second sync does not make it
// sure, so the layer does not try the write again.
var ErrWriteFailed = errors.New("a write could not be made durable")

// ErrDataCorrupted marks data that the layer could not read correctly: a
// checksum did not match, or a read had an I/O error. The layer does not skip
// or repair the data.
var ErrDataCorrupted = errors.New("committed data could not be read correctly")

// WriteFailed returns err with the mark ErrWriteFailed, or nil when err is
// nil.
func WriteFailed(err error) error { return mark(ErrWriteFailed, err) }

// Corrupted returns err with the mark ErrDataCorrupted, or nil when err is
// nil.
func Corrupted(err error) error { return mark(ErrDataCorrupted, err) }

func mark(kind, err error) error {
	if err == nil {
		return nil
	}
	return &marked{kind: kind, err: err}
}

// marked is an error with a mark. Its message is the message of err.
type marked struct {
	kind error
	err  error
}

func (e *marked) Error() string { return e.err.Error() }

func (e *marked) Unwrap() error { return e.err }

func (e *marked) Is(target error) bool { return target == e.kind }
