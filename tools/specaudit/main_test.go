package main

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jinford/osmiadb/tools/specaudit/internal/lists"
)

const repoRoot = "../.."

type result struct {
	code           int
	stdout, stderr string
}

func runCmd(args ...string) result {
	var out, errOut bytes.Buffer
	code := run(args, &out, &errOut)
	return result{code, out.String(), errOut.String()}
}

func writeFiles(t *testing.T, root string, files map[string]string) {
	t.Helper()
	for name, content := range files {
		p := filepath.Join(root, filepath.FromSlash(name))
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(content), 0o644); err != nil {
			t.Fatal(err)
		}
	}
}

func readFile(t *testing.T, root, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(name)))
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

const (
	docA = "# A\n\n## Rules\n\nThe first rule.\n\n* The second rule.\n\n| Name | Rule |\n| --- | --- |\n| `x` | The third rule. |\n"
	plan = "# Plan\n\n### Milestone 1：First\n\n**作るもの**\n\n* [Rules](design/a.ja.md#rules).\n\n### Milestone 2：Second\n\n**作るもの**\n\n* Nothing in the documents.\n"
)

// fixtureLists replaces the extraction of the lists for the test. The root of
// project has no table of lists, so it gives the lists that *items holds.
func fixtureLists(t *testing.T, items *[]lists.Item) {
	t.Helper()
	prev := extract
	extract = func(string) ([]lists.List, error) {
		return []lists.List{{Name: "fixture", Items: *items}}, nil
	}
	t.Cleanup(func() { extract = prev })
}

// project returns a root with one design document and a plan, and with the
// ledger and the scope file that write produces for them. The lists have the
// items of fixtureItems.
func project(t *testing.T) string {
	t.Helper()
	items := fixtureItems()
	fixtureLists(t, &items)
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"docs/design/a.ja.md": docA, "docs/roadmap.ja.md": plan})
	if r := runCmd("write", "-root", root); r.code != 0 {
		t.Fatalf("write: %+v", r)
	}
	return root
}

func fixtureItems() []lists.Item {
	return []lists.Item{
		{Kind: "reason", Name: "A", File: "docs/design/a.ja.md", Line: 1},
		{Kind: "reason", Name: "B", File: "docs/design/a.ja.md", Line: 2},
		{Kind: "reason", Name: "A", File: "docs/design/a.ja.md", Line: 3},
	}
}

// mark adds a mark line to the item whose text is text.
func mark(t *testing.T, root, text, line string) {
	t.Helper()
	ledger := readFile(t, root, "spec/ledger.toml")
	target := "text = '" + text + "'\n"
	if !strings.Contains(ledger, target) {
		t.Fatalf("the ledger has no item with text %q:\n%s", text, ledger)
	}
	writeFiles(t, root, map[string]string{"spec/ledger.toml": strings.Replace(ledger, target, line+"\n"+target, 1)})
}

func TestWriteThenCheck(t *testing.T) {
	root := project(t)
	ledger := readFile(t, root, "spec/ledger.toml")
	for _, want := range []string{
		"text = 'The first rule.'",
		"kind = 'list_item'\nhash = ",
		"text = '`x` | The third rule.'",
		"section = ['A', 'Rules']",
	} {
		if !strings.Contains(ledger, want) {
			t.Errorf("the ledger has no %q:\n%s", want, ledger)
		}
	}
	if strings.Contains(ledger, "Milestone") {
		t.Errorf("the ledger has items of the plan:\n%s", ledger)
	}
	r := runCmd("check", "-milestone", "0", "-root", root)
	if r.code != 0 || r.stdout != "spec/ledger.toml: 3 items; the marks complete milestone 0\n" {
		t.Errorf("check: %+v", r)
	}
}

func TestWriteKeepsMarkOfUnchangedText(t *testing.T) {
	root := project(t)
	mark(t, root, "The first rule.", "later = 2")
	writeFiles(t, root, map[string]string{"docs/design/a.ja.md": strings.Replace(docA, "The second rule.", "The second rule, changed.", 1)})
	r := runCmd("write", "-root", root)
	if r.code != 0 || r.stderr != "" || r.stdout != "wrote spec/ledger.toml: 3 items, 1 with a mark, 0 marks dropped\nwrote spec/lists.toml: 2 items, 0 with a milestone, 0 milestones dropped\n" {
		t.Fatalf("write: %+v", r)
	}
	if ledger := readFile(t, root, "spec/ledger.toml"); !strings.Contains(ledger, "later = 2\ntext = 'The first rule.'\n") {
		t.Errorf("the mark is gone:\n%s", ledger)
	}
}

