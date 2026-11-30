package exec

import "github.com/osmiadb/osmia/internal/sql/syntax"

// runDropTable refuses DROP TABLE with UNIMPLEMENTED.
func runDropTable(*run, *syntax.DropTable) (Result, error) {
	return Result{}, notBuilt("this server does not run DROP TABLE")
}
