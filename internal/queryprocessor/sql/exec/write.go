package exec

import (
	"fmt"
	"slices"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/plan"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/tenant"
)

// insert runs the plan p of an INSERT. Each row is written before the next
// is evaluated, and reads its primary key through Get, so the transaction
// reads that the key does not exist. The count is the number of the rows.
func (r *run) insert(p *plan.Insert, env *bind.Env) (Result, error) {
	t := p.Table.Table
	r.tx.UseTable(t.Def.ID)
	for i, values := range p.Rows {
		row := make([]types.Value, len(t.Def.Columns))
		for j, x := range values {
			v, err := x.Eval(nil, env)
			if err != nil {
				return Result{}, err
			}
			row[p.Targets[j]] = v
		}
		next, err := access.Encode(t, row)
		if err != nil {
			return Result{}, err
		}
		if err := access.Apply(r.tx, r.acct, &t, "VALUES", access.Change{New: &next, N: i}); err != nil {
			return Result{}, err
		}
	}
	access.Wrote(r.tx, t)
	return Result{Count: uint64(len(p.Rows)), HasCount: true}, nil
}

// update runs the plan p of an UPDATE. It reads the range of the scan
// through Scan, and changes each row for which WHERE holds. The expressions
// of SET read the values of the row before the statement. A row whose
// primary key changes moves to its new key. The primary key stays unique
// over the statement as a whole: the statement first removes the rows that
// move, and then writes them, so that a row can take the key that another
// row of the statement leaves. The count is the number of the rows for
// which WHERE holds, also those whose values do not change. The statement
// holds each change until it writes them, and counts the row before and the
// row after in its working memory.
func (r *run) update(p *plan.Update, env *bind.Env) (Result, error) {
	t := p.Scan.Table.Table
	var changes []access.Change
	err := r.scanWhere(&p.Scan, p.Where, env, func(old access.Row, size int) (bool, error) {
		row := slices.Clone(old.Values)
		for i, x := range p.Values {
			v, err := x.Eval(old.Values, env)
			if err != nil {
				return false, err
			}
			row[p.Targets[i]] = v
		}
		next, err := access.Encode(t, row)
		if err != nil {
			return false, err
		}
		if err := r.acct.Hold(size + next.Size()); err != nil {
			return false, err
		}
		changes = append(changes, access.Change{Old: &old, New: &next, N: len(changes)})
		return true, nil
	})
	if err != nil {
		return Result{}, err
	}
	if err := access.Apply(r.tx, r.acct, &t, "the rows that the statement changes", changes...); err != nil {
		return Result{}, err
	}
	if len(changes) > 0 {
		access.Wrote(r.tx, t)
	}
	return Result{Count: uint64(len(changes)), HasCount: true}, nil
}

// delete runs the plan p of a DELETE. It reads the range of the scan through
// Scan, and removes each row for which WHERE holds. The count is the number
// of the rows that it removes. The statement holds each row that it removes
// until it writes them, and counts it in its working memory.
func (r *run) delete(p *plan.Delete, env *bind.Env) (Result, error) {
	t := p.Scan.Table.Table
	var removed []access.Change
	err := r.scanWhere(&p.Scan, p.Where, env, func(old access.Row, size int) (bool, error) {
		if err := r.acct.Hold(size); err != nil {
			return false, err
		}
		removed = append(removed, access.Change{Old: &old, N: len(removed)})
		return true, nil
	})
	if err != nil {
		return Result{}, err
	}
	if err := access.Apply(r.tx, r.acct, &t, "the rows that the statement removes", removed...); err != nil {
		return Result{}, err
	}
	if len(removed) > 0 {
		access.Wrote(r.tx, t)
	}
	return Result{Count: uint64(len(removed)), HasCount: true}, nil
}

// truncateTable runs the plan p of a TRUNCATE TABLE. It removes the rows of
// the tenant of FOR TENANT, or else the rows of the table that the
// transaction writes, of its tenant or of every tenant. It removes them as
// ranges of keys, so it reads no row, and holds none. The rows that the
// transaction writes after it stay. The statement has no count.
func (r *run) truncateTable(p *plan.TruncateTable, env *bind.Env) (Result, error) {
	t := p.Table.Table
	r.tx.UseTable(t.Def.ID)
	if p.Tenant == nil {
		if err := access.TruncateTable(r.tx, t); err != nil {
			return Result{}, err
		}
	} else {
		id, err := r.namedTenant(p.Tenant, "FOR TENANT", env)
		if err != nil {
			return Result{}, err
		}
		if err := access.TruncateTenant(r.tx, t.Def, id); err != nil {
			return Result{}, err
		}
	}
	access.Wrote(r.tx, t)
	return Result{}, nil
}

// purgeTenant runs the plan p of a PURGE TENANT. It removes the rows of the
// tenant in each table with a tenant column that exists at the commit, as
// ranges of keys, so it reads no row, and uses no table. The rows that the
// transaction writes after it stay. The statement has no count.
func (r *run) purgeTenant(p *plan.PurgeTenant, env *bind.Env) (Result, error) {
	id, err := r.namedTenant(p.Tenant, "PURGE TENANT", env)
	if err != nil {
		return Result{}, err
	}
	if err := r.tx.DeleteRanges(access.PurgeTenant(id)); err != nil {
		return Result{}, err
	}
	return Result{}, nil
}

// namedTenant returns the tenant ID of the value of x, which the clause
// clause of the statement names. It fails with INVALID_VALUE when the value
// is NULL, or breaks the rule of tenant IDs, and with TENANT_MISMATCH when
// the transaction has another tenant ID. A NULL does not stand for every
// tenant, so that a parameter with no value does not widen the statement.
func (r *run) namedTenant(x *bind.Expr, clause string, env *bind.Env) (tenant.ID, error) {
	v, err := x.Eval(nil, env)
	if err != nil {
		return tenant.ID{}, err
	}
	if v.IsNull() {
		//msgcheck:allow the clause is a constant of the callers
		return tenant.ID{}, dberr.New(reasons.InvalidValue, fmt.Sprintf("the tenant ID of %s is NULL, and a NULL names no tenant", clause))
	}
	id, err := tenant.Of(v, "the tenant ID of "+clause)
	if err != nil {
		return tenant.ID{}, err
	}
	if tx, ok := r.tx.Tenant().Get(); ok {
		if s, _ := id.Get(); s != tx {
			//msgcheck:allow the clause is a constant of the callers
			return tenant.ID{}, dberr.New(reasons.TenantMismatch, fmt.Sprintf("%s names another tenant ID than the transaction; a transaction with a tenant ID works only on its tenant", clause))
		}
	}
	return id, nil
}

// createTable runs the plan p of a CREATE TABLE. The table gets an object ID
// that the instance never gave, which is not a read of the transaction, so
// two transactions that create tables of other names at the same time do
// not conflict. DDL has no count.
func (r *run) createTable(p *plan.CreateTable) (Result, error) {
	id, err := r.tx.NewObjectID()
	if err != nil {
		return Result{}, err
	}
	def := *p.Def
	def.ID = id
	if err := access.CreateTable(r.tx, p.Namespace, p.Name, &def); err != nil {
		return Result{}, err
	}
	return Result{}, nil
}