func TestWriteDropsMarkOfChangedText(t *testing.T) {
	root := project(t)
	mark(t, root, "The first rule.", "not_a_rule = 'reason'")
	writeFiles(t, root, map[string]string{"docs/design/a.ja.md": strings.Replace(docA, "The first rule.", "The first rule, changed.", 1)})
	r := runCmd("write", "-root", root)
	if r.code != 0 || !strings.Contains(r.stderr, `specaudit: dropped the mark "not_a_rule = reason" of docs/design/a.ja.md > A > Rules: "The first rule.", because no item has that file, those headings, and that text now`) {
		t.Fatalf("write: %+v", r)
	}
	if ledger := readFile(t, root, "spec/ledger.toml"); strings.Contains(ledger, "not_a_rule = 'reason'") || !strings.Contains(ledger, "The first rule, changed.") {
		t.Errorf("ledger:\n%s", ledger)
	}
}

func TestWriteDropsMarkOfMovedItem(t *testing.T) {
	root := project(t)
	mark(t, root, "The first rule.", "later = 2")
	writeFiles(t, root, map[string]string{"docs/design/a.ja.md": strings.Replace(docA, "## Rules", "## Renamed", 1)})
	r := runCmd("write", "-root", root)
	if r.code != 0 || !strings.Contains(r.stderr, `dropped the mark "later = 2" of docs/design/a.ja.md > A > Rules`) {
		t.Errorf("write: %+v", r)
	}
}

func TestWriteFailsOnBrokenLedger(t *testing.T) {
	root := project(t)
	mark(t, root, "The first rule.", "later = 2\ninvariant = 'TX-1'")
	before := readFile(t, root, "spec/ledger.toml")
	r := runCmd("write", "-root", root)
	if r.code != 1 || !strings.Contains(r.stderr, "the item has 2 marks, and an item may have only one") {
		t.Errorf("write: %+v", r)
	}
	if readFile(t, root, "spec/ledger.toml") != before {
		t.Error("write changed the ledger after it failed")
	}
}

func TestCheckFailsOnStaleLedger(t *testing.T) {
	root := project(t)
	mark(t, root, "The first rule.", "later = 2")
	before := readFile(t, root, "spec/ledger.toml")
	writeFiles(t, root, map[string]string{"docs/design/a.ja.md": strings.Replace(docA, "The first rule.", "A new rule.", 1)})
	r := runCmd("check", "-milestone", "0", "-root", root)
	if r.code != 1 {
		t.Errorf("check: %+v", r)
	}
	for _, want := range []string{
		`specaudit: docs/design/a.ja.md > A > Rules: "A new rule.": is in the documents and not in the ledger`,
		`specaudit: docs/design/a.ja.md > A > Rules: "The first rule.": is in the ledger and not in the documents`,
		`specaudit: write would drop the mark "later = 2" of docs/design/a.ja.md > A > Rules: "The first rule."`,
		`specaudit: spec/ledger.toml differs from the design documents; run "go run ./tools/specaudit write" and review the marks it drops`,
	} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("stderr has no %q:\n%s", want, r.stderr)
		}
	}
	if readFile(t, root, "spec/ledger.toml") != before {
		t.Error("check changed the ledger")
	}
}

func TestCheckFailsOnLedgerNotInWrittenForm(t *testing.T) {
	root := project(t)
	writeFiles(t, root, map[string]string{"spec/ledger.toml": readFile(t, root, "spec/ledger.toml") + "\n"})
	r := runCmd("check", "-milestone", "0", "-root", root)
	if r.code != 1 || !strings.Contains(r.stderr, "the ledger has the same items as the documents, and is not in the form that write produces") {
		t.Errorf("check: %+v", r)
	}
}

