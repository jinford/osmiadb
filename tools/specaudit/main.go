// Command specaudit checks that the design documents, the implementation,
// and the tests agree. It extracts the items of the lists that the documents
// keep, and it keeps two files. The rule ledger has one item for each
// paragraph, list item, and table row of the design documents, with a mark
// that says how the item is checked. The scope file has one entry for each
// list item, with the milestone from which the item is checked.
//
// Usage:
//
//	go run ./tools/specaudit lists [-root DIR]
//	go run ./tools/specaudit write [-root DIR]
//	go run ./tools/specaudit check -milestone N [-test-results FILE] [-root DIR]
//	go run ./tools/specaudit coverage -milestone N [-test-results FILE] [-root DIR]
//
// lists prints the items of every list, and fails when a list yields no
// items. It does not compare the items with the implementation and the
// tests.
//
// write writes the ledger from the documents. It keeps the mark of each item
// whose file, headings, and text did not change, and prints the marks that it
// drops. It also writes the scope file from the lists. It keeps the milestone
// of each entry whose kind and name did not change, and prints the milestones
// that it drops.
//
// check fails, and writes nothing, when the ledger or the scope file differs
// from what write would write. Then it judges the marks for milestone N. For
// milestone 0, it judges no mark, because later milestones add marks. For a
// later milestone, every item in the sections
// that the milestone builds has a mark, every later mark names a later
// milestone, every invariant mark names a defined invariant, and every test
// that a test mark names passed in FILE, the output of "go test -json".
//
// coverage checks the list items against the implementation and the tests.
// The scope file gives the milestone from which each item is checked, and
// FILE of -test-results is the output of "go test -json" of the tests. FILE
// is needed for a milestone after 0, which can have items in its scope. Each
// item in the scope of milestone N must be in the implementation, and a test
// that passed must cover it. For
// every milestone, every item must have its generated identifier, and the
// code must not be able to return a reason, a log line at info or higher, or
// an RPC field that no list has. The package coverage says how the check
// finds each of these.
//
// The exit code is 0 on success, 1 when a check fails, and 2 when the
// arguments are not valid.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"

	"github.com/jinford/osmiadb/tools/specaudit/internal/coverage"
	"github.com/jinford/osmiadb/tools/specaudit/internal/ledger"
	"github.com/jinford/osmiadb/tools/specaudit/internal/lists"
)

const (
	exitOK     = 0
	exitFailed = 1
	exitUsage  = 2
)

const usage = `usage:
  specaudit lists [-root DIR]
  specaudit write [-root DIR]
  specaudit check -milestone N [-test-results FILE] [-root DIR]
  specaudit coverage -milestone N [-test-results FILE] [-root DIR]`

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

// errUsage marks an error in the arguments.
var errUsage = errors.New("usage")

func run(args []string, stdout, stderr io.Writer) int {
	out := &printer{w: stdout}
	err := dispatch(args, out, &printer{w: stderr})
	if err == nil {
		err = out.err
	}
	switch {
	case err == nil:
		return exitOK
	case errors.Is(err, errUsage):
		if _, werr := fmt.Fprintf(stderr, "specaudit: %v\n%s\n", err, usage); werr != nil {
			return exitFailed
		}
		return exitUsage
	default:
		if _, werr := fmt.Fprintf(stderr, "specaudit: %v\n", err); werr != nil {
			return exitFailed
		}
		return exitFailed
	}
}

