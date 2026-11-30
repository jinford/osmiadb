package exec

import (
	"github.com/osmiadb/osmia/internal/sql/catalog"
	"github.com/osmiadb/osmia/internal/sql/syntax"
	"github.com/osmiadb/osmia/internal/types"
)

// runSelect runs SELECT * FROM <table>. It reads every row of the table
// through Scan, so the transaction reads the whole range of the rows of the
// table. The count is the number of the rows.
func runSelect(r *run, q *syntax.Query) (Result, error) {
	if len(q.With) > 0 || len(q.Selects) != 1 || len(q.OrderBy) > 0 || q.Limit != nil || q.Offset != nil {
		return Result{}, notBuilt("this server runs only SELECT * FROM <table>, with no WITH, UNION, ORDER BY, LIMIT, or OFFSET")
	}
	s := q.Selects[0]
	if s.Distinct || s.From == nil || len(s.From.Joins) > 0 || s.Where != nil || len(s.GroupBy) > 0 || s.Having != nil {
		return Result{}, notBuilt("this server runs only SELECT * FROM <table>, with no DISTINCT, JOIN, WHERE, GROUP BY, or HAVING")
	}
	if len(s.Items) != 1 || !s.Items[0].Star || s.Items[0].Table != nil {
		return Result{}, notBuilt("this server runs only SELECT * FROM <table>, with no list of expressions")
	}
	from, ok := s.From.First.(*syntax.TableName)
	if !ok {
		return Result{}, notBuilt("this server runs only SELECT * FROM <table>, with no function in FROM")
	}
	t, _, err := table(from.Name, r.tx.Lookup)
	if err != nil {
		return Result{}, err
	}
	var rows [][]types.Value
	span := catalog.RowSpan(t.ID)
	err = r.tx.Scan(span.Start, span.End, func(key, value []byte) error {
		if err := r.ctx.Err(); err != nil {
			return err
		}
		row, err := t.DecodeRow(key, value)
		if err != nil {
			return err
		}
		rows = append(rows, row)
		return nil
	})
	if err != nil {
		return Result{}, err
	}
	return Result{Count: uint64(len(rows)), HasCount: true, Columns: columns(t), Rows: rows}, nil
}