func TestCheckFailsWithoutLedger(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"docs/design/a.ja.md": docA})
	r := runCmd("check", "-milestone", "0", "-root", root)
	if r.code != 1 || !strings.Contains(r.stderr, "specaudit: read the ledger: open ") {
		t.Errorf("check: %+v", r)
	}
	if _, err := os.Stat(filepath.Join(root, "spec")); !os.IsNotExist(err) {
		t.Errorf("check wrote files: %v", err)
	}
}

func TestCheckMilestoneZeroFailsOnMark(t *testing.T) {
	root := project(t)
	mark(t, root, "The second rule.", "later = 1")
	r := runCmd("check", "-milestone", "0", "-root", root)
	if r.code != 1 {
		t.Errorf("check: %+v", r)
	}
	for _, want := range []string{
		`specaudit: docs/design/a.ja.md > A > Rules: "The second rule.": has the mark "later = 1", and no item may have a mark at milestone 0`,
		"specaudit: the ledger does not complete milestone 0: 1 problems",
	} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("stderr has no %q:\n%s", want, r.stderr)
		}
	}
}

func TestCheckLaterMilestone(t *testing.T) {
	root := project(t)
	results := filepath.Join(root, "results.json")
	writeFiles(t, root, map[string]string{"results.json": `{"Action":"pass","Package":"example.com/conformance","Test":"TestFirst"}
{"Action":"fail","Package":"example.com/conformance","Test":"TestBroken"}
`})

	r := runCmd("check", "-milestone", "1", "-root", root)
	if r.code != 1 || strings.Count(r.stderr, "is in the scope of milestone 1 and has no mark") != 3 {
		t.Errorf("unmarked: %+v", r)
	}

	mark(t, root, "The first rule.", "test = ['example.com/conformance.TestFirst']")
	mark(t, root, "The second rule.", "later = 2")
	mark(t, root, "`x` | The third rule.", "not_a_rule = 'example'")
	r = runCmd("check", "-milestone", "1", "-test-results", results, "-root", root)
	if r.code != 0 || r.stdout != "spec/ledger.toml: 3 items; the marks complete milestone 1\n" {
		t.Errorf("complete: %+v", r)
	}

	r = runCmd("check", "-milestone", "1", "-root", root)
	if r.code != 1 || !strings.Contains(r.stderr, "names test example.com/conformance.TestFirst, and no test result was given") {
		t.Errorf("no results: %+v", r)
	}

	r = runCmd("check", "-milestone", "2", "-test-results", results, "-root", root)
	if r.code != 1 || !strings.Contains(r.stderr, "is marked for milestone 2, which is not after milestone 2") {
		t.Errorf("later milestone passed: %+v", r)
	}

	r = runCmd("check", "-milestone", "1", "-test-results", filepath.Join(root, "missing.json"), "-root", root)
	if r.code != 1 || !strings.Contains(r.stderr, "specaudit: read the test results: open ") {
		t.Errorf("missing results: %+v", r)
	}

	ledger := readFile(t, root, "spec/ledger.toml")
	writeFiles(t, root, map[string]string{"spec/ledger.toml": strings.Replace(ledger, "TestFirst", "TestBroken", 1)})
	r = runCmd("check", "-milestone", "1", "-test-results", results, "-root", root)
	if r.code != 1 || !strings.Contains(r.stderr, "names test example.com/conformance.TestBroken, which failed") {
		t.Errorf("failed test: %+v", r)
	}

	writeFiles(t, root, map[string]string{"results.json": "PASS\n"})
	r = runCmd("check", "-milestone", "1", "-test-results", results, "-root", root)
	if r.code != 1 || !strings.Contains(r.stderr, "line 1 is not a test event of go test -json") {
		t.Errorf("bad results: %+v", r)
	}

	r = runCmd("check", "-milestone", "3", "-root", root)
	if r.code != 1 || !strings.Contains(r.stderr, `docs/roadmap.ja.md has no heading that starts with "Milestone 3："`) {
		t.Errorf("unknown milestone: %+v", r)
	}
}

