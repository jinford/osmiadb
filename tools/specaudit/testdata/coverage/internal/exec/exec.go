// Package exec runs some statements.
package exec

import (
	"example.com/fx/internal/gen/defs/reasons"
	"example.com/fx/internal/queryprocessor/sql/syntax"
)

const rowLimit = "row"

func field(f reasons.MetadataField, v string) string { return v }

// Run uses the items.
func Run(st any, op syntax.BinaryOp, t syntax.TypeKind, kind string) []string {
	switch st.(type) {
	case *syntax.Delete, *syntax.In:
	}
	_ = op == syntax.OpAdd || op == syntax.OpDistinct
	_ = t == syntax.TypeBool
	_ = syntax.KindDropTable
	return []string{
		field(reasons.MetadataLimit, rowLimit),
		field(reasons.MetadataLimit, kind),
		"request",
	}
}