func dispatch(args []string, stdout, stderr *printer) error {
	if len(args) == 0 {
		return fmt.Errorf("%w: no command", errUsage)
	}
	fs := flag.NewFlagSet(args[0], flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	root := fs.String("root", ".", "the root of the repository")
	switch args[0] {
	case "lists":
		if err := parse(fs, args[1:]); err != nil {
			return err
		}
		return runLists(*root, stdout)
	case "write":
		if err := parse(fs, args[1:]); err != nil {
			return err
		}
		return runWrite(*root, stdout, stderr)
	case "check":
		milestone := fs.Int("milestone", -1, "the milestone to judge")
		results := fs.String("test-results", "", "the output of go test -json")
		if err := parse(fs, args[1:]); err != nil {
			return err
		}
		if *milestone < 0 {
			return fmt.Errorf("%w: check needs -milestone with a number of 0 or more", errUsage)
		}
		return runCheck(*root, *milestone, *results, stdout, stderr)
	case "coverage":
		milestone := fs.Int("milestone", -1, "the milestone to judge")
		results := fs.String("test-results", "", "the output of go test -json of the conformance tests")
		if err := parse(fs, args[1:]); err != nil {
			return err
		}
		switch {
		case *milestone < 0:
			return fmt.Errorf("%w: coverage needs -milestone with a number of 0 or more", errUsage)
		case *milestone > 0 && *results == "":
			return fmt.Errorf("%w: coverage of milestone %d needs -test-results", errUsage, *milestone)
		}
		return runCoverage(*root, *milestone, scopePath(*root), *results, stdout, stderr)
	}
	return fmt.Errorf("%w: unknown command %q", errUsage, args[0])
}

func parse(fs *flag.FlagSet, args []string) error {
	if err := fs.Parse(args); err != nil {
		return fmt.Errorf("%w: %s: %w", errUsage, fs.Name(), err)
	}
	if fs.NArg() > 0 {
		return fmt.Errorf("%w: %s takes no arguments, and got %q", errUsage, fs.Name(), fs.Arg(0))
	}
	return nil
}

// printer writes lines and keeps the first error.
type printer struct {
	w   io.Writer
	err error
}

func (p *printer) printf(format string, args ...any) {
	if p.err == nil {
		_, p.err = fmt.Fprintf(p.w, format, args...)
	}
}

// extract extracts the items of every list. Tests replace it to give a root
// without the table of lists.
var extract = lists.Extract

func runLists(root string, stdout *printer) error {
	all, err := extract(root)
	if err != nil {
		return fmt.Errorf("extract the lists: %w", err)
	}
	for i, l := range all {
		if i > 0 {
			stdout.printf("\n")
		}
		stdout.printf("# %s\n", l.Name)
		for _, it := range l.Items {
			var b strings.Builder
			b.WriteString(it.Kind + "\t" + it.Name)
			for _, a := range it.Attrs {
				b.WriteString("\t" + a.Key + "=" + a.Value)
			}
			stdout.printf("%s\n", b.String())
		}
	}
	return nil
}

// regenerate builds the ledger from the documents and carries the marks of
// the ledger file over to it.
func regenerate(root string, old []ledger.Item) (merged, dropped []ledger.Item, data []byte, err error) {
	fresh, err := ledger.Build(root)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("read the design documents: %w", err)
	}
	merged, dropped = ledger.Carry(fresh, old)
	data, err = ledger.Encode(merged)
	if err != nil {
		return nil, nil, nil, err
	}
	return merged, dropped, data, nil
}

// readLedger reads the ledger file. A missing file is an empty ledger when
// missingOK is true.
func readLedger(root string, missingOK bool) ([]ledger.Item, []byte, error) {
	data, err := os.ReadFile(ledgerPath(root))
	if errors.Is(err, os.ErrNotExist) && missingOK {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, fmt.Errorf("read the ledger: %w", err)
	}
	items, err := ledger.Decode(data)
	if err != nil {
		return nil, nil, fmt.Errorf("read %s: %w", ledger.Path, err)
	}
	return items, data, nil
}

func ledgerPath(root string) string {
	return filepath.Join(root, filepath.FromSlash(ledger.Path))
}

func scopePath(root string) string {
	return filepath.Join(root, filepath.FromSlash(coverage.ScopePath))
}

// scopeState is the scope file as it is, and as write would write it.
type scopeState struct {
	old, merged *coverage.Scope
	dropped     []coverage.ScopeEntry
	// have is the scope file. It is nil when the file does not exist.
	have, want []byte
}

// regenerateScope builds the scope from the lists and carries the
// milestones of the scope file over to it.
func regenerateScope(root string) (*scopeState, error) {
	st := &scopeState{}
	var err error
	st.have, err = os.ReadFile(scopePath(root))
	switch {
	case errors.Is(err, os.ErrNotExist):
		st.have = nil
	case err != nil:
		return nil, fmt.Errorf("read the scope file: %w", err)
	default:
		if st.old, err = coverage.ReadScope(bytes.NewReader(st.have)); err != nil {
			return nil, fmt.Errorf("read %s: %w", coverage.ScopePath, err)
		}
	}
	all, err := extract(root)
	if err != nil {
		return nil, fmt.Errorf("extract the lists: %w", err)
	}
	var items []lists.Item
	for _, l := range all {
		items = append(items, l.Items...)
	}
	st.merged, st.dropped = coverage.BuildScope(items, st.old)
	if st.want, err = st.merged.Encode(); err != nil {
		return nil, err
	}
	return st, nil
}

