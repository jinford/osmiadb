package queryprocessor

import (
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/exec"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/plan"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/tenant"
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
	// Tenant returns the tenant ID of the transaction, or the zero ID when
	// it has none.
	Tenant() tenant.ID
}

// prepare binds the parsed statement in the catalog of tx, with the tenant
// ID of tx and the kinds of the values params, and returns its plan.
func prepare(tx statementTx, parsed *syntax.Parsed, params []types.Value) (plan.Plan, error) {
	kinds := make([]types.Kind, len(params))
	for i, v := range params {
		kinds[i] = v.Kind()
	}
	c := bind.Catalog{Uses: tx.Catalog(), Reads: catalog.Get(tx.Get)}
	s, err := bind.Bind(parsed, c, bind.Request{Params: kinds, Tenant: tx.Tenant()})
	if err != nil {
		return nil, err
	}
	return plan.Build(s), nil
}
