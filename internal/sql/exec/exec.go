// Package exec runs one SQL statement in a transaction.
//
// The executor reads and writes the Table / State layer only through a Txn.
// The Txn reads the state at the snapshot of the transaction, with the
// writes of the earlier statements of the transaction over it, and keeps the
// writes until the commit. A statement reads through Get and Scan what
// decides the conflicts of the transaction: the keys and the ranges that it
// reads, and the conditions that DDL checks. It reads through the Catalog of
// the Txn the names and the definitions that it only uses, because a
// statement that only uses a definition does not conflict on it.
//
// Each kind of statement that the executor runs has its function in the file
// of the statement. The table runners names them. A kind that the table does
// not name gets UNIMPLEMENTED.
package exec

import (
	"context"
	"fmt"
	"slices"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/sql/catalog"
	"github.com/osmiadb/osmia/internal/sql/syntax"
	"github.com/osmiadb/osmia/internal/storage/kv"
	"github.com/osmiadb/osmia/internal/types"
)

// Txn is the transaction in which a statement runs.
type Txn interface {
	// Get returns the value at key, and adds key to the reads of the
	// transaction.
	Get(key []byte) (value []byte, found bool, err error)
	// Scan calls fn with each key from lower up to upper and its value, in
	// the order of the keys, and adds the range to the reads of the
	// transaction. lower is in the range, and upper is not. A nil upper is
	// after every key. fn must not keep key or value after it returns. Scan
	// stops at the first error of fn, and returns it.
	Scan(lower, upper []byte, fn func(key, value []byte) error) error
	// Catalog returns the catalog of the transaction: the names and the
	// definitions of the objects at its snapshot, with its writes over
	// them. A statement reads with it the names and the definitions that it
	// only uses. Its reads are not reads of the transaction.
	Catalog() Catalog
	// Put writes value at key. The transaction keeps key and value, so the
	// caller does not change them after the call.
	Put(key, value []byte)
	// Delete removes key.
	Delete(key []byte)
	// DeleteRange removes every key from lower up to upper: the keys at the
	// snapshot, and the keys that the transaction wrote before the call.
	// lower is in the range, and upper is not. lower is before upper. A key
	// that the transaction writes after the call stays, and later reads of
	// the transaction see only those keys in the range. The transaction
	// keeps lower and upper, so the caller does not change them after the
	// call.
	DeleteRange(lower, upper []byte)
	// Wrote reports whether the transaction wrote key: a Put or a Delete of
	// key, which no later DeleteRange removed.
	Wrote(key []byte) bool
	// NewObjectID returns an object ID that the instance never gave, for a
	// new object. It is not a read of the transaction, so transactions that
	// create objects at the same time do not conflict on it. The commit of
	// the transaction keeps the counter of the IDs above it.
	NewObjectID() (catalog.ObjectID, error)
	// Require adds a condition that the state at the commit must meet.
	Require(p Precondition)
	// UseTable records that a statement used the definition of the table
	// id, which it read with Lookup. A transaction that wrote conflicts at
	// its commit when a transaction that committed after its snapshot
	// dropped the table.
	UseTable(id catalog.ObjectID)
}

// Catalog gives the names and the definitions of the objects of the catalog.
// A definition that it returns can be shared, so the caller does not change
// it.
type Catalog interface {
	// Name returns the kind and the ID of the object that has the name name
	// in the namespace ns. found is false when no object has the name.
	Name(ns catalog.ObjectID, name string) (target catalog.NameTarget, found bool, err error)
	// Descriptor returns the definition of the object id. found is false
	// when the object has no definition.
	Descriptor(id catalog.ObjectID) (d catalog.Descriptor, found bool, err error)
}

// Precondition is a condition on the state at the commit of a transaction.
// The commit checks each condition of the transaction on the last committed
// state, and fails with the error of the first condition that does not hold.
type Precondition interface {
	Check(state kv.Reader) error
}

// Result is the result of one statement: its count, and the rows that it
// returns.
type Result struct {
	// Count is the count of the statement. It is 0 for a statement that has
	// no count.
	Count uint64
	// HasCount is true when the statement has a count. DDL has none.
	HasCount bool
	// Columns are the columns of the rows. They are nil when the statement
	// returns no rows.
	Columns []Column
	// Rows are the rows, each with one value for each column.
	Rows [][]types.Value
}

// Rows receives the rows of a query as the executor makes them.
type Rows interface {
	// Columns receives the columns of the rows. The executor calls it once,
	// before the first row.
	Columns(cols []Column) error
	// Row receives one row, with one value for each column. The executor
	// does not use values after the call.
	Row(values []types.Value) error
}

// Column is a column of the rows of a result.
type Column struct {
	Name string
	Type types.Type
}