// copyDocs copies the documents and the definition files of the repository
// to a new root.
func copyDocs(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, dir := range []string{"docs", "defs"} {
		err := filepath.WalkDir(filepath.Join(repoRoot, dir), func(p string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() {
				return err
			}
			rel, err := filepath.Rel(repoRoot, p)
			if err != nil {
				return err
			}
			data, err := os.ReadFile(p)
			if err != nil {
				return err
			}
			writeFiles(t, root, map[string]string{filepath.ToSlash(rel): string(data)})
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	return root
}

func TestCheckRejectsUnknownInvariant(t *testing.T) {
	root := copyDocs(t)
	if r := runCmd("write", "-root", root); r.code != 0 {
		t.Fatalf("write: %+v", r)
	}
	ledger := readFile(t, root, "spec/ledger.toml")
	i := strings.Index(ledger, "\ntext = ")
	writeFiles(t, root, map[string]string{"spec/ledger.toml": ledger[:i] + "\ninvariant = 'ZZ-1'" + ledger[i:]})
	r := runCmd("check", "-milestone", "1", "-root", root)
	if r.code != 1 || !strings.Contains(r.stderr, "is marked with invariant ZZ-1, which the documents do not define") {
		t.Errorf("check: code %d, stderr has no invariant problem", r.code)
	}
}

func TestListsPrintsItems(t *testing.T) {
	r := runCmd("lists", "-root", repoRoot)
	if r.code != 0 || r.stderr != "" {
		t.Fatalf("lists: code %d, stderr %q", r.code, r.stderr)
	}
	for _, want := range []string{
		"# `reason`、gRPC コードとの対応、`metadata` の項目と、その値\nreason\tTX_CONFLICT\tcode=ABORTED\n",
		"\nreserved_word\tSELECT\n",
		"\nmetric\tosmia_build_info\ttype=gauge\tlabels=version\n",
		"\n# 不変条件\ninvariant\tTX-1\n",
	} {
		if !strings.Contains(r.stdout, want) {
			t.Errorf("stdout has no %q", want)
		}
	}
}

func TestListsFailsWithoutTable(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"docs/roadmap.ja.md": "# Plan\n"})
	r := runCmd("lists", "-root", root)
	if r.code != 1 || r.stdout != "" || !strings.Contains(r.stderr, `specaudit: extract the lists: docs/roadmap.ja.md has no heading with the anchor "一覧の項目"`) {
		t.Errorf("lists: %+v", r)
	}
}

func TestUsageErrors(t *testing.T) {
	cases := map[string][]string{
		"no command":              {},
		"unknown command":         {"audit"},
		"check needs a number":    {"check"},
		"negative milestone":      {"check", "-milestone", "-1"},
		"unknown flag":            {"write", "-force"},
		"extra argument":          {"lists", "extra"},
		"coverage needs a number": {"coverage"},
		"coverage needs results":  {"coverage", "-milestone", "1"},
		"coverage takes no scope": {"coverage", "-milestone", "0", "-scope", "s.toml"},
		"coverage extra argument": {"coverage", "-milestone", "0", "extra"},
	}
	for name, args := range cases {
		r := runCmd(args...)
		if r.code != 2 || !strings.Contains(r.stderr, "usage:\n  specaudit lists") {
			t.Errorf("%s: %+v", name, r)
		}
	}
}

// coverageFiles writes a scope file and a test results file, and returns
// their paths.
func coverageFiles(t *testing.T, scope, results string) (string, string) {
	t.Helper()
	dir := t.TempDir()
	writeFiles(t, dir, map[string]string{"scope.toml": scope, "results.json": results})
	return filepath.Join(dir, "scope.toml"), filepath.Join(dir, "results.json")
}

const conformanceOutput = `{"Action":"output","Package":"github.com/jinford/osmiadb/test/conformance","Test":"TestA","Output":"    a_test.go:1: covers reason MADE_UP\n"}
{"Action":"pass","Package":"github.com/jinford/osmiadb/test/conformance","Test":"TestA"}
`

func TestCoverageMilestoneZero(t *testing.T) {
	r := runCmd("coverage", "-milestone", "0", "-root", repoRoot)
	if r.code != 0 || r.stderr != "" || !strings.Contains(r.stdout, "list items; the 0 items in the scope of milestone 0 are in the implementation and in a conformance test\n") {
		t.Errorf("coverage: %+v", r)
	}
}

// coverageOf runs the coverage check of milestone 1 on the repository, with
// the scope file scope instead of the scope file of the repository.
func coverageOf(scope, results string) result {
	var out, errOut bytes.Buffer
	code := exitOK
	if err := runCoverage(repoRoot, 1, scope, results, &printer{w: &out}, &printer{w: &errOut}); err != nil {
		code = exitFailed
		errOut.WriteString("specaudit: " + err.Error() + "\n")
	}
	return result{code, out.String(), errOut.String()}
}

func TestCoverageChecksOnlyTheItemsOfTheMilestone(t *testing.T) {
	scope, results := coverageFiles(t, "[[item]]\nkind = \"reason\"\nname = \"TX_CONFLICT\"\nmilestone = 3\n\n[[item]]\nkind = \"reason\"\nname = \"INVALID_REQUEST\"\n", "")
	r := coverageOf(scope, results)
	if r.code != 0 || r.stderr != "" || !strings.Contains(r.stdout, "the 0 items in the scope of milestone 1") {
		t.Errorf("coverage: %+v", r)
	}
}

func TestCoverageFailsOnAProblem(t *testing.T) {
	scope, results := coverageFiles(t, `
[[item]]
kind = "statement"
name = "SELECT"
milestone = 1

[[item]]
kind = "reason"
name = "NOT_IN_A_LIST"
milestone = 1
`, conformanceOutput)
	r := coverageOf(scope, results)
	for _, want := range []string{
		"specaudit: the scope names reason NOT_IN_A_LIST, and no list has that item\n",
		`statement SELECT: the check cannot find an item of the kind "statement" in the implementation`,
		"specaudit: github.com/jinford/osmiadb/test/conformance.TestA covers reason MADE_UP, and no list has that item\n",
		"specaudit: the list items do not pass the coverage check of milestone 1: 3 problems\n",
	} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("stderr has no %q", want)
		}
	}
	if r.code != 1 {
		t.Errorf("coverage: %+v", r)
	}
}

