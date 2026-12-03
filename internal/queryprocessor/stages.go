package queryprocessor

import (
	"errors"
	"fmt"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/exec"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/plan"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// A statement passes through four stages: the parser turns the text into a
// syntax tree, bind turns the names into objects with the catalog of the
// transaction, the planner chooses the reads, and the executor runs the
// plan with the values of the parameters. Only the executor reads the
// values of the parameters, and only bind reads names.

// statementTx is a transaction in which a statement runs.
type statementTx interface {
	exec.Txn
	// Catalog returns the catalog of the transaction, from which a
	// statement reads the names and the definitions that it only uses.
	Catalog() catalog.Reader
	// SnapshotCatalog returns the catalog at the snapshot of the
	// transaction, without its writes.
	SnapshotCatalog() catalog.Reader
}

// prepare binds the parsed statement in the catalog of tx, with the tenant
// ID of tx and the types that the values params give, and returns its plan.
// It fails with TYPE_MISMATCH when the elements of an Array or the entries
// of a Map in a value have different types.
func prepare(tx statementTx, parsed *syntax.Parsed, params []types.Value) (plan.Plan, error) {
	typs := make([]types.Type, len(params))
	for i, v := range params {
		t, err := types.TypeOf(v)
		if err != nil {
			return nil, ofParameter(err, i)
		}
		typs[i] = t
	}
	c := bind.Catalog{Uses: tx.Catalog(), Reads: catalog.Get(tx.Get), Snapshot: tx.SnapshotCatalog()}
	s, err := bind.Bind(parsed, c, bind.Request{Params: typs, Tenant: tx.Tenant()})
	if err != nil {
		return nil, err
	}
	return plan.Build(s), nil
}

// ofParameter returns err, an error of the value of the parameter at the
// index i, with the number of the parameter in front of its message.
func ofParameter(err error, i int) error {
	var e *dberr.Error
	if !errors.As(err, &e) {
		return err
	}
	//msgcheck:allow the message of e follows the rule, and the number of a parameter is a position
	return dberr.New(e.Reason(), fmt.Sprintf("the parameter %d: %s", i+1, e.Error()))
}
