package bind

import "github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"

// The operators and the functions of JSON.

func init() {
	register(
		function{name: "json_array"},
		function{name: "json_contains"},
		function{name: "json_exists"},
		function{name: "json_object"},
		function{name: "json_query"},
		function{name: "json_remove"},
		function{name: "json_set"},
		function{name: "json_value"},
	)
}

// jsonRule returns the rule of the postfix operator op: ->'k' or ->>'k'. It
// fails with UNIMPLEMENTED: this server does not run them.
func jsonRule(op syntax.BinaryOp) (postfixRule, error) {
	return nil, notBuilt(notBuiltBinary)
}