func TestCoverageFailsOnUnreadableInput(t *testing.T) {
	good, results := coverageFiles(t, "", "")
	broken, brokenResults := coverageFiles(t, "[[item]\n", "not json\n")
	missing := filepath.Join(t.TempDir(), "missing")
	cases := map[string][2]string{
		"specaudit: read the scope file: ":                  {missing, results},
		"specaudit: read the scope file " + broken:          {broken, results},
		"specaudit: read the test results: ":                {good, missing},
		"specaudit: read the test results " + brokenResults: {good, brokenResults},
	}
	for want, args := range cases {
		r := coverageOf(args[0], args[1])
		if r.code != 1 || !strings.HasPrefix(r.stderr, want) {
			t.Errorf("%v: %+v, want stderr to start with %q", args, r, want)
		}
	}

	r := runCmd("coverage", "-milestone", "0", "-root", t.TempDir())
	if r.code != 1 || !strings.HasPrefix(r.stderr, "specaudit: extract the lists: ") {
		t.Errorf("coverage of a root without documents: %+v", r)
	}
}

func TestWriteWritesTheScopeFile(t *testing.T) {
	root := project(t)
	want := "[[item]]\nkind = 'reason'\nname = 'A'\n\n[[item]]\nkind = 'reason'\nname = 'B'\n"
	if scope := readFile(t, root, "spec/lists.toml"); !strings.HasPrefix(scope, "# ") || !strings.HasSuffix(scope, want) {
		t.Errorf("the scope file does not end with %q:\n%s", want, scope)
	}
}

// setMilestone adds a milestone to the entry of the scope file that names
// the reason name.
func setMilestone(t *testing.T, root, name, line string) {
	t.Helper()
	scope := readFile(t, root, "spec/lists.toml")
	target := "name = '" + name + "'\n"
	if !strings.Contains(scope, target) {
		t.Fatalf("the scope file has no item %q:\n%s", name, scope)
	}
	writeFiles(t, root, map[string]string{"spec/lists.toml": strings.Replace(scope, target, target+line+"\n", 1)})
}

