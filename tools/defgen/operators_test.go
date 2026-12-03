package main

import (
	"strings"
	"testing"
)

const (
	operatorsPath       = "defs/operators.txtpb"
	operatorsSchemaFile = "proto/osmia/defs/v1/operators.proto"
)

func TestRendersTheOperators(t *testing.T) {
	t.Parallel()
	doc := readFile(t, "../../"+expressionsDoc)
	for _, row := range []string{
		// The operators of a group take the same types, and one of them adds
		// a rule.
		"| Arithmetic | `+`, `-`, `*`, `/`, unary `-` | `INT64`, `UINT64`, `DECIMAL`, `FLOAT64`. Unary `-` does not take `UINT64` |\n",
		// Another spelling of an operator.
		"| Equality | `=`, `!=` (`<>`) | Every type, also `JSON`, `Array(T)`, `Struct`, and `Map` |\n",
		// The operators of a group take different types.
		"| Range and set | `[NOT] BETWEEN`, `[NOT] IN` | `[NOT] BETWEEN`: every type but `JSON`, `Array(T)`, `Struct`, and `Map`; `[NOT] IN`: every type, also `JSON`, `Array(T)`, `Struct`, and `Map` |\n",
		"| `\\|\\|` | `STRING`, `BYTES` | Concatenates two values |\n",
		"| `doc->'k'` | `Nullable(JSON)` | Means the same as `json_query(doc, '$.k')` |\n",
		// The levels of the precedence.
		"| `arr[i]`, `m[k]`, `.field`, `->`, `->>` | Left |\n| Unary `-` | Right |\n| `*`, `/`, `%` | Left |\n",
		"| `=`, `!=` (`<>`), `<`, `<=`, `>`, `>=` | Does not associate |\n",
	} {
		if !strings.Contains(doc, row) {
			t.Errorf("%s has no row that contains %q", expressionsDoc, row)
		}
	}
}

// A level that the list moves changes the precedence that the Go code gives
// to each level.
func TestGeneratesThePrecedenceOfTheLevels(t *testing.T) {
	t.Parallel()
	dir := sourceTree(t)
	replace(t, dir, operatorsPath, "levels {\n  name: \"or\"\n  associativity: ASSOCIATIVITY_LEFT\n}\n", "")
	replace(t, dir, operatorsPath, "levels {\n  name: \"postfix\"", "levels {\n  name: \"or\"\n  associativity: ASSOCIATIVITY_LEFT\n}\nlevels {\n  name: \"postfix\"")
	want, err := listOutputsOf(t, dir)
	if err != nil {
		t.Fatalf("defgen refused the sources: %v", err)
	}
	src := string(want["internal/gen/defs/operators/zz_generated.go"])
	for _, line := range []string{
		"func Levels() []Level {\n\treturn []Level{LevelOr, LevelPostfix,",
		"{name: \"or\", associativity: AssociativityLeft, operators: []Operator{Or}},\n",
		"{name: \"modulo\", syntax: []string{\"%\"}, fixity: FixityInfix, level: LevelMultiplicative, operands: []sqltypes.Arg{sqltypes.ArgOf(sqltypes.Int64), sqltypes.ArgOf(sqltypes.Uint64)}},\n",
	} {
		if !strings.Contains(src, line) {
			t.Errorf("the generated Go code does not contain %q", line)
		}
	}
	if row := "| `OR` | Left |\n| `arr[i]`,"; !strings.Contains(string(want[expressionsDoc]), row) {
		t.Errorf("%s has no rows that contain %q", expressionsDoc, row)
	}
}

