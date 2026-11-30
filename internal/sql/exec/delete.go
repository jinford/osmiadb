package exec

import "github.com/osmiadb/osmia/internal/sql/syntax"

// runDelete refuses DELETE with UNIMPLEMENTED.
func runDelete(*run, *syntax.Delete) (Result, error) {
	return Result{}, notBuilt("this server does not run DELETE")
}
