package exec

import (
	"errors"
	"slices"
	"testing"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"github.com/osmiadb/osmia/internal/queryprocessor/account"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/bind"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/plan"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/tenant"
)

// oneTable is a catalog with the namespace public and its table t alone.
type oneTable struct{ t *catalog.Table }

func (c oneTable) Name(ns catalog.ObjectID, name string) (catalog.NameTarget, bool, error) {
	switch {
	case ns == catalog.NoNamespace && name == catalog.PublicName:
		return catalog.NameTarget{Kind: catalog.KindNamespace, ID: catalog.PublicID}, true, nil
	case ns == catalog.PublicID && name == "t":
		return c.t.Object(), true, nil
	}
	return catalog.NameTarget{}, false, nil
}

func (c oneTable) Descriptor(id catalog.ObjectID) (catalog.Descriptor, bool, error) {
	if id == c.t.ID {
		return c.t, true, nil
	}
	return nil, false, nil
}

// rangeOf returns the range of the scan of the table t (a INT64, b INT64,
// PRIMARY KEY (a, b)) by the SELECT with the condition where.
func rangeOf(t *testing.T, where string) plan.Range {
	t.Helper()
	tbl := catalog.NewTable(7)
	for _, name := range []string{"a", "b"} {
		if _, err := tbl.AddColumn(name, types.Of(types.Int64)); err != nil {
			t.Fatal(err)
		}
	}
	if err := tbl.SetPrimaryKey("_pkey", []catalog.ColumnID{1, 2}); err != nil {
		t.Fatal(err)
	}
	p, perr := syntax.Parse("SELECT * FROM t WHERE " + where)
	if perr != nil {
		t.Fatal(perr)
	}
	c := oneTable{t: tbl}
	s, err := bind.Bind(p, bind.Catalog{Uses: c, Reads: c}, bind.Request{})
	if err != nil {
		t.Fatal(err)
	}
	return plan.Scans(plan.Build(s))[0].Range
}

// The values of the list of an IN that narrows a scan count in the working
// memory of the statement, by the bytes of the values, until the scan
// releases them: the scan of the list of values that fill the working
// memory runs, and one more byte fails with SIZE_LIMIT_EXCEEDED. A
// condition of one value counts nothing.
func TestTheValuesOfAnInCountInTheWorkingMemoryOfTheScan(t *testing.T) {
	list := []types.Value{types.Int64Value(1), types.Int64Value(2), types.Int64Value(3)}
	size := access.ValuesSize(list)
	r := rangeOf(t, "a IN (1, 2, 3) AND b = 4")
	for _, c := range []struct {
		held int
		ok   bool
	}{
		{account.MemoryMax - size, true},
		{account.MemoryMax - size + 1, false},
	} {
		acct := account.NewRequest(t.Context(), tenant.ID{}, account.User).Transaction(func() error { return nil }).Statement()
		if err := acct.Hold(c.held); err != nil {
			t.Fatal(err)
		}
		scope := acct.Scope()
		_, ok, err := values(r, nil, &bind.Env{Work: acct}, func() *account.Statement { return scope }, &rangeBuffer{})
		var e *dberr.Error
		switch {
		case c.ok && (err != nil || !ok || scope.Memory() != int64(size)):
			t.Errorf("the values of the IN with %d bytes held = %v, %v, and the scan holds %d bytes; want the range, and %d bytes", c.held, ok, err, scope.Memory(), size)
		case !c.ok && (!errors.As(err, &e) || e.Reason() != reasons.SizeLimitExceeded):
			t.Errorf("the values of the IN with %d bytes held = %v, want SIZE_LIMIT_EXCEEDED", c.held, err)
		}
		scope.Release()
		if n := acct.Memory(); n != int64(c.held) {
			t.Errorf("the statement holds %d bytes after the scan released its values, want %d", n, c.held)
		}
	}
	_, ok, err := values(rangeOf(t, "a = 1 AND b IN (2)"), nil, &bind.Env{}, func() *account.Statement {
		t.Fatal("the values of conditions of one value count in the working memory")
		return nil
	}, &rangeBuffer{})
	if err != nil || !ok {
		t.Errorf("the values of conditions of one value = %v, %v; want the range", ok, err)
	}
}

