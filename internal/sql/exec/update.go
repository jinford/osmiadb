package exec

import "github.com/osmiadb/osmia/internal/sql/syntax"

// runUpdate refuses UPDATE with UNIMPLEMENTED.
func runUpdate(*run, *syntax.Update) (Result, error) {
	return Result{}, notBuilt("this server does not run UPDATE")
}
