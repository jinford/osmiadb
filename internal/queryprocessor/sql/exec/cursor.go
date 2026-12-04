package exec

import (
	"errors"

	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/txn"
)

// A statement reads the ranges of each scan and of each path through a
// cursor of its own, which the statement keeps until it ends: a scan of a
// subquery, of an item of a join after the first, and a path run once for
// each outer row, and the cursor keeps the blocks that it read between the
// runs. The outer rows of a page in the order of a key name the related
// rows in the order of their keys too, so the runs read them in one
// forward pass. A cursor reads as the transaction reads, so the rows, the
// read ranges, and the working memory of each run are those of a read
// without it.

// cursor is the cursor of one scan or path of a statement.
type cursor struct {
	// tx is the transaction of the statement, whose Scan reads through the
	// cursor.
	tx cursorTxn
	// busy is true while a read of the cursor runs. A read of the same scan
	// or path inside it, which no plan makes, reads without the cursor.
	busy bool
}

// cursorTxn is the Txn whose Scan reads through the cursor c.
type cursorTxn struct {
	Txn
	c txn.ReadCursor
}

// Scan calls fn with each key from lower up to upper and its value, as the
// Scan of the Txn does, through the cursor.
func (t cursorTxn) Scan(src txn.Source, lower, upper []byte, fn func(key, value []byte) error) error {
	return t.c.Scan(src, lower, upper, fn)
}

// pathCursor is the key of the cursor of the path with an Index in the
// cursors of a statement.
type pathCursor int

// through returns the Txn through which a read of the scan or the path key
// reads, and the function that ends the read. The first read of key opens
// its cursor.
func (r *run) through(key any) (access.Txn, func(), error) {
	c := r.cursors[key]
	if c == nil {
		tc, err := r.tx.Cursor()
		if err != nil {
			return nil, nil, err
		}
		c = &cursor{tx: cursorTxn{Txn: r.tx, c: tc}}
		r.cursors[key] = c
	}
	if c.busy {
		return r.tx, func() {}, nil
	}
	c.busy = true
	return c.tx, func() { c.busy = false }, nil
}

// closeCursors closes the cursors of the statement of r, and returns the
// first error of a close.
func (r *run) closeCursors() error {
	var errs []error
	for key, c := range r.cursors {
		errs = append(errs, c.tx.c.Close())
		delete(r.cursors, key)
	}
	return errors.Join(errs...)
}