func runWrite(root string, stdout, stderr *printer) error {
	old, _, err := readLedger(root, true)
	if err != nil {
		return err
	}
	merged, dropped, data, err := regenerate(root, old)
	if err != nil {
		return err
	}
	scope, err := regenerateScope(root)
	if err != nil {
		return err
	}
	for _, it := range dropped {
		stderr.printf("specaudit: dropped the mark %q of %s: %q, because no item has that file, those headings, and that text now\n", it.Mark.String(), it.Where(), it.Excerpt())
	}
	for _, e := range scope.dropped {
		stderr.printf("specaudit: dropped the milestone %d of %s, because no list has that item now\n", e.Milestone, e.Key)
	}
	if err := os.MkdirAll(filepath.Dir(ledgerPath(root)), 0o755); err != nil {
		return err
	}
	if err := os.WriteFile(ledgerPath(root), data, 0o644); err != nil {
		return fmt.Errorf("write the ledger: %w", err)
	}
	if err := os.WriteFile(scopePath(root), scope.want, 0o644); err != nil {
		return fmt.Errorf("write the scope file: %w", err)
	}
	marked := 0
	for _, it := range merged {
		if it.Mark != nil {
			marked++
		}
	}
	stdout.printf("wrote %s: %d items, %d with a mark, %d marks dropped\n", ledger.Path, len(merged), marked, len(dropped))
	withMilestone := 0
	for _, e := range scope.merged.Entries() {
		if e.Milestone > 0 {
			withMilestone++
		}
	}
	stdout.printf("wrote %s: %d items, %d with a milestone, %d milestones dropped\n", coverage.ScopePath, len(scope.merged.Entries()), withMilestone, len(scope.dropped))
	return stderr.err
}

func runCheck(root string, milestone int, resultsFile string, stdout, stderr *printer) error {
	old, data, err := readLedger(root, false)
	if err != nil {
		return err
	}
	merged, dropped, want, err := regenerate(root, old)
	if err != nil {
		return err
	}
	if !bytes.Equal(data, want) {
		reportStale(old, merged, dropped, stderr)
		if stderr.err != nil {
			return stderr.err
		}
		return fmt.Errorf("%s differs from the design documents; run \"go run ./tools/specaudit write\" and review the marks it drops", ledger.Path)
	}
	if err := checkScope(root, stderr); err != nil {
		return err
	}
	j := ledger.Judgement{Milestone: milestone}
	if milestone > 0 {
		if j.Scope, err = ledger.MilestoneScope(root, milestone); err != nil {
			return err
		}
		if resultsFile != "" {
			f, err := os.Open(resultsFile)
			if err != nil {
				return fmt.Errorf("read the test results: %w", err)
			}
			j.Results, err = ledger.ReadTestResults(f)
			if cerr := f.Close(); err == nil {
				err = cerr
			}
			if err != nil {
				return fmt.Errorf("read the test results %s: %w", resultsFile, err)
			}
		}
		if j.Invariants, err = invariants(root, merged); err != nil {
			return err
		}
	}
	problems := j.Judge(merged)
	for _, p := range problems {
		stderr.printf("specaudit: %s\n", p)
	}
	if stderr.err != nil {
		return stderr.err
	}
	if len(problems) > 0 {
		return fmt.Errorf("the ledger does not complete milestone %d: %d problems", milestone, len(problems))
	}
	if milestone == 0 {
		stdout.printf("%s: %d items; the ledger agrees with the design documents\n", ledger.Path, len(merged))
		return nil
	}
	stdout.printf("%s: %d items; the marks complete milestone %d\n", ledger.Path, len(merged), milestone)
	return nil
}

// invariants returns the invariant numbers that the documents define. It
// reads the lists only when an item has an invariant mark.
func invariants(root string, items []ledger.Item) (map[string]bool, error) {
	needed := false
	for _, it := range items {
		if _, ok := it.Mark.(ledger.InvariantMark); ok {
			needed = true
			break
		}
	}
	if !needed {
		return nil, nil
	}
	all, err := extract(root)
	if err != nil {
		return nil, fmt.Errorf("extract the lists to read the invariants: %w", err)
	}
	out := map[string]bool{}
	for _, l := range all {
		for _, it := range l.Items {
			if it.Kind == "invariant" {
				out[it.Name] = true
			}
		}
	}
	return out, nil
}

