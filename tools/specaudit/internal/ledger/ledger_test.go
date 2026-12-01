package ledger

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/tools/specaudit/internal/mdoc"
)

func fixture(t *testing.T, files map[string]string) string {
	t.Helper()
	root := t.TempDir()
	for name, content := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestItems(t *testing.T) {
	src := "# Doc\n\n" +
		"A paragraph\non two lines.\n\n" +
		"## Rules\n\n" +
		"* An item.\n  * A nested item.\n\n" +
		"| Name | Rule |\n| --- | --- |\n| `a` | first |\n| `b` | second |\n\n" +
		"```sql\nSELECT 1;\n```\n\n" +
		"<!-- defgen begin: defs/rows.txtpb -->\n" +
		"| Gen | Rule |\n| --- | --- |\n| `g` | generated |\n" +
		"<!-- defgen end: defs/rows.txtpb -->\n\n" +
		"After the range.\n"
	doc, err := mdoc.Parse("docs/design/a.ja.md", []byte(src))
	if err != nil {
		t.Fatal(err)
	}
	type want struct {
		section string
		kind    Kind
		text    string
	}
	wants := []want{
		{"Doc", Paragraph, "A paragraph on two lines."},
		{"Doc/Rules", ListItem, "An item."},
		{"Doc/Rules", ListItem, "A nested item."},
		{"Doc/Rules", TableRow, "`a` | first"},
		{"Doc/Rules", TableRow, "`b` | second"},
		{"Doc/Rules", Paragraph, "After the range."},
	}
	items := Items(doc)
	if len(items) != len(wants) {
		t.Fatalf("got %d items, want %d: %+v", len(items), len(wants), items)
	}
	for i, w := range wants {
		it := items[i]
		got := want{strings.Join(it.Section, "/"), it.Kind, it.Text}
		if got != w {
			t.Errorf("item %d = %+v, want %+v", i, got, w)
		}
		if it.File != "docs/design/a.ja.md" || it.Hash != Hash(it.Text) || len(it.Hash) != 12 || it.Mark != nil {
			t.Errorf("item %d = %+v", i, it)
		}
	}
}

func TestDocuments(t *testing.T) {
	root := fixture(t, map[string]string{
		"docs/README.ja.md":        "# Map\n",
		"docs/README.md":           "# Map\n",
		"docs/roadmap.ja.md":       "# Plan\n",
		"docs/guarantees.ja.md":    "# G\n",
		"docs/design/b.ja.md":      "# B\n",
		"docs/design/a.ja.md":      "# A\n",
		"docs/design/notes.md":     "# Notes\n",
		"docs/design/deep/c.ja.md": "# C\n",
	})
	got, err := Documents(root)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"docs/design/a.ja.md", "docs/design/b.ja.md", "docs/guarantees.ja.md"}
	if !slices.Equal(got, want) {
		t.Errorf("Documents = %q, want %q", got, want)
	}
}