func TestRejectsABrokenListOfOperators(t *testing.T) {
	t.Parallel()
	wantRefusals(t, []refusal{
		{
			name: "a name in upper case",
			edit: edit(operatorsPath, `name: "add"`, `name: "Add"`),
			want: `defs/operators.txtpb: operator 1: the name "Add" must be lower case letters and digits`,
		},
		{
			name: "a name that is not unique",
			edit: edit(operatorsPath, `name: "subtract"`, `name: "add"`),
			want: `defs/operators.txtpb: operator 2: the name "add" is not unique`,
		},
		{
			name: "an operator with no syntax",
			edit: edit(operatorsPath, "  syntax: \"+\"\n", ""),
			want: "defs/operators.txtpb: operator 1: add has no syntax",
		},
		{
			name: "a syntax that is not unique",
			edit: edit(operatorsPath, `syntax: "<>"`, `syntax: "!="`),
			want: `defs/operators.txtpb: operator 8: the syntax "!=" of not_equal must not be empty, must have no "` + "`" + `", and must be unique`,
		},
		{
			name: "an operator with no fixity",
			edit: edit(operatorsPath, "  fixity: FIXITY_INFIX\n", ""),
			want: "defs/operators.txtpb: operator 1: add has no fixity",
		},
		{
			name: "a level that is not in the list",
			edit: edit(operatorsPath, `level: "additive"`, `level: "sum"`),
			want: `defs/operators.txtpb: operator 1: the level "sum" of add is not a level of the list`,
		},
		{
			name: "an operator with no group",
			edit: edit(operatorsPath, "  group: OPERATOR_GROUP_ARITHMETIC\n", ""),
			want: "defs/operators.txtpb: operator 1: add has no group",
		},
		{
			name: "a usage with a backtick",
			edit: edit(operatorsPath, `usage: "doc->'k'"`, "usage: \"`doc->'k'`\""),
			want: "the usage \"`doc->'k'`\" of json_get has \"`\"",
		},
		{
			name: "a description with a link",
			edit: edit(operatorsPath, "Three-valued logic", "[Three-valued logic](a.md)"),
			want: "defs/operators.txtpb: operator 17: a text of and has a Markdown link",
		},
		{
			name: "an operand of a type that is not in the list",
			edit: edit(operatorsPath, `operands { type: "INT64" }`, `operands { type: "INTEGER" }`),
			want: `modulo: operand type 1: the type "INTEGER" is not a type of the list defs/sqltypes.txtpb`,
		},
		{
			name: "a result of a type that has arguments",
			edit: edit(operatorsPath, `result { type: "JSON" nullable: true }`, `result { type: "Map" }`),
			want: "json_get: the result: the result is the type Map, which SQL cannot write without arguments",
		},
		{
			name: "a group with no operator",
			edit: edit(operatorsSchemaFile, "  OPERATOR_GROUP_ACCESS = 10;\n", "  OPERATOR_GROUP_ACCESS = 10;\n  // Bits\n  OPERATOR_GROUP_BITS = 11;\n"),
			want: "defs/operators.txtpb: the group OPERATOR_GROUP_BITS has no operator",
		},
		{
			name: "an operator of the table of the operators with no operand type",
			edit: edit(operatorsPath, "  group: OPERATOR_GROUP_EQUALITY\n  operands { rule: ARG_RULE_EQUALITY }\n", "  group: OPERATOR_GROUP_EQUALITY\n"),
			want: "defs/operators.txtpb: the operator equal has no operand type, but the table of its group shows them",
		},
		{
			name: "an operator of the table of strings with no operand type",
			edit: edit(operatorsPath, "  operands { type: \"STRING\" }\n  operands { type: \"BYTES\" }\n", ""),
			want: "defs/operators.txtpb: the operator concat has no operand type, but the table of its group shows them",
		},
		{
			name: "an operator of the table of JSON with no usage",
			edit: edit(operatorsPath, "  usage: \"doc->'k'\"\n", ""),
			want: "defs/operators.txtpb: the operator json_get has no usage or no result, but the table of its group shows them",
		},
		{
			name: "a level with no operator",
			edit: edit(operatorsPath, "\nlevels {", "\nlevels {\n  name: \"exponent\"\n  associativity: ASSOCIATIVITY_RIGHT\n}\nlevels {"),
			want: "defs/operators.txtpb: the level exponent has no operator",
		},
		{
			name: "a level whose name is not unique",
			edit: edit(operatorsPath, "  name: \"unary\"\n  associativity", "  name: \"postfix\"\n  associativity"),
			want: `defs/operators.txtpb: level 2: the name "postfix" is not unique`,
		},
		{
			name: "a level with a name in upper case",
			edit: edit(operatorsPath, "  name: \"or\"\n  associativity", "  name: \"OR\"\n  associativity"),
			want: `defs/operators.txtpb: level 11: the name "OR" must be lower case letters and digits`,
		},
		{
			name: "a level with no associativity",
			edit: edit(operatorsPath, "  name: \"postfix\"\n  associativity: ASSOCIATIVITY_LEFT\n", "  name: \"postfix\"\n"),
			want: "defs/operators.txtpb: level 1: postfix has no associativity",
		},
		{
			name: "a name that gives an identifier of the Go code",
			edit: edit(operatorsPath, `name: "add"`, `name: "levels"`),
			want: "defs/operators.txtpb: the operator levels gives the Go identifier Levels, which the Go code of the list also gives",
		},
		{
			name: "a name that gives the identifier of a level",
			edit: edit(operatorsPath, `name: "add"`, `name: "level_or"`),
			want: "defs/operators.txtpb: the level or gives the Go identifier LevelOr, which the operator level_or also gives",
		},
		{
			name: "a retired name",
			edit: edit(operatorsPath, "\noperators {", "\nretired: \"add\"\noperators {"),
			want: `defs/operators.txtpb: item 1 of operators: the name "add" is retired`,
		},
		{
			name: "operands of another message",
			edit: edit(operatorsSchemaFile, "  repeated ArgType operands = 6;", "  repeated Level operands = 6;"),
			want: "defs/operators.txtpb: the field osmia.defs.v1.Operator.operands must be a osmia.defs.v1.ArgType",
		},
		{
			name: "a level with another field",
			edit: edit(operatorsSchemaFile, "  Associativity associativity = 2;\n", "  Associativity associativity = 2;\n  string note = 3;\n"),
			want: "defs/operators.txtpb: the message osmia.defs.v1.Level must have exactly these fields, in this order",
		},
		{
			name: "a range that names no table",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, expressionsDoc, "defgen begin: defs/operators.txtpb#precedence", "defgen begin: defs/operators.txtpb#levels")
				replace(t, dir, expressionsDoc, "defgen end: defs/operators.txtpb#precedence", "defgen end: defs/operators.txtpb#levels")
			},
			want: "the source defs/operators.txtpb#levels must name a table of the list after \"#\", one of operators, string, json, precedence",
		},
	})
}
