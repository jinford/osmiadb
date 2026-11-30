package a

import "github.com/osmiadb/osmia/internal/dberr"

// A test builds errors from any value.
func build(name string) *dberr.Error { return dberr.New(1, name) }
