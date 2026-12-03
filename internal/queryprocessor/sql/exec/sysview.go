package exec

import (
	"errors"

	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/plan"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/sysview"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

func init() { register((*run).systemView) }

// errEnough stops the read of a view when the receiver of its rows takes no
// more.
var errEnough = errors.New("the receiver of the rows of the view takes no more")

// systemView runs the SystemView n: it reads the view in the transaction of
// the run, with the state of the server that the leader gives, and passes
// each row that the transaction sees. The size of a row is the size of its
// values in a row of a result. Each row passes its turn through the
// account.
func (r *run) systemView(n *plan.SystemView, _ *bind.Env, _ []types.Value, out emit) error {
	c := &sysview.Context{Catalog: r.tx.Catalog(), Look: r.tx.LookupRange, Tenant: r.tx.Tenant(), Acct: r.acct, Server: r.lead.Server()}
	err := sysview.Read(n.View, c, func(row []types.Value) error {
		size := access.ValuesSize(row)
		if err := r.acct.Pass(size); err != nil {
			return err
		}
		more, err := out(row, size)
		switch {
		case err != nil:
			return err
		case !more:
			return errEnough
		}
		return nil
	})
	if errors.Is(err, errEnough) {
		return nil
	}
	return err
}
