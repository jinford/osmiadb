package main

import (
	"fmt"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
)

// listsTOML returns a scope file with an item for each kind of statement that
// the parser knows. A kind in milestones has that milestone; the others have
// none.
func listsTOML(milestones map[string]int) string {
	var b strings.Builder
	for _, k := range syntax.AllKinds() {
		fmt.Fprintf(&b, "[[item]]\nkind = 'statement'\nname = '%s'\n", k)
		if m, ok := milestones[k.String()]; ok {
			fmt.Fprintf(&b, "milestone = %d\n", m)
		}
		b.WriteString("\n")
	}
	b.WriteString("[[item]]\nkind = 'reason'\nname = 'TX_CONFLICT'\nmilestone = 3\n")
	return b.String()
}

// milestone3 gives milestones to the kinds of statements that the parser
// parses in full, and to TRUNCATE TABLE, which it does not.
var milestone3 = map[string]int{
	"SELECT":         3,
	"INSERT":         3,
	"UPDATE":         3,
	"DELETE":         3,
	"CREATE TABLE":   3,
	"DROP TABLE":     3,
	"EXPLAIN":        8,
	"TRUNCATE TABLE": 4,
}

func TestSQLExamplesThatParse(t *testing.T) {
	root := writeTree(t, map[string]string{
		listsPath: listsTOML(milestone3),
		"docs/a.md": "# A\n\n" + "```sql\n" + `-- one of each statement; a ';' in a comment does not split
CREATE TABLE invoices (
  id     INT64,
  status STRING DEFAULT 'a;b',
  PRIMARY KEY (id)
);
INSERT INTO invoices (id, status) VALUES (1, '{"x": ";"}');
UPDATE invoices SET status = 'PAID' WHERE id = 7;
SELECT * FROM invoices WHERE id <> 0 AND id < ? ORDER BY id;
WITH t AS (SELECT id FROM invoices) SELECT id FROM t;
DELETE FROM invoices WHERE id = 1 /* a ';' here */;
DROP TABLE invoices
` + "```\n\n" + "```sql\n" + `-- The syntax of a statement is not an example.
SELECT <列> FROM <テーブル> [WHERE <条件>];
DROP { SCHEMA | TABLE } x;
UPDATE x SET a = '<value with spaces>' WHERE;
-- A part left out with "..." is not checked.
CREATE TABLE t ( ... );
-- A fragment that begins with no statement is not checked.
balance INT64 AS (balance * 100) STORED,
` + "```\n\n" + "```sql\n" + `-- Statements of later milestones are not checked.
TRUNCATE TABLE invoices;
EXPLAIN SELECT FROM;
EMIT INTO s TYPE 'a' PAYLOAD ?;
` + "```\n\n" + "```go\nSELECT FROM;\n```\n",
	})
	code, stdout, stderr := runDoccheck("-sql", "-milestone", "3", root)
	if code != 0 || stdout != "" || stderr != "" {
		t.Errorf("doccheck = %d, stdout %q, stderr %q; want 0 and no output", code, stdout, stderr)
	}
}

func TestSQLExampleThatDoesNotParse(t *testing.T) {
	root := writeTree(t, map[string]string{
		listsPath: listsTOML(milestone3),
		"README.md": "# README\n\n" + "```sql\n" + `SELECT id
FROM invoices
WHERE AND id = 1;
` + "```\n",
	})
	code, stdout, stderr := runDoccheck("-sql", "-milestone", "3", root)
	want := "README.md:6: the SELECT example does not parse: "
	if code != exitBroken || !strings.HasPrefix(stdout, want) || strings.Count(stdout, "\n") != 1 || stderr != "doccheck: SQL examples that fail: 1\n" {
		t.Errorf("doccheck = %d, stdout %q, stderr %q; want %d and one line that begins with %q", code, stdout, stderr, exitBroken, want)
	}
}

func TestSQLExamplesFailAtTheirLines(t *testing.T) {
	root := writeTree(t, map[string]string{
		listsPath: listsTOML(milestone3),
		"docs/a.md": "# A\n\n" +
			"* item\n\n" +
			"  ```sql\n" +
			"  SELECT 1;\n" +
			"  -- a comment\n" +
			"  INSERT INTO t VALUES;\n" +
			"  ```\n\n" +
			"> ```sql\n" +
			"> CREATE TABLE t (a INT64,\n" +
			">   b);\n" +
			"> SELECT '{' FROM;\n" +
			"> ```\n",
	})
	code, stdout, _ := runDoccheck("-sql", "-milestone", "3", root)
	var got []string
	for _, l := range strings.Split(strings.TrimSuffix(stdout, "\n"), "\n") {
		file, rest, _ := strings.Cut(l, ": ")
		kind, _, _ := strings.Cut(strings.TrimPrefix(rest, "the "), " example")
		got = append(got, file+" "+kind)
	}
	want := []string{"docs/a.md:8 INSERT", "docs/a.md:13 CREATE TABLE", "docs/a.md:14 SELECT"}
	if code != exitBroken || strings.Join(got, ", ") != strings.Join(want, ", ") {
		t.Errorf("doccheck = %d, stdout %q; want %d and the problems %q", code, stdout, exitBroken, want)
	}
}