// checkScope fails when the scope file differs from what write would write.
func checkScope(root string, stderr *printer) error {
	st, err := regenerateScope(root)
	if err != nil {
		return err
	}
	if st.have == nil {
		return fmt.Errorf("%s does not exist; run \"go run ./tools/specaudit write\"", coverage.ScopePath)
	}
	if bytes.Equal(st.have, st.want) {
		return nil
	}
	inOld := map[coverage.Key]bool{}
	for _, e := range st.old.Entries() {
		inOld[e.Key] = true
	}
	inNew := map[coverage.Key]bool{}
	for _, e := range st.merged.Entries() {
		inNew[e.Key] = true
		if !inOld[e.Key] {
			stderr.printf("specaudit: %s: is in the lists and not in %s\n", e.Key, coverage.ScopePath)
		}
	}
	for _, e := range st.old.Entries() {
		if !inNew[e.Key] {
			stderr.printf("specaudit: %s: is in %s and not in the lists\n", e.Key, coverage.ScopePath)
		}
	}
	for _, e := range st.dropped {
		stderr.printf("specaudit: write would drop the milestone %d of %s\n", e.Milestone, e.Key)
	}
	if stderr.err != nil {
		return stderr.err
	}
	return fmt.Errorf("%s differs from the lists; run \"go run ./tools/specaudit write\" and review the milestones it drops", coverage.ScopePath)
}

// reportStale prints the items that the ledger file and the documents do not
// share.
func reportStale(old, merged, dropped []ledger.Item, stderr *printer) {
	inOld := map[string]int{}
	for _, it := range old {
		inOld[id(it)]++
	}
	added := 0
	for _, it := range merged {
		if inOld[id(it)] > 0 {
			inOld[id(it)]--
			continue
		}
		added++
		stderr.printf("specaudit: %s: %q: is in the documents and not in the ledger\n", it.Where(), it.Excerpt())
	}
	inNew := map[string]int{}
	for _, it := range merged {
		inNew[id(it)]++
	}
	removed := 0
	for _, it := range old {
		if inNew[id(it)] > 0 {
			inNew[id(it)]--
			continue
		}
		removed++
		stderr.printf("specaudit: %s: %q: is in the ledger and not in the documents\n", it.Where(), it.Excerpt())
	}
	for _, it := range dropped {
		stderr.printf("specaudit: write would drop the mark %q of %s: %q\n", it.Mark.String(), it.Where(), it.Excerpt())
	}
	if added == 0 && removed == 0 {
		stderr.printf("specaudit: the ledger has the same items as the documents, and is not in the form that write produces\n")
	}
}

func id(it ledger.Item) string {
	return it.File + "\x00" + strings.Join(it.Section, "\x00") + "\x00" + string(it.Kind) + "\x00" + it.Hash
}

func runCoverage(root string, milestone int, scopeFile, resultsFile string, stdout, stderr *printer) error {
	all, err := extract(root)
	if err != nil {
		return fmt.Errorf("extract the lists: %w", err)
	}
	in := coverage.Input{Milestone: milestone}
	for _, l := range all {
		in.Items = append(in.Items, l.Items...)
	}
	if in.Scope, err = readFileWith(scopeFile, "the scope file", coverage.ReadScope); err != nil {
		return err
	}
	if in.Impl, err = coverage.Load(root, in.Items); err != nil {
		return err
	}
	if resultsFile != "" {
		read := func(r io.Reader) (*coverage.Results, error) {
			return coverage.ReadResults(r, in.Impl.Module)
		}
		if in.Results, err = readFileWith(resultsFile, "the test results", read); err != nil {
			return err
		}
	}
	problems := in.Judge()
	for _, p := range problems {
		stderr.printf("specaudit: %s\n", p)
	}
	for _, at := range in.Impl.Unimplemented {
		stdout.printf("%s: returns UNIMPLEMENTED with no reason, which only an intermediate version may do\n", at)
	}
	if stderr.err != nil {
		return stderr.err
	}
	if len(problems) > 0 {
		return fmt.Errorf("the list items do not pass the coverage check of milestone %d: %d problems", milestone, len(problems))
	}
	stdout.printf("%d list items; the %d items in the scope of milestone %d are in the implementation and in a conformance test\n", len(in.Items), in.Scope.Count(milestone), milestone)
	return nil
}

// readFileWith opens the file p and reads it with read. what names the file
// in an error.
func readFileWith[T any](p, what string, read func(io.Reader) (T, error)) (T, error) {
	var zero T
	f, err := os.Open(p)
	if err != nil {
		return zero, fmt.Errorf("read %s: %w", what, err)
	}
	v, err := read(f)
	if cerr := f.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return zero, fmt.Errorf("read %s %s: %w", what, p, err)
	}
	return v, nil
}
