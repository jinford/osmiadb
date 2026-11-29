package ledger

import (
	"bufio"
	"bytes"
	"encoding/json"
	"fmt"
	"io"
)

// TestResults holds the outcome of each test in a "go test -json" output.
type TestResults struct {
	outcome map[TestID]string
}

// testEvent is one line of a "go test -json" output.
type testEvent struct {
	Action  string
	Package string
	Test    string
}

// ReadTestResults reads a "go test -json" output. It fails on a line that is
// not a test event.
func ReadTestResults(r io.Reader) (*TestResults, error) {
	res := &TestResults{outcome: map[TestID]string{}}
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
		if ev.Test == "" {
			continue
		}
		switch ev.Action {
		case "pass", "fail", "skip":
			res.outcome[TestID{pkg: ev.Package, name: ev.Test}] = ev.Action
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return res, nil
}

// Problem is one reason why the ledger does not complete a milestone.
type Problem struct {
	Item    Item
	Message string
}

func (p Problem) String() string {
	return fmt.Sprintf("%s: %q: %s", p.Item.Where(), p.Item.Excerpt(), p.Message)
}

// Judgement holds what judging milestone n needs.
type Judgement struct {
	Milestone int
	// Scope is the scope of the milestone. It is not used for milestone 0.
	Scope Scope
	// Results is the outcome of the tests, or nil when no result was given.
	Results *TestResults
	// Invariants holds the invariant numbers that the documents define.
	Invariants map[string]bool
}

// Judge returns the problems that keep the items from completing the
// milestone. For milestone 0, no item may have a mark. For a later
// milestone:
//   - every item in the scope has a mark,
//   - every later mark names a milestone after this one,
//   - every test that a test mark names passed in the results, and
//   - every invariant mark names an invariant that the documents define.
func (j Judgement) Judge(items []Item) []Problem {
	var out []Problem
	if j.Milestone == 0 {
		for _, it := range items {
			if it.Mark != nil {
				out = append(out, Problem{it, fmt.Sprintf("has the mark %q, and no item may have a mark at milestone 0", it.Mark.String())})
			}
		}
		return out
	}
	for _, it := range items {
		switch m := it.Mark.(type) {
		case nil:
			if j.Scope.Contains(it) {
				out = append(out, Problem{it, fmt.Sprintf("is in the scope of milestone %d and has no mark", j.Milestone)})
			}
		case LaterMark:
			if m.milestone <= j.Milestone {
				out = append(out, Problem{it, fmt.Sprintf("is marked for milestone %d, which is not after milestone %d", m.milestone, j.Milestone)})
			}
		case InvariantMark:
			if !j.Invariants[m.id] {
				out = append(out, Problem{it, fmt.Sprintf("is marked with invariant %s, which the documents do not define", m.id)})
			}
		case TestMark:
			for _, id := range m.ids {
				if msg := j.testProblem(id); msg != "" {
					out = append(out, Problem{it, msg})
				}
			}
		case NotARuleMark:
		}
	}
	return out
}

func (j Judgement) testProblem(id TestID) string {
	if j.Results == nil {
		return fmt.Sprintf("names test %s, and no test result was given", id)
	}
	switch j.Results.outcome[id] {
	case "pass":
		return ""
	case "fail":
		return fmt.Sprintf("names test %s, which failed", id)
	case "skip":
		return fmt.Sprintf("names test %s, which was skipped", id)
	}
	return fmt.Sprintf("names test %s, which did not run", id)
}