func mustTestID(t *testing.T, s string) TestID {
	t.Helper()
	id, err := ParseTestID(s)
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func item(file, section, text string, mark Mark) Item {
	return Item{File: file, Section: strings.Split(section, "/"), Kind: Paragraph, Hash: Hash(text), Text: text, Mark: mark}
}

func TestEncodeDecode(t *testing.T) {
	test, err := NewTestMark([]TestID{mustTestID(t, "github.com/osmiadb/osmia/test/conformance.TestServerInfo")})
	if err != nil {
		t.Fatal(err)
	}
	inv, _ := NewInvariantMark("TX-1")
	later, _ := NewLaterMark(3)
	nar, _ := NewNotARuleMark("example")
	label, err := NewNotARuleMark("label")
	if err != nil {
		t.Fatal(err)
	}
	nonGuarantee, err := NewNotARuleMark("non_guarantee")
	if err != nil {
		t.Fatal(err)
	}
	items := []Item{
		item("docs/a.ja.md", "A", "no mark", nil),
		item("docs/a.ja.md", "A/B", "a 'quoted' \"text\" with \\ and 日本語", test),
		item("docs/a.ja.md", "A/B", "invariant", inv),
		item("docs/a.ja.md", "A/B", "later", later),
		item("docs/a.ja.md", "A/B", "not a rule", nar),
		item("docs/a.ja.md", "A/B", "a label", label),
		item("docs/a.ja.md", "A/B", "a non-guarantee", nonGuarantee),
	}
	data, err := Encode(items)
	if err != nil {
		t.Fatal(err)
	}
	for _, line := range []string{
		"test = ['github.com/osmiadb/osmia/test/conformance.TestServerInfo']",
		"invariant = 'TX-1'",
		"later = 3",
		"not_a_rule = 'example'",
		"not_a_rule = 'label'",
		"not_a_rule = 'non_guarantee'",
	} {
		if !strings.Contains(string(data), line+"\n") {
			t.Errorf("encoded ledger has no line %q:\n%s", line, data)
		}
	}
	back, err := Decode(data)
	if err != nil {
		t.Fatal(err)
	}
	again, err := Encode(back)
	if err != nil {
		t.Fatal(err)
	}
	if string(again) != string(data) {
		t.Errorf("decoding and encoding changed the ledger:\n%s\n---\n%s", data, again)
	}
	if m, ok := back[1].Mark.(TestMark); !ok || m.IDs()[0].Package() != "github.com/osmiadb/osmia/test/conformance" || m.IDs()[0].Name() != "TestServerInfo" {
		t.Errorf("test mark = %#v", back[1].Mark)
	}
	if back[1].Text != items[1].Text {
		t.Errorf("text = %q", back[1].Text)
	}
}

func TestDecodeRejectsWrongMarks(t *testing.T) {
	const base = "[[item]]\nfile = 'docs/a.ja.md'\nsection = ['A']\nkind = 'paragraph'\nhash = 'abc'\ntext = 'x'\n"
	cases := map[string]string{
		"later = 1\ninvariant = 'TX-1'\n":      "the item has 2 marks, and an item may have only one",
		"later = '3'\n":                        "line 7, column 9: key item.later: toml: cannot decode TOML string",
		"later = 0\n":                          "later milestone 0 is less than 1",
		"test = []\n":                          "a test mark needs at least one test ID",
		"test = ['TestX']\n":                   `test ID "TestX" is not an import path, a dot, and a test name`,
		"test = ['example.com/p.Helper']\n":    `names "Helper", which is not the name of a top-level test function`,
		"test = ['example.com/p.TestA/sub']\n": `which is not the name of a top-level test function`,
		"test = ['example.com/p.TestA', 'example.com/p.TestA']\n": "the test mark has test ID example.com/p.TestA more than once",
		"test = 'example.com/p.TestA'\n":                          "line 7, column 8: key item.test: toml: cannot decode TOML string",
		"invariant = 'tx-1'\n":                                    `invariant number "tx-1" is not two capital letters, a hyphen, and a number`,
		"not_a_rule = 'opinion'\n":                                `not_a_rule "opinion" is not one of "reason", "example", "pointer", "label", "reference", "non_guarantee"`,
		"owner = 'me'\n":                                          "line 7, column 1: unknown key item.owner",
	}
	for extra, want := range cases {
		_, err := Decode([]byte(base + extra))
		if err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("Decode with %q: error = %v, want it to contain %q", extra, err, want)
		}
	}
	if _, err := Decode([]byte(strings.Replace(base, "'paragraph'", "'heading'", 1))); err == nil || !strings.Contains(err.Error(), `kind "heading" is not one of`) {
		t.Errorf("unknown kind: error = %v", err)
	}
	if _, err := Decode([]byte(strings.Replace(base, "text = 'x'\n", "", 1))); err == nil || !strings.Contains(err.Error(), "the item needs file, hash, and text") {
		t.Errorf("missing text: error = %v", err)
	}
	if _, err := Decode([]byte("[[item]\n")); err == nil {
		t.Error("a broken file decoded")
	}
}

func TestCarry(t *testing.T) {
	later, _ := NewLaterMark(2)
	nar, _ := NewNotARuleMark("reason")
	inv, _ := NewInvariantMark("TX-2")
	old := []Item{
		item("docs/a.ja.md", "A", "kept", later),
		item("docs/a.ja.md", "A", "changed", nar),
		item("docs/a.ja.md", "A", "moved", inv),
		item("docs/a.ja.md", "A", "twice", later),
		item("docs/a.ja.md", "A", "twice", nar),
		item("docs/a.ja.md", "A", "unmarked", nil),
	}
	fresh := []Item{
		item("docs/a.ja.md", "A", "twice", nil),
		item("docs/a.ja.md", "A", "kept", nil),
		item("docs/a.ja.md", "A", "changed!", nil),
		item("docs/a.ja.md", "B", "moved", nil),
		item("docs/a.ja.md", "A", "twice", nil),
		item("docs/a.ja.md", "A", "new", nil),
	}
	merged, dropped := Carry(fresh, old)
	var marks []string
	for _, it := range merged {
		if it.Mark == nil {
			marks = append(marks, it.Text+":-")
		} else {
			marks = append(marks, it.Text+":"+it.Mark.String())
		}
	}
	want := []string{"twice:later = 2", "kept:later = 2", "changed!:-", "moved:-", "twice:not_a_rule = reason", "new:-"}
	if !slices.Equal(marks, want) {
		t.Errorf("merged = %q, want %q", marks, want)
	}
	var lost []string
	for _, it := range dropped {
		lost = append(lost, it.Text)
	}
	if !slices.Equal(lost, []string{"changed", "moved"}) {
		t.Errorf("dropped = %q", lost)
	}
}