// Entry is the RPC that sends a statement.
type Entry uint8

// The RPCs that send statements.
const (
	// EntryQuery is Query.
	EntryQuery Entry = iota + 1
	// EntryTransaction is ExecuteTx and Transaction.
	EntryTransaction
)

// sendable holds the classes of the statements that each RPC can send.
var sendable = map[Entry][]syntax.Class{
	EntryQuery:       {syntax.ClassQuery},
	EntryTransaction: {syntax.ClassQuery, syntax.ClassTableDML, syntax.ClassStreamDML, syntax.ClassDDL, syntax.ClassAuth},
}

// Check checks that the RPC e can send the statement p, with params values
// of parameters. It returns INVALID_REQUEST when it cannot.
func Check(p *syntax.Parsed, params int, e Entry) error {
	kind := p.Statement.Kind()
	if !slices.Contains(sendable[e], kind.Class()) {
		return notSendable(kind, e)
	}
	if params != p.Params {
		return dberr.New(reasons.InvalidRequest, fmt.Sprintf("the statement has %d parameters, and the request sends %d values", p.Params, params))
	}
	return nil
}

// notSendable returns the INVALID_REQUEST error of the statement of the kind
// that the RPC e cannot send.
func notSendable(kind syntax.StatementKind, e Entry) error {
	var why string
	switch {
	case kind.Class() == syntax.ClassTxControl:
		why = " is a command of osmia sql, and the server does not run it; send the statements of a transaction with ExecuteTx or Transaction"
	case kind.Class() == syntax.ClassControl:
		why = " is a statement of operational control, and is not a part of a transaction; send it alone with Control"
	case e == EntryQuery:
		why = " is not a query, and Query only reads; send it with ExecuteTx or Transaction"
	default:
		why = " cannot be sent with this RPC"
	}
	//msgcheck:allow the name of the kind of the statement is a constant of the parser, such as INSERT
	return dberr.New(reasons.InvalidRequest, kind.String()+why)
}

// run is one statement as it runs.
type run struct {
	ctx    context.Context
	tx     Txn
	params []types.Value
}

// runner runs one statement of its kind.
type runner func(r *run, s syntax.Statement) (Result, error)

// runners holds the function of each kind of statement that the executor
// runs.
var runners = map[syntax.StatementKind]runner{
	syntax.KindSelect:      typed(runSelect),
	syntax.KindInsert:      typed(runInsert),
	syntax.KindUpdate:      typed(runUpdate),
	syntax.KindDelete:      typed(runDelete),
	syntax.KindCreateTable: typed(runCreateTable),
	syntax.KindDropTable:   typed(runDropTable),
}

// typed returns the runner that passes the statement to f as the type of
// the syntax tree of its kind.
func typed[S syntax.Statement](f func(r *run, s S) (Result, error)) runner {
	return func(r *run, s syntax.Statement) (Result, error) { return f(r, s.(S)) }
}

// Execute runs the statement p with the values params of its parameters in
// tx, and returns its result. Check must have accepted p and params. When
// Execute fails, tx can hold a part of the writes of the statement, and the
// transaction must not commit.
func Execute(ctx context.Context, tx Txn, p *syntax.Parsed, params []types.Value) (Result, error) {
	f, ok := runners[p.Statement.Kind()]
	if !ok {
		return Result{}, notBuilt("this server does not run " + p.Statement.Kind().String())
	}
	return f(&run{ctx: ctx, tx: tx, params: params}, p.Statement)
}

// Stream runs the query p with the values params of its parameters in tx,
// as Execute does. It passes the columns of the result to out, and then each
// row, in the order of the result. A SELECT passes each row as soon as it
// has it, so out can make the statement wait, and the statement reads no
// more meanwhile. When Stream fails after it passed rows, those rows are the
// first rows of the result. Check must have accepted p and params for
// EntryQuery.
func Stream(ctx context.Context, tx Txn, p *syntax.Parsed, params []types.Value, out Rows) error {
	if q, ok := p.Statement.(*syntax.Query); ok && p.Statement.Kind() == syntax.KindSelect {
		_, err := (&run{ctx: ctx, tx: tx, params: params}).selectRows(q, out)
		return err
	}
	res, err := Execute(ctx, tx, p, params)
	if err != nil {
		return err
	}
	if err := out.Columns(res.Columns); err != nil {
		return err
	}
	for _, row := range res.Rows {
		if err := out.Row(row); err != nil {
			return err
		}
	}
	return nil
}

// notBuilt returns the UNIMPLEMENTED error for a request that uses a feature
// that this server does not build. msg says what the feature is.
func notBuilt(msg string) error {
	//msgcheck:allow the callers pass messages built from constants and the names of the kinds of statements
	return dberr.New(reasons.Unimplemented, msg)
}
