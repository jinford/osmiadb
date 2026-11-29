package main

import (
	"bytes"
	"io/fs"
	"os"
	"path/filepath"
	"strings"
	"testing"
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

// project returns a root with one design document and a plan, and with the
// ledger that write produces for them.
func project(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	writeFiles(t, root, map[string]string{"docs/design/a.ja.md": docA, "docs/roadmap.ja.md": plan})
	if r := runCmd("write", "-root", root); r.code != 0 {
		t.Fatalf("write: %+v", r)
	}
	return root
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
	if r.code != 0 || r.stderr != "" || r.stdout != "wrote spec/ledger.toml: 3 items, 1 with a mark, 0 marks dropped\n" {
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

// copyDocs copies the documents of the repository, and the definition files
// and their schemas that some lists come from, to a new root.
func copyDocs(t *testing.T) string {
	t.Helper()
	root := t.TempDir()
	for _, dir := range []string{"docs", "defs", "proto"} {
		copyDir(t, root, dir)
	}
	return root
}

// copyDir copies the directory dir of the repository to root.
func copyDir(t *testing.T, root, dir string) {
	t.Helper()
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
		"\nmetric\tosmia_build_info\ttype=ゲージ\tlabels=version\n",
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
		"no command":           {},
		"unknown command":      {"audit"},
		"check needs a number": {"check"},
		"negative milestone":   {"check", "-milestone", "-1"},
		"unknown flag":         {"write", "-force"},
		"extra argument":       {"lists", "extra"},
	}
	for name, args := range cases {
		r := runCmd(args...)
		if r.code != 2 || !strings.Contains(r.stderr, "usage:\n  specaudit lists") {
			t.Errorf("%s: %+v", name, r)
		}
	}
}
