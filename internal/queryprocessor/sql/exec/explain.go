package exec

import (
	"github.com/osmiadb/osmia/internal/queryprocessor/account"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/plan"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// explainColumns are the columns of the rows of EXPLAIN.
var explainColumns = func() []Column {
	str := types.Of(types.String)
	// STRING can be Nullable, and can be the element of an Array.
	nullable, _ := types.NullableOf(str)
	array, _ := types.ArrayOf(str)
	return []Column{
		{Name: "object_type", Type: str},
		{Name: "schema_name", Type: str},
		{Name: "object_name", Type: str},
		{Name: "key_type", Type: nullable},
		{Name: "key_name", Type: nullable},
		{Name: "range_columns", Type: array},
	}
}()

// explain returns the rows of the plan p of EXPLAIN in tx: a row for each
// read of the statement of p, in the order of the reads. The statement
// does not run, so EXPLAIN reads no row, and its transaction records no
// read of a key or a range. It uses the definition of each table that the
// statement uses, as the statement would: EXPLAIN shows them, so a
// transaction that wrote conflicts when another drops one of them before
// its commit. It holds the rows of its result in the account acct, as a
// SELECT does.
func explain(tx Txn, acct *account.Statement, p *plan.Explain) (Result, error) {
	for _, s := range plan.Scans(p.Of) {
		tx.UseTable(s.Table.Def.ID)
	}
	switch of := p.Of.(type) {
	case *plan.Insert:
		tx.UseTable(of.Table.Def.ID)
	case *plan.TruncateTable:
		tx.UseTable(of.Table.Def.ID)
	}
	res := collected{acct: acct, rows: [][]types.Value{}}
	for _, r := range plan.Reads(p.Of) {
		cols := make([]types.Value, len(r.RangeColumns))
		for i, c := range r.RangeColumns {
			cols[i] = types.StringValue(c)
		}
		err := res.Row([]types.Value{
			types.StringValue(r.ObjectType),
			types.StringValue(r.Schema),
			types.StringValue(r.Object),
			orNull(r.KeyType),
			orNull(r.KeyName),
			types.ArrayValue(cols),
		})
		if err != nil {
			return Result{}, err
		}
	}
	return Result{Count: uint64(len(res.rows)), HasCount: true, Columns: explainColumns, Rows: res.rows}, nil
}

// orNull returns s as a STRING value, or NULL when s is empty.
func orNull(s string) types.Value {
	if s == "" {
		return types.Null()
	}
	return types.StringValue(s)
}