// indexedRangeOf returns the range of the scan of the table t (a INT64,
// s Nullable(STRING), e Array(STRING), PRIMARY KEY (a)), with the indexes
// by_s (s) and by_e (e), by the SELECT with the condition where.
func indexedRangeOf(t *testing.T, where string) plan.Range {
	t.Helper()
	tbl := catalog.NewTable(7)
	nullString, err := types.NullableOf(types.Of(types.String))
	if err != nil {
		t.Fatal(err)
	}
	arr, err := types.ArrayOf(types.Of(types.String))
	if err != nil {
		t.Fatal(err)
	}
	for _, c := range []catalog.Column{{Name: "a", Type: types.Of(types.Int64)}, {Name: "s", Type: nullString}, {Name: "e", Type: arr}} {
		if _, err := tbl.AddColumn(c.Name, c.Type); err != nil {
			t.Fatal(err)
		}
	}
	if err := tbl.SetPrimaryKey("_pkey", []catalog.ColumnID{1}); err != nil {
		t.Fatal(err)
	}
	for name, id := range map[string]catalog.ColumnID{"by_s": 2, "by_e": 3} {
		if _, err := tbl.AddIndex(name, []catalog.IndexColumn{{ID: id}}); err != nil {
			t.Fatal(err)
		}
	}
	p, perr := syntax.Parse("SELECT * FROM t WHERE " + where)
	if perr != nil {
		t.Fatal(perr)
	}
	c := oneTable{t: tbl}
	s, err := bind.Bind(p, bind.Catalog{Uses: c, Reads: c}, bind.Request{})
	if err != nil {
		t.Fatal(err)
	}
	return plan.Scans(plan.Build(s))[0].Range
}

// The values of a range leave out the NULL of '=' and of IN, which equals
// no value, and IS NULL takes the NULL of its column. has takes its value,
// has_any its elements, and has_all its first element, which each of its
// rows has. A NULL argument of a call, and has_any of no element, hold no
// row, and has_all of no element narrows nothing.
func TestTheValuesOfARangeFollowTheirConditions(t *testing.T) {
	x, y, null := types.StringValue("x"), types.StringValue("y"), types.Null()
	for _, c := range []struct {
		where string
		ok    bool
		want  [][]types.Value
	}{
		{"s IS NULL", true, [][]types.Value{{null}}},
		{"s = NULL", false, nil},
		{"s IN ('x', NULL)", true, [][]types.Value{{x}}},
		{"s IN (NULL, NULL)", false, nil},
		{"has(e, 'x')", true, [][]types.Value{{x}}},
		{"has(e, NULL)", false, nil},
		{"has_any(e, ARRAY['x', 'y'])", true, [][]types.Value{{x, y}}},
		{"has_any(e, CAST(ARRAY[] AS Array(STRING)))", false, nil},
		{"has_all(e, ARRAY['y', 'x'])", true, [][]types.Value{{y}}},
		{"has_all(e, CAST(ARRAY[] AS Array(STRING)))", true, nil},
	} {
		r, ok, err := values(indexedRangeOf(t, c.where), nil, &bind.Env{}, func() *account.Statement {
			return account.NewRequest(t.Context(), tenant.ID{}, account.User).Transaction(func() error { return nil }).Statement()
		}, &rangeBuffer{})
		var got [][]types.Value
		for _, col := range r.Columns {
			got = append(got, col.Equal...)
		}
		if err != nil || ok != c.ok || len(r.Columns) > 1 || !slices.EqualFunc(got, c.want, func(a, b []types.Value) bool { return slices.EqualFunc(a, b, types.Equal) }) {
			t.Errorf("the values of %s = %v, %v, %v; want %v and %v", c.where, got, ok, err, c.want, c.ok)
		}
	}
}

// The elements of has_any count in the working memory of the statement, as
// the values of IN do: the scan of the elements that fill the working
// memory runs, and one more byte fails with SIZE_LIMIT_EXCEEDED.
func TestTheElementsOfHasAnyCountInTheWorkingMemoryOfTheScan(t *testing.T) {
	list := []types.Value{types.StringValue("x"), types.StringValue("y")}
	size := access.ValuesSize(list)
	r := indexedRangeOf(t, "has_any(e, ARRAY['x', 'y'])")
	for _, c := range []struct {
		held int
		ok   bool
	}{
		{account.MemoryMax - size, true},
		{account.MemoryMax - size + 1, false},
	} {
		acct := account.NewRequest(t.Context(), tenant.ID{}, account.User).Transaction(func() error { return nil }).Statement()
		if err := acct.Hold(c.held); err != nil {
			t.Fatal(err)
		}
		scope := acct.Scope()
		_, ok, err := values(r, nil, &bind.Env{Work: acct}, func() *account.Statement { return scope }, &rangeBuffer{})
		var e *dberr.Error
		switch {
		case c.ok && (err != nil || !ok || scope.Memory() != int64(size)):
			t.Errorf("the elements of has_any with %d bytes held = %v, %v, and the scan holds %d bytes; want the range, and %d bytes", c.held, ok, err, scope.Memory(), size)
		case !c.ok && (!errors.As(err, &e) || e.Reason() != reasons.SizeLimitExceeded):
			t.Errorf("the elements of has_any with %d bytes held = %v, want SIZE_LIMIT_EXCEEDED", c.held, err)
		}
		scope.Release()
	}
}
