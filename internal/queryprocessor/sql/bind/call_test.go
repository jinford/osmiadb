package bind

import (
	"strconv"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// A call finds its function by the name without case. A name that no
// function has fails with SQL_SYNTAX at the name. A function that this
// server does not run, such as an aggregate function, fails with
// UNIMPLEMENTED.
func TestACallFindsItsFunctionByNameWithoutCase(t *testing.T) {
	var n int
	cat := oneTable{t: items(t), reads: &n}
	for _, c := range []struct {
		sql  string
		want failure
	}{
		{"SELECT no_such_function(1) AS n", failure{reasons.SqlSyntax, "7"}},
		{"SELECT id FROM t WHERE id = No_Such_Function()", failure{reasons.SqlSyntax, "28"}},
		{"SELECT count(*) AS n FROM t", failure{reason: reasons.Unimplemented}},
		{"SELECT COUNT(DISTINCT id) AS n FROM t", failure{reason: reasons.Unimplemented}},
		{"SELECT Sum(id) AS n FROM t", failure{reason: reasons.Unimplemented}},
		{"SELECT unnest(ARRAY[1]) AS n", failure{reason: reasons.Unimplemented}},
		{"SELECT last_insert_value(t.id) AS n", failure{reason: reasons.Unimplemented}},
	} {
		_, err := bindIn(t, c.sql, cat, cat)
		if got := failureOf(t, err); got != c.want {
			t.Errorf("%s: %v (%+v), want %+v", c.sql, err, got, c.want)
		}
	}
}

// registerForTest registers f for the test t, and removes it at the end of
// t.
func registerForTest(t *testing.T, f function) {
	t.Helper()
	register(f)
	t.Cleanup(func() { delete(functions, f.name) })
}

// A call of a volatile function is Volatile, and so is each expression
// that takes it as an operand. A call reads no column when its arguments
// read none. A call of a function that is not an aggregate function fails
// with SQL_SYNTAX for * and DISTINCT.
func TestACallOfAVolatileFunctionIsVolatile(t *testing.T) {
	registerForTest(t, function{name: "test_volatile", volatile: true, compile: func(b *binder, e *syntax.Call, sc *scope) (*Expr, error) {
		return constantOf(types.Int64Value(1), types.Of(types.Int64)), nil
	}})
	var n int
	cat := oneTable{t: items(t), reads: &n}
	for _, c := range []struct {
		expr               string
		volatile, constant bool
	}{
		{"test_volatile()", true, true},
		{"TEST_VOLATILE() + id", true, false},
		{"-test_volatile()", true, true},
		{"CAST(test_volatile() AS STRING)", true, true},
		{"ARRAY[1, test_volatile()]", true, true},
		{"test_volatile() = 1 AND id = 1", true, false},
		{"test_volatile() IS NULL", true, true},
		{"1 + 1", false, true},
		{"id = ?", false, false},
	} {
		s, err := bindIn(t, "SELECT "+c.expr+" AS v FROM t", cat, cat, types.Of(types.Int64))
		if err != nil {
			t.Errorf("%s: %v", c.expr, err)
			continue
		}
		x := s.(*Select).Items[0]
		if x.Volatile != c.volatile || x.Deps.None() != c.constant {
			t.Errorf("%s is Volatile %t and a constant %t, want %t and %t", c.expr, x.Volatile, x.Deps.None(), c.volatile, c.constant)
		}
	}
	for _, sql := range []string{"SELECT test_volatile(*) AS v", "SELECT test_volatile(DISTINCT 1) AS v"} {
		_, err := bindIn(t, sql, cat, cat)
		if got, want := failureOf(t, err), (failure{reasons.SqlSyntax, strconv.Itoa(strings.Index(sql, "test_volatile"))}); got != want {
			t.Errorf("%s: %v (%+v), want %+v", sql, err, got, want)
		}
	}
}

// Two functions of one name, and a name that is not in lower case, stop the
// program at the registration.
func TestARegistrationOfADuplicateOrUpperCaseNamePanics(t *testing.T) {
	for _, f := range []function{{name: "count"}, {name: "Test_Upper"}} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("register of the function %s did not panic", f.name)
				}
			}()
			register(f)
		}()
	}
	if _, ok := functions["Test_Upper"]; ok {
		t.Errorf("register added the function Test_Upper")
	}
}
