// Package exec is the last stage of SQL: it runs the plan of one statement
// in a transaction, with the values of the parameters.
//
// The executor reads and writes the Table / State layer only through
// package access, which turns the rows of the statements into keys, and a
// Txn. The Txn reads the state at the snapshot of the transaction, with the
// writes of the earlier statements of the transaction over it, and keeps the
// writes until the commit. A statement reads through Get and Scan what
// decides the conflicts of the transaction: the keys and the ranges that it
// reads. The executor reads no name and builds no key: the plan holds the
// tables, and access builds the keys.
//
// The executor evaluates the expressions of a statement in one bind.Env:
// the values of the parameters, the transaction time, which it reads from
// the Txn, the source of the UUIDs, which the caller gives, and the account
// of the statement, in which the evaluations count their work. It is the
// QueryRunner of that Env: an expression runs a subquery through it, and
// the run of a subquery has its own Env, with the row of the expression as
// the first of its outer frames.
//
// The plan of a query is a tree of nodes, and one function runs the nodes
// of each type. The file of a node registers its function. The functions
// are in node.go (the function of a node, and the nodes that no area owns),
// scan.go, join.go, and sort.go.
//
// A statement counts the rows that it holds in the account of the
// statement: the rows that it sorts, the changes of an UPDATE, the rows that
// a DELETE removes, the rows that an INSERT ... SELECT writes, the rows that
// RETURNING reads, and the values of the rows of the result that Execute
// returns. A run of a subquery counts the rows that it holds until it ends,
// and the result that a statement keeps of a subquery counts its rows until
// the statement ends.
// A statement passes each turn of a loop that runs once for each row or key
// through the account. The account refuses the rows over the limit of the
// working memory, and stops the loops when the request was canceled, or the
// transaction held its snapshot past its limit.
package exec

import (
	"fmt"
	"slices"
	"time"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/account"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/plan"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/txn"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/tenant"
)