func TestReadTestResults(t *testing.T) {
	out := `{"Action":"start","Package":"example.com/p"}
{"Action":"run","Package":"example.com/p","Test":"TestPass"}
{"Action":"pass","Package":"example.com/p","Test":"TestPass","Elapsed":0}
{"Action":"fail","Package":"example.com/p","Test":"TestFail","Elapsed":0}
{"Action":"skip","Package":"example.com/p","Test":"TestSkip","Elapsed":0}
{"Action":"pass","Package":"example.com/p","Test":"TestPass/sub","Elapsed":0}

{"Action":"pass","Package":"example.com/p","Elapsed":0}
`
	res, err := ReadTestResults(strings.NewReader(out))
	if err != nil {
		t.Fatal(err)
	}
	j := Judgement{Milestone: 1, Results: res}
	cases := map[string]string{
		"example.com/p.TestPass":  "",
		"example.com/p.TestFail":  "names test example.com/p.TestFail, which failed",
		"example.com/p.TestSkip":  "names test example.com/p.TestSkip, which was skipped",
		"example.com/p.TestOther": "names test example.com/p.TestOther, which did not run",
		"example.com/q.TestPass":  "names test example.com/q.TestPass, which did not run",
	}
	for id, want := range cases {
		if got := j.testProblem(mustTestID(t, id)); got != want {
			t.Errorf("testProblem(%s) = %q, want %q", id, got, want)
		}
	}
	if _, err := ReadTestResults(strings.NewReader("ok  \texample.com/p\t0.1s\n")); err == nil || !strings.Contains(err.Error(), "line 1 is not a test event of go test -json") {
		t.Errorf("plain go test output: error = %v", err)
	}
}

func TestJudgeMilestoneZero(t *testing.T) {
	later, _ := NewLaterMark(1)
	items := []Item{item("docs/a.ja.md", "A", "no mark", nil), item("docs/a.ja.md", "A", "marked", later)}
	if p := (Judgement{Milestone: 0}).Judge(items); len(p) != 0 {
		t.Errorf("milestone 0 judged a mark: %+v", p)
	}
}

func TestJudgeLaterMilestone(t *testing.T) {
	scope := Scope{include: []sectionRef{{file: "docs/a.ja.md", path: []string{"A", "In"}}}}
	pass := mustTestID(t, "example.com/p.TestPass")
	fail := mustTestID(t, "example.com/p.TestFail")
	res, err := ReadTestResults(strings.NewReader(`{"Action":"pass","Package":"example.com/p","Test":"TestPass"}
{"Action":"fail","Package":"example.com/p","Test":"TestFail"}
`))
	if err != nil {
		t.Fatal(err)
	}
	mark := func(m Mark, err error) Mark {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return m
	}
	passing := mark(NewTestMark([]TestID{pass}))
	failing := mark(NewTestMark([]TestID{pass, fail}))
	good := []Item{
		item("docs/a.ja.md", "A/In", "tested", passing),
		item("docs/a.ja.md", "A/In/Deeper", "later", mark(NewLaterMark(3))),
		item("docs/a.ja.md", "A/In", "invariant", mark(NewInvariantMark("TX-1"))),
		item("docs/a.ja.md", "A/In", "not a rule", mark(NewNotARuleMark("pointer"))),
		item("docs/a.ja.md", "A/Out", "out of scope", nil),
		item("docs/b.ja.md", "A/In", "other file", nil),
	}
	j := Judgement{Milestone: 2, Scope: scope, Results: res, Invariants: map[string]bool{"TX-1": true}}
	if p := j.Judge(good); len(p) != 0 {
		t.Errorf("a complete ledger has problems: %+v", p)
	}
	bad := []Item{
		item("docs/a.ja.md", "A/In", "unmarked", nil),
		item("docs/a.ja.md", "A/In", "later now", mark(NewLaterMark(2))),
		item("docs/a.ja.md", "A/Out", "later before", mark(NewLaterMark(1))),
		item("docs/a.ja.md", "A/In", "failing", failing),
		item("docs/a.ja.md", "A/In", "unknown invariant", mark(NewInvariantMark("TX-99"))),
	}
	var got []string
	for _, p := range j.Judge(bad) {
		got = append(got, p.Item.Text+": "+p.Message)
	}
	want := []string{
		"unmarked: is in the scope of milestone 2 and has no mark",
		"later now: is marked for milestone 2, which is not after milestone 2",
		"later before: is marked for milestone 1, which is not after milestone 2",
		"failing: names test example.com/p.TestFail, which failed",
		"unknown invariant: is marked with invariant TX-99, which the documents do not define",
	}
	if !slices.Equal(got, want) {
		t.Errorf("problems = %q, want %q", got, want)
	}
	noResults := Judgement{Milestone: 2, Scope: scope}.Judge(good[:1])
	if len(noResults) != 1 || noResults[0].Message != "names test example.com/p.TestPass, and no test result was given" {
		t.Errorf("problems without results = %+v", noResults)
	}
}

