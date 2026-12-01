// Package types is a stub of the package of the values of rows.
package types

type Kind int

type Value struct{}

func (v Value) IsNull() bool     { return false }
func (v Value) Kind() Kind       { return 0 }
func (v Value) AsInt64() int64   { return 0 }
func (v Value) AsString() string { return "" }
func (v Value) AsBool() bool     { return false }
