// Package typestest helps the tests of the packages that use the types and
// the values of package types. It builds types that a test writes as
// constants, and makes values of a type from a source of random numbers.
package typestest

import "github.com/osmiadb/osmia/internal/queryprocessor/types"

// Nullable returns Nullable(t). It panics when t cannot be Nullable, so a
// test writes it only for a type that can.
func Nullable(t types.Type) types.Type {
	n, err := types.NullableOf(t)
	if err != nil {
		panic(err)
	}
	return n
}

// Must returns t, and panics when err is not nil. A test wraps the call of a
// function that builds a type that the test knows to be valid.
func Must(t types.Type, err error) types.Type {
	if err != nil {
		panic(err)
	}
	return t
}
