package coverage

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"strings"
)

// A conformance test covers a list item when it writes the line
// "covers <kind> <name>" with t.Log, after it observed the item at an entry
// point, and when the test passes. The check reads these lines from the
// output of "go test -json", so only a test that ran and passed covers an
// item.
const coversPrefix = "covers "

var (
	// logLine is a line that t.Log writes: the file, the line, and the text.
	logLine = regexp.MustCompile(`^\s*[^\s:]+\.go:\d+: (.*)$`)
	// coversLine is the text of a line that covers an item.
	coversLine = regexp.MustCompile(`^covers (\S+) (\S.*)$`)
)

// Results holds the items that the passing conformance tests cover.
type Results struct {
	// covered holds the items that at least one test covers.
	covered map[Key]bool
	// claims is every item that a passing conformance test names, with the
	// first test that names it, in the order of the output.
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

// ReadResults reads the output of "go test -json". A test is a conformance
// test when its package is conformance or is under it. It fails on a line
// that is not a test event, and on a log line that starts with "covers " and
// does not name a kind and an item.
func ReadResults(r io.Reader, conformance string) (*Results, error) {
	outcome := map[testID]string{}
	lines := map[testID][]Key{}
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
		if ev.Test == "" || (ev.Package != conformance && !strings.HasPrefix(ev.Package, conformance+"/")) {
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
			if _, ok := lines[id]; !ok {
				order = append(order, id)
			}
			lines[id] = append(lines[id], Key{c[1], c[2]})
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	res := &Results{covered: map[Key]bool{}}
	for _, id := range order {
		if outcome[id] != "pass" {
			continue
		}
		name := id.pkg + "." + id.name
		for _, k := range lines[id] {
			if !res.covered[k] {
				res.covered[k] = true
				res.claims = append(res.claims, claim{k, name})
			}
		}
	}
	return res, nil
}
