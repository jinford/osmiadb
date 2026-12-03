package bind

import (
	"time"
	"uuid"

	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// Env is what the expressions of one run of a statement read besides the
// row: the values of the parameters, the transaction time, the source of
// the UUIDs, and the account in which they count their work. The executor
// builds one Env for each run of a statement, and passes it to every
// evaluation of the run, with the row of each.
//
// The row and the Env are two arguments of an evaluation: the row changes at
// each row, and the Env stays for the run. So the executor builds no value
// for each row, and an evaluation inside another, with another row, does not
// change the Env of the outer one.
type Env struct {
	// Params holds the values of the parameters, in their order.
	Params []types.Value
	// Now is the transaction time, to the microsecond: the leader time at
	// which the transaction took its snapshot. A batch that the server runs
	// again takes a new snapshot, so each run of it has the time of its own
	// start. NOW() returns it.
	Now time.Time
	// IDs gives the values of uuidv7() and uuidv4().
	IDs IDs
	// Work counts the work of the evaluations in the account of the
	// statement, which stops them when the statement must end.
	Work Work
}

// IDs gives new UUIDs. Its methods are safe for concurrent use.
type IDs interface {
	// NewV7 returns a UUID of version 7. It is greater than every UUID that
	// NewV7 of the leader returned before, and every UUID that a committed
	// transaction wrote.
	NewV7() uuid.UUID
	// NewV4 returns a random UUID of version 4.
	NewV4() uuid.UUID
}