const plan = "# Plan\n\n" +
	"## Milestones\n\n" +
	"### Milestone 1：First\n\n" +
	"**作るもの**\n\n" +
	"* A section ([In](design/a.ja.md#in)), and the [tool](#tools) of the plan.\n" +
	"  * A whole file ([B](design/b.ja.md)) and [the rules](../AGENTS.md).\n" +
	"* The [architecture](design/c.ja.md).\n\n" +
	"**完了の条件**\n\n" +
	"* Not in the scope: [Out](design/a.ja.md#out).\n\n" +
	"### Milestone 10：Tenth\n\n" +
	"**作るもの**\n\n" +
	"* [Out](design/a.ja.md#out).\n\n" +
	"### Milestone 11：Eleventh\n\n" +
	"**完了の条件**\n\n" +
	"* Nothing to build.\n\n" +
	"### Milestone 12：Broken\n\n" +
	"**作るもの**\n\n" +
	"* [Gone](design/a.ja.md#gone).\n\n" +
	"## Tools\n"

func scopeFixture(t *testing.T) string {
	return fixture(t, map[string]string{
		"docs/roadmap.ja.md":  plan,
		"docs/design/a.ja.md": "# A\n\n## In\n\nIn.\n\n### Deeper\n\nDeeper.\n\n## Out\n\nOut.\n",
		"docs/design/b.ja.md": "# B\n\nB.\n",
		"docs/design/c.ja.md": "# C\n\nC.\n\n## Rule\n\n位置づけ：規範\n\nRule.\n\n## Reference\n\n位置づけ：参考\n\nReference.\n",
	})
}

func TestMilestoneScope(t *testing.T) {
	root := scopeFixture(t)
	items, err := Build(root)
	if err != nil {
		t.Fatal(err)
	}
	inScope := func(n int) []string {
		t.Helper()
		s, err := MilestoneScope(root, n)
		if err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, it := range items {
			if s.Contains(it) {
				out = append(out, it.Text)
			}
		}
		return out
	}
	if got, want := inScope(1), []string{"In.", "Deeper.", "B.", "C.", "位置づけ：規範", "Rule."}; !slices.Equal(got, want) {
		t.Errorf("scope of milestone 1 = %q, want %q", got, want)
	}
	if got, want := inScope(10), []string{"Out."}; !slices.Equal(got, want) {
		t.Errorf("scope of milestone 10 = %q, want %q", got, want)
	}
	if got := inScope(11); len(got) != 0 {
		t.Errorf("scope of milestone 11 = %q, want nothing", got)
	}
	if _, err := MilestoneScope(root, 12); err == nil || !strings.Contains(err.Error(), `milestone 12 links to "design/a.ja.md#gone", and docs/design/a.ja.md has no heading with the anchor "gone"`) {
		t.Errorf("broken link: error = %v", err)
	}
	if _, err := MilestoneScope(root, 2); err == nil || !strings.Contains(err.Error(), `docs/roadmap.ja.md has no heading that starts with "Milestone 2："`) {
		t.Errorf("missing milestone: error = %v", err)
	}
	if _, err := MilestoneScope(t.TempDir(), 1); err == nil {
		t.Error("a root without a plan has a scope")
	}
}

func TestBuildFailsOnBrokenDocument(t *testing.T) {
	root := fixture(t, map[string]string{"docs/design/a.ja.md": "# A\n\n<!-- defgen begin: defs/a.txtpb -->\n\nText.\n"})
	if _, err := Build(root); err == nil || !strings.Contains(err.Error(), "docs/design/a.ja.md:3: generated range of defs/a.txtpb has no end marker") {
		t.Errorf("error = %v", err)
	}
}