// Txn is the transaction in which a statement runs. The statement reads and
// writes the keys of the tables through package access.
type Txn interface {
	access.Txn
	// NewObjectID returns an object ID that the instance never gave, for a
	// new object. It is not a read of the transaction, so transactions that
	// create objects at the same time do not conflict on it. The commit of
	// the transaction keeps the counter of the IDs above it.
	NewObjectID() (catalog.ObjectID, error)
	// UseTable records that a statement used the definition of the table
	// id, which bind read from the catalog of the transaction. A
	// transaction that wrote conflicts at its commit when a transaction that
	// committed after its snapshot dropped the table.
	UseTable(id catalog.ObjectID)
	// DeleteRanges removes the ranges that r builds in the catalog of the
	// transaction. The commit builds them again in the catalog of the
	// commit when the catalog changed after the snapshot.
	DeleteRanges(r txn.Ranges) error
	// Tenant returns the tenant ID of the transaction, or the zero ID when
	// it has none.
	Tenant() tenant.ID
	// Time returns the transaction time: the leader time at which the
	// leader took the snapshot of the transaction.
	Time() time.Time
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
type Column = bind.Column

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

// noTenant holds the classes of the statements that a transaction with a
// tenant ID cannot run, with the reason. The definitions and the privileges
// belong to no tenant.
var noTenant = map[syntax.Class]string{
	syntax.ClassDDL:  " changes a definition, and a definition belongs to no tenant; send it in a transaction without a tenant ID",
	syntax.ClassAuth: " changes roles, privileges, or tokens, which belong to no tenant; send it in a transaction without a tenant ID",
}

// Check checks that the RPC e can send the statement p, with params values
// of parameters, in a transaction or a query with the tenant ID tn. It
// returns INVALID_REQUEST when it cannot.
func Check(p *syntax.Parsed, params int, e Entry, tn tenant.ID) error {
	kind := p.Statement.Kind()
	if !slices.Contains(sendable[e], kind.Class()) {
		return notSendable(kind, e)
	}
	if why, refused := noTenant[kind.Class()]; refused {
		if _, ok := tn.Get(); ok {
			//msgcheck:allow the name of the kind of the statement is a constant of the parser, such as CREATE TABLE
			return dberr.New(reasons.InvalidRequest, kind.String()+why)
		}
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

// run is one statement as it runs, or one run of a subquery of it.
type run struct {
	tx Txn
	// acct is the account of the statement, or of the run of the subquery.
	acct *account.Statement
	// subqueries holds the node of each subquery of the statement, at the
	// Index of its bind.Subquery.
	subqueries []plan.Node
	// kept holds what the statement keeps of its subqueries, by the Index
	// of their bind.Subquery. The runs of its subqueries share it.
	kept map[int]any
}

// newRun returns the run of the plan p of a statement in tx, with the
// account acct of the statement, and the Env of its evaluations, with the
// values params of its parameters and the source ids of the UUIDs. Its
// expressions read the transaction time of tx, to the microsecond of a
// TIMESTAMP, and count their work in acct. The statement uses the
// definition of each table that it scans.
func newRun(tx Txn, acct *account.Statement, p plan.Plan, params []types.Value, ids bind.IDs) (*run, *bind.Env) {
	for _, s := range plan.Scans(p) {
		tx.UseTable(s.Table.Def.ID)
	}
	r := &run{tx: tx, acct: acct, subqueries: plan.Subqueries(p), kept: map[int]any{}}
	return r, &bind.Env{Params: params, Now: tx.Time().Truncate(time.Microsecond), IDs: ids, Work: acct, Queries: r}
}

// Execute runs the plan p with the values params of its parameters in tx,
// with the account acct of the statement, and returns its result. params
// has a value of the kind that bind took for each parameter, and ids gives
// the UUIDs of the statement. When Execute fails, tx can hold a part of the
// writes of the statement, and the transaction must not commit.
func Execute(tx Txn, acct *account.Statement, p plan.Plan, params []types.Value, ids bind.IDs) (Result, error) {
	r, env := newRun(tx, acct, p, params, ids)
	switch p := p.(type) {
	case *plan.Select:
		res := collected{acct: acct, rows: [][]types.Value{}}
		n, err := r.selectRows(p, env, &res)
		if err != nil {
			return Result{}, err
		}
		return Result{Count: n, HasCount: true, Columns: res.columns, Rows: res.rows}, nil
	case *plan.Explain:
		return explain(tx, acct, p)
	case *plan.Insert:
		return r.insert(p, env)
	case *plan.Update:
		return r.update(p, env)
	case *plan.Delete:
		return r.delete(p, env)
	case *plan.TruncateTable:
		return r.truncateTable(p, env)
	case *plan.PurgeTenant:
		return r.purgeTenant(p, env)
	case *plan.CreateTable:
		return r.createTable(p)
	case *plan.DropTable:
		access.DropTable(tx, p.Namespace, p.Name, p.ID)
		return Result{}, nil
	case *plan.Nothing:
		return Result{}, nil
	}
	return Result{}, fmt.Errorf("the executor has no function for the plan %T", p)
}

// Stream runs the plan p of a query with the values params of its
// parameters and the source ids of the UUIDs in tx, as Execute does. It
// passes the columns of the result to out, and then each row, in the order
// of the result. A SELECT passes each row as soon as it has it, so out can
// make the statement wait, and the statement reads no more meanwhile. When
// Stream fails after it passed rows, those rows are the first rows of the
// result.
func Stream(tx Txn, acct *account.Statement, p plan.Plan, params []types.Value, ids bind.IDs, out Rows) error {
	if s, ok := p.(*plan.Select); ok {
		r, env := newRun(tx, acct, p, params, ids)
		_, err := r.selectRows(s, env, out)
		return err
	}
	res, err := Execute(tx, acct, p, params, ids)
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
