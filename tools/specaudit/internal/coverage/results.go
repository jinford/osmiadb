package coverage

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
)

// A test covers a list item when it writes the line "covers <kind> <name>"
// with t.Log, after it observed the item, and when the test passes. The
// check reads these lines from the output of "go test -json", so only a test
// that ran and passed covers an item.
//
// A conformance test writes the line after it observed the item at an entry
// point. An invariant is covered by a test of any package of the module,
// such as the verification harness or the output check, after it checked
// the invariant.
//
// A bound, such as a limit, is checked at its boundary values. A test writes
// "covers <kind>/at <name>" after a value at the bound passed, and
// "covers <kind>/over <name>" after a value beyond the bound failed with the
// defined error.
const coversPrefix = "covers "

// boundKinds are the kinds of the items that are checked at their boundary
// values.
var boundKinds = []string{"limit", "setting_range", "type_limit", "name_rule"}

// The boundary values of a bound.
const (
	atBound   = "at"
	overBound = "over"
)

var (
	// logLine is a line that t.Log writes: the file, the line, and the text.
	logLine = regexp.MustCompile(`^\s*[^\s:]+\.go:\d+: (.*)$`)
	// coversLine is the text of a line that covers an item.
	coversLine = regexp.MustCompile(`^covers (\S+) (\S.*)$`)
)

// Results holds the items that the passing tests cover.
type Results struct {
	// covered holds the items that at least one test covers. A bound is
	// covered only by the lines of its boundary values.
	covered map[Key]bool
	// bounds holds the boundary values of each bound that tests covered.
	bounds map[Key]map[string]bool
	// claims is every item that a passing test names, with the first test
	// that names it, in the order of the output.
	claims []claim
}

type claim struct {
	key  Key
	test string
}

type testEvent struct {
	Action  string
	Package string
	Test    string
	Output  string
}

type testID struct{ pkg, name string }

// coverage is one line that covers an item, or a boundary value of a bound.
type coverage struct {
	key   Key
	bound string
}

// ReadResults reads the output of "go test -json" of the packages of the
// module. A test is a conformance test when its package is under
// test/conformance of the module. It fails on a line that is not a test
// event, on a log line that starts with "covers " and does not name a kind
// and an item, and on a boundary value of a kind that has no bounds.
func ReadResults(r io.Reader, module string) (*Results, error) {
	conformance := module + conformanceDir
	under := func(pkg, dir string) bool { return pkg == dir || strings.HasPrefix(pkg, dir+"/") }
	outcome := map[testID]string{}
	lines := map[testID][]coverage{}
	var order []testID
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 16*1024*1024)
	for n := 1; sc.Scan(); n++ {
		line := bytes.TrimSpace(sc.Bytes())
		if len(line) == 0 {
			continue
		}
		var ev testEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			return nil, fmt.Errorf("line %d is not a test event of go test -json: %w", n, err)
		}
		if ev.Test == "" || !under(ev.Package, module) {
			continue
		}
		id := testID{ev.Package, ev.Test}
		switch ev.Action {
		case "pass", "fail", "skip":
			outcome[id] = ev.Action
		case "output":
			m := logLine.FindStringSubmatch(strings.TrimRight(ev.Output, "\n"))
			if m == nil || !strings.HasPrefix(m[1], coversPrefix) {
				continue
			}
			c := coversLine.FindStringSubmatch(m[1])
			if c == nil {
				return nil, fmt.Errorf("line %d: %s %s logs %q, and a line that starts with %q must be %q", n, ev.Package, ev.Test, m[1], coversPrefix, "covers <kind> <name>")
			}
			kind, bound, hasBound := strings.Cut(c[1], "/")
			if hasBound && (!slices.Contains(boundKinds, kind) || (bound != atBound && bound != overBound)) {
				return nil, fmt.Errorf("line %d: %s %s logs %q, and only the kinds %s have the boundary values %q and %q", n, ev.Package, ev.Test, m[1], strings.Join(boundKinds, ", "), atBound, overBound)
			}
			if !under(ev.Package, conformance) && kind != "invariant" {
				continue
			}
			if _, ok := lines[id]; !ok {
				order = append(order, id)
			}
			lines[id] = append(lines[id], coverage{Key{kind, c[2]}, bound})
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	res := &Results{covered: map[Key]bool{}, bounds: map[Key]map[string]bool{}}
	claimed := map[Key]bool{}
	for _, id := range order {
		if outcome[id] != "pass" {
			continue
		}
		name := id.pkg + "." + id.name
		for _, c := range lines[id] {
			if c.bound == "" {
				res.covered[c.key] = true
			} else {
				if res.bounds[c.key] == nil {
					res.bounds[c.key] = map[string]bool{}
				}
				res.bounds[c.key][c.bound] = true
			}
			if !claimed[c.key] {
				claimed[c.key] = true
				res.claims = append(res.claims, claim{c.key, name})
			}
		}
	}
	return res, nil
}