func TestWriteKeepsAndDropsMilestones(t *testing.T) {
	items := fixtureItems()
	root := project(t)
	fixtureLists(t, &items)
	setMilestone(t, root, "A", "milestone = 1")
	setMilestone(t, root, "B", "milestone = 2")
	items = append(items[:1], lists.Item{Kind: "reason", Name: "C"})
	r := runCmd("write", "-root", root)
	if r.code != 0 || r.stderr != "specaudit: dropped the milestone 2 of reason B, because no list has that item now\n" ||
		!strings.Contains(r.stdout, "wrote spec/lists.toml: 2 items, 1 with a milestone, 1 milestones dropped\n") {
		t.Fatalf("write: %+v", r)
	}
	if scope := readFile(t, root, "spec/lists.toml"); !strings.HasSuffix(scope, "name = 'A'\nmilestone = 1\n\n[[item]]\nkind = 'reason'\nname = 'C'\n") {
		t.Errorf("scope file:\n%s", scope)
	}
}

func TestCheckFailsOnStaleScopeFile(t *testing.T) {
	items := fixtureItems()
	root := project(t)
	fixtureLists(t, &items)
	setMilestone(t, root, "B", "milestone = 2")
	if r := runCmd("check", "-milestone", "0", "-root", root); r.code != 0 {
		t.Fatalf("check of a current scope file: %+v", r)
	}
	before := readFile(t, root, "spec/lists.toml")
	items = append(items[:1], lists.Item{Kind: "reason", Name: "C"})
	r := runCmd("check", "-milestone", "0", "-root", root)
	for _, want := range []string{
		"specaudit: reason C: is in the lists and not in spec/lists.toml\n",
		"specaudit: reason B: is in spec/lists.toml and not in the lists\n",
		"specaudit: write would drop the milestone 2 of reason B\n",
		`specaudit: spec/lists.toml differs from the lists; run "go run ./tools/specaudit write" and review the milestones it drops`,
	} {
		if !strings.Contains(r.stderr, want) {
			t.Errorf("stderr has no %q:\n%s", want, r.stderr)
		}
	}
	if r.code != 1 || readFile(t, root, "spec/lists.toml") != before {
		t.Errorf("check: %+v, or it changed the scope file", r)
	}
}

func TestCheckFailsOnScopeFileNotInWrittenForm(t *testing.T) {
	root := project(t)
	writeFiles(t, root, map[string]string{"spec/lists.toml": readFile(t, root, "spec/lists.toml") + "\n"})
	r := runCmd("check", "-milestone", "0", "-root", root)
	if r.code != 1 || !strings.Contains(r.stderr, "spec/lists.toml differs from the lists") {
		t.Errorf("check: %+v", r)
	}
}

func TestCheckAndWriteFailOnBadScopeFile(t *testing.T) {
	root := project(t)
	if err := os.Remove(filepath.Join(root, "spec", "lists.toml")); err != nil {
		t.Fatal(err)
	}
	r := runCmd("check", "-milestone", "0", "-root", root)
	if r.code != 1 || !strings.Contains(r.stderr, `spec/lists.toml does not exist; run "go run ./tools/specaudit write"`) {
		t.Errorf("check without a scope file: %+v", r)
	}
	writeFiles(t, root, map[string]string{"spec/lists.toml": "[[item]]\nkind = 'reason'\n"})
	before := readFile(t, root, "spec/ledger.toml")
	for _, cmd := range []string{"check", "write"} {
		r := runCmd(cmd, "-milestone", "0", "-root", root)
		if cmd == "write" {
			r = runCmd(cmd, "-root", root)
		}
		if r.code != 1 || !strings.Contains(r.stderr, "specaudit: read spec/lists.toml: item 1 (reason) has no name") {
			t.Errorf("%s with a broken scope file: %+v", cmd, r)
		}
	}
	if readFile(t, root, "spec/ledger.toml") != before {
		t.Error("write changed the ledger after it failed")
	}
}

func TestWriteFailsWithoutLists(t *testing.T) {
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"docs/design/a.ja.md": docA, "docs/roadmap.ja.md": plan})
	r := runCmd("write", "-root", root)
	if r.code != 1 || !strings.Contains(r.stderr, "specaudit: extract the lists: ") {
		t.Errorf("write: %+v", r)
	}
	if _, err := os.Stat(filepath.Join(root, "spec")); !os.IsNotExist(err) {
		t.Errorf("write wrote files after it failed: %v", err)
	}
}
