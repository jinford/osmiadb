package types_test

import (
	"testing"

	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

func TestTypeNamesAreTheNamesOfSQL(t *testing.T) {
	for typ, want := range map[types.Type]string{
		{Kind: types.Int64}:                  "INT64",
		{Kind: types.String}:                 "STRING",
		{Kind: types.Bool}:                   "BOOL",
		{Kind: types.String, Nullable: true}: "Nullable(STRING)",
	} {
		if got := typ.String(); got != want {
			t.Errorf("the name of %#v is %q, want %q", typ, got, want)
		}
	}
	if types.Kind(0).Valid() {
		t.Error("the zero Kind is valid")
	}
}

func TestAValueKeepsItsKindAndItsValue(t *testing.T) {
	if v := (types.Value{}); !v.IsNull() || v != types.Null() {
		t.Error("the zero Value is not NULL")
	}
	if v := types.Int64Value(-7); v.IsNull() || v.Kind() != types.Int64 || v.AsInt64() != -7 {
		t.Errorf("Int64Value(-7) has the kind %s and the integer %d", v.Kind(), v.AsInt64())
	}
	if v := types.StringValue(""); v.IsNull() || v.Kind() != types.String || v.AsString() != "" {
		t.Errorf("StringValue(\"\") has the kind %s and the string %q", v.Kind(), v.AsString())
	}
	for _, b := range []bool{false, true} {
		if v := types.BoolValue(b); v.IsNull() || v.Kind() != types.Bool || v.AsBool() != b {
			t.Errorf("BoolValue(%t) has the kind %s and the truth value %t", b, v.Kind(), v.AsBool())
		}
	}
	if types.StringValue("1") == types.Int64Value(1) || types.BoolValue(false) == types.Int64Value(0) || types.BoolValue(false) == types.Null() {
		t.Error("two values of different kinds are equal")
	}
}

func TestAnAccessorOfAnotherKindPanics(t *testing.T) {
	for name, f := range map[string]func(){
		"AsInt64 of NULL":         func() { types.Null().AsInt64() },
		"AsString of an INT64":    func() { types.Int64Value(1).AsString() },
		"AsBool of a STRING":      func() { types.StringValue("t").AsBool() },
		"AsInt64 of a BOOL value": func() { types.BoolValue(true).AsInt64() },
	} {
		func() {
			defer func() {
				if recover() == nil {
					t.Errorf("%s does not panic", name)
				}
			}()
			f()
		}()
	}
}
