package main

import (
	"strings"
	"testing"
)

const (
	statementsPath = "defs/statements.txtpb"
	sqlDoc         = "docs/design/sql.ja.md"
)

func TestRendersTheStatements(t *testing.T) {
	t.Parallel()
	doc := readFile(t, "../../"+sqlDoc)
	for _, row := range []string{
		// A class lists its statements, in the order of the list.
		"| Query | `SELECT`, `EXPLAIN` | ○ |\n| Table DML | `INSERT`, `UPDATE`, `DELETE`, `TRUNCATE TABLE` | ○ |\n",
		"| Transaction control | `BEGIN`, `COMMIT`, `ROLLBACK` | × |\n",
		// A class has a cell for each RPC, and one for the tenant ID.
		"| Query | ○ | ○ | × | ○ |\n",
		"| DDL | × | ○ | × | × |\n",
		"| Operational control | × | × | ○ | × |\n",
		// The statements with the same count and rows share a row.
		"| `SELECT`, `EXPLAIN` | The number of the rows that it returns | The rows of the result |\n",
		"| `CANCEL` | The number of the events that it canceled (0 or 1) | None |\n",
		"| `CREATE TOKEN` | None (returns `0`) | One row with the column `token` (`STRING`) |\n",
		// The statements that return neither a count nor rows are the last
		// row.
		"| `TRUNCATE TABLE`, `ACK`, `NAK`, `TERM`, `SEEK CONSUMER`,",
		"`BEGIN`, `COMMIT`, `ROLLBACK` | None (returns `0`) | None |\n<!-- defgen end: defs/statements.txtpb#results -->\n",
	} {
		if !strings.Contains(doc, row) {
			t.Errorf("%s has no row that contains %q", sqlDoc, row)
		}
	}
}

// A statement that the list adds gives a method of the interface of the
// handlers, and rows of the tables.
func TestGeneratesAHandlerForEachStatement(t *testing.T) {
	t.Parallel()
	dir := sourceTree(t)
	replace(t, dir, statementsPath, "statements {\n  name: \"BEGIN\"", "statements {\n  name: \"KILL SESSION\"\n  class: \"control\"\n  result {}\n}\nstatements {\n  name: \"BEGIN\"")
	want, err := listOutputsOf(t, dir)
	if err != nil {
		t.Fatalf("defgen refused the sources: %v", err)
	}
	src := string(want["internal/gen/defs/statements/zz_generated.go"])
	for _, line := range []string{
		"\t// KillSession returns what handles KILL SESSION.\n\tKillSession(k Kind) H\n",
		"\tt.h[47] = impl.KillSession(KillSession)\n\tt.h[48] = impl.Begin(Begin)\n",
		"= Kind{47} // KILL SESSION\n",
		"\t{name: \"KILL SESSION\", class: Class{6}, hasCount: false},\n",
		"\t{name: \"INSERT\", class: Class{2}, hasCount: true},\n",
		"\t{title: \"Query\", rpcs: []Rpc{RpcQuery, RpcTransaction}, tenantID: true, explain: true},",
		"\t{title: \"Transaction control\", rpcs: []Rpc{}, tenantID: false, explain: false},",
	} {
		if !strings.Contains(src, line) {
			t.Errorf("the generated Go code does not contain %q", line)
		}
	}
	doc := string(want[sqlDoc])
	for _, row := range []string{
		"`KILL QUERY`, `ALTER CLUSTER`, `KILL SESSION` | × |\n",
		"`ALTER CLUSTER`, `KILL SESSION`, `BEGIN`, `COMMIT`, `ROLLBACK` | None (returns `0`) | None |\n",
	} {
		if !strings.Contains(doc, row) {
			t.Errorf("%s has no row that contains %q", sqlDoc, row)
		}
	}
}