func TestSQLExamplesOfALaterMilestone(t *testing.T) {
	root := writeTree(t, map[string]string{
		listsPath: listsTOML(milestone3),
		"a.md":    "```sql\nTRUNCATE TABLE invoices;\nEXPLAIN SELECT FROM;\n```\n",
	})
	truncate := "a.md:2: the parser reads only the first keywords of the TRUNCATE TABLE example"
	explain := "a.md:3: the EXPLAIN example does not parse: "
	for _, c := range []struct {
		milestone string
		want      []string
	}{
		{"3", nil},
		{"4", []string{truncate}},
		{"8", []string{truncate, explain}},
	} {
		_, stdout, _ := runDoccheck("-sql", "-milestone", c.milestone, root)
		got := strings.Split(strings.TrimSuffix(stdout, "\n"), "\n")
		if stdout == "" {
			got = nil
		}
		ok := len(got) == len(c.want)
		for i := 0; ok && i < len(got); i++ {
			ok = strings.HasPrefix(got[i], c.want[i])
		}
		if !ok {
			t.Errorf("milestone %s: stdout %q; want lines that begin with %q", c.milestone, stdout, c.want)
		}
	}
}

func TestSQLScopeWithoutAKind(t *testing.T) {
	lists := strings.Replace(listsTOML(milestone3), "name = 'DROP TABLE'", "name = 'DROP TABLES'", 1)
	root := writeTree(t, map[string]string{listsPath: lists})
	code, stdout, stderr := runDoccheck("-sql", "-milestone", "3", root)
	want := `doccheck: spec/lists.toml has no statement item "DROP TABLE", which the parser knows` + "\n"
	if code != exitError || stdout != "" || stderr != want {
		t.Errorf("doccheck = %d, stdout %q, stderr %q; want %d and %q", code, stdout, stderr, exitError, want)
	}
}

func TestSQLWithoutAScope(t *testing.T) {
	root := writeTree(t, map[string]string{"a.md": "# A\n"})
	code, stdout, stderr := runDoccheck("-sql", "-milestone", "3", root)
	if code != exitError || stdout != "" || !strings.HasPrefix(stderr, "doccheck: open ") {
		t.Errorf("doccheck = %d, stdout %q, stderr %q; want %d and an open error", code, stdout, stderr, exitError)
	}
}

func TestSQLScopeThatDoesNotParse(t *testing.T) {
	root := writeTree(t, map[string]string{listsPath: "[[item]\n"})
	code, stdout, stderr := runDoccheck("-sql", "-milestone", "3", root)
	if code != exitError || stdout != "" || !strings.HasPrefix(stderr, "doccheck: parse spec/lists.toml: ") {
		t.Errorf("doccheck = %d, stdout %q, stderr %q; want %d and a parse error", code, stdout, stderr, exitError)
	}
}

func TestSQLUsage(t *testing.T) {
	for _, args := range [][]string{
		{"-sql"},
		{"-milestone", "3"},
		{"-sql", "-milestone", "x"},
		{"-sql", "-milestone", "3", "a", "b"},
		{"-unknown"},
	} {
		code, stdout, stderr := runDoccheck(args...)
		if code != exitError || stdout != "" || stderr != "doccheck: usage: doccheck [-sql -milestone N] [root]\n" {
			t.Errorf("doccheck %q = %d, stdout %q, stderr %q; want %d and the usage", args, code, stdout, stderr, exitError)
		}
	}
}

func TestLeadingKind(t *testing.T) {
	for _, c := range []struct {
		code string
		want syntax.StatementKind
	}{
		{"  select 1", syntax.KindSelect},
		{"WITH t AS (SELECT 1) SELECT", syntax.KindSelect},
		{"(SELECT 1)", syntax.KindSelect},
		{"DELETE FROM t", syntax.KindDelete},
		{"DELETE FROM dead_letters(c)", syntax.KindDeleteDeadLetters},
		{"CREATE TOKEN ISSUER x", syntax.KindCreateTokenIssuer},
		{"CREATE TOKEN x", syntax.KindCreateToken},
		{"CREATE TABLE(", syntax.KindCreateTable},
		{"CREATE", 0},
		{"x INT64,", 0},
		{"", 0},
	} {
		if got := leadingKind(c.code); got != c.want {
			t.Errorf("leadingKind(%q) = %v, want %v", c.code, got, c.want)
		}
	}
}