func TestRejectsABrokenListOfStatements(t *testing.T) {
	t.Parallel()
	wantRefusals(t, []refusal{
		{
			name: "a class whose name is in upper case",
			edit: edit(statementsPath, `name: "ddl"`, `name: "Ddl"`),
			want: `defs/statements.txtpb: class 4: the name "Ddl" must be lower case letters and digits`,
		},
		{
			name: "a class whose name is not unique",
			edit: edit(statementsPath, `name: "auth"`, `name: "ddl"`),
			want: `defs/statements.txtpb: class 5: the name "ddl" is not unique`,
		},
		{
			name: "a class with no title",
			edit: edit(statementsPath, "  title: \"DDL\"\n", ""),
			want: "defs/statements.txtpb: class 4: ddl has no title",
		},
		{
			name: "a title with a link",
			edit: edit(statementsPath, `title: "DDL"`, `title: "[DDL](a.md)"`),
			want: "defs/statements.txtpb: class 4: a text of ddl has a Markdown link",
		},
		{
			name: "an RPC with the zero value",
			edit: edit(statementsPath, "  rpcs: RPC_CONTROL\n", "  rpcs: RPC_UNSPECIFIED\n"),
			want: "defs/statements.txtpb: class 6: control: RPC 1 is not set, or has the zero value of the enum osmia.defs.v1.Rpc",
		},
		{
			name: "an RPC that is not unique",
			edit: edit(statementsPath, "  rpcs: RPC_CONTROL\n", "  rpcs: RPC_CONTROL\n  rpcs: RPC_CONTROL\n"),
			want: "defs/statements.txtpb: class 6: control: the RPC RPC_CONTROL is not unique",
		},
		{
			name: "a class with no statement",
			edit: edit(statementsPath, "classes {\n  name: \"tx_control\"", "classes {\n  name: \"other\"\n  title: \"Other\"\n}\nclasses {\n  name: \"tx_control\""),
			want: "defs/statements.txtpb: the class other has no statement",
		},
		{
			name: "a statement whose name is in lower case",
			edit: edit(statementsPath, `name: "PAUSE JOB"`, `name: "pause job"`),
			want: `defs/statements.txtpb: statement 40: the name "pause job" must be keywords in upper case`,
		},
		{
			name: "a statement whose name has two spaces",
			edit: edit(statementsPath, `name: "PAUSE JOB"`, `name: "PAUSE  JOB"`),
			want: `defs/statements.txtpb: statement 40: the name "PAUSE  JOB" must be keywords in upper case`,
		},
		{
			name: "a statement whose name is not unique",
			edit: edit(statementsPath, `name: "RESUME JOB"`, `name: "PAUSE JOB"`),
			want: `defs/statements.txtpb: statement 41: the name "PAUSE JOB" is not unique`,
		},
		{
			name: "a statement of a class that is not in the list",
			edit: edit(statementsPath, "  name: \"PAUSE JOB\"\n  class: \"control\"", "  name: \"PAUSE JOB\"\n  class: \"jobs\""),
			want: `defs/statements.txtpb: statement 40: PAUSE JOB has the class "jobs", which is not a class of the list`,
		},
		{
			name: "a statement with no result",
			edit: edit(statementsPath, "  name: \"PAUSE JOB\"\n  class: \"control\"\n  result {}\n", "  name: \"PAUSE JOB\"\n  class: \"control\"\n"),
			want: `defs/statements.txtpb: statement 40: PAUSE JOB has no result; give what it returns, or "result {}"`,
		},
		{
			name: "a count with a link",
			edit: edit(statementsPath, `count: "The number of the rows that it removed"`, `count: "The [rows](a.md) that it removed"`),
			want: "defs/statements.txtpb: statement 5: a text of DELETE has a Markdown link",
		},
		{
			name: "a statement that gives an identifier of the Go code",
			edit: edit(statementsPath, `name: "PAUSE JOB"`, `name: "TABLE"`),
			want: "defs/statements.txtpb: the statement TABLE gives the Go identifier Table, which the Go code of the list also gives",
		},
		{
			name: "two statements that give one Go identifier",
			edit: edit(statementsPath, `name: "PAUSE JOB"`, `name: "DELETE FROM DEAD LETTERS"`),
			want: "defs/statements.txtpb: the statement DELETE FROM DEAD LETTERS gives the Go identifier DeleteFromDeadLetters, which the statement DELETE FROM dead_letters() also gives",
		},
		{
			name: "a table that the list does not have",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, sqlDoc, "<!-- defgen begin: defs/statements.txtpb#rpcs -->", "<!-- defgen begin: defs/statements.txtpb#sending -->")
				replace(t, dir, sqlDoc, "<!-- defgen end: defs/statements.txtpb#rpcs -->", "<!-- defgen end: defs/statements.txtpb#sending -->")
			},
			want: "the source defs/statements.txtpb#sending must name a table of the list after \"#\", one of classes, rpcs, results",
		},
	})
}
