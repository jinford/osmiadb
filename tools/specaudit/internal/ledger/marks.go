package ledger

import (
	"fmt"
	"regexp"
	"slices"
	"strings"
)

// Mark is the judgement on one item. It is one of TestMark, InvariantMark,
// LaterMark, and NotARuleMark. Each kind of mark holds only its own payload,
// and a mark can only be made by the function that checks the payload.
type Mark interface {
	// String returns the mark as the ledger file writes it.
	String() string
	mark()
}

// TestMark says that tests check the item. They are conformance tests, or
// tools/defgen tests for a rule on the content of a definition file.
type TestMark struct{ ids []TestID }

// NewTestMark returns a test mark with one or more distinct test IDs.
func NewTestMark(ids []TestID) (TestMark, error) {
	if len(ids) == 0 {
		return TestMark{}, fmt.Errorf("a test mark needs at least one test ID")
	}
	for i, id := range ids {
		if slices.Contains(ids[:i], id) {
			return TestMark{}, fmt.Errorf("the test mark has test ID %s more than once", id)
		}
	}
	return TestMark{ids: slices.Clone(ids)}, nil
}

// IDs returns the test IDs of the mark.
func (m TestMark) IDs() []TestID { return slices.Clone(m.ids) }

func (m TestMark) String() string {
	var s []string
	for _, id := range m.ids {
		s = append(s, id.String())
	}
	return "test = " + strings.Join(s, ", ")
}

func (TestMark) mark() {}

// TestID names one test function: the import path of its package, a dot,
// and the name of the function.
type TestID struct{ pkg, name string }

var testName = regexp.MustCompile(`^Test([^a-z].*)?$`)

// ParseTestID reads a test ID such as
// "github.com/osmiadb/osmia/test/conformance.TestServerInfo".
func ParseTestID(s string) (TestID, error) {
	i := strings.LastIndex(s, ".")
	if i <= 0 || i == len(s)-1 {
		return TestID{}, fmt.Errorf("test ID %q is not an import path, a dot, and a test name", s)
	}
	pkg, name := s[:i], s[i+1:]
	if strings.ContainsAny(pkg, " \t") || strings.HasPrefix(pkg, "/") || strings.HasSuffix(pkg, "/") {
		return TestID{}, fmt.Errorf("test ID %q has an import path that is not valid", s)
	}
	if !testName.MatchString(name) || strings.ContainsAny(name, "/ \t") {
		return TestID{}, fmt.Errorf("test ID %q names %q, which is not the name of a top-level test function", s, name)
	}
	return TestID{pkg: pkg, name: name}, nil
}

// Package returns the import path of the package of the test.
func (t TestID) Package() string { return t.pkg }

// Name returns the name of the test function.
func (t TestID) Name() string { return t.name }

func (t TestID) String() string { return t.pkg + "." + t.name }

// InvariantMark says that the verification harness checks the item, as the
// invariant with the number.
type InvariantMark struct{ id string }

var invariantID = regexp.MustCompile(`^[A-Z]{2}-[1-9][0-9]*$`)

// NewInvariantMark returns an invariant mark for an invariant number such as
// "TX-1".
func NewInvariantMark(id string) (InvariantMark, error) {
	if !invariantID.MatchString(id) {
		return InvariantMark{}, fmt.Errorf("invariant number %q is not two capital letters, a hyphen, and a number", id)
	}
	return InvariantMark{id: id}, nil
}

// ID returns the invariant number.
func (m InvariantMark) ID() string { return m.id }

func (m InvariantMark) String() string { return "invariant = " + m.id }

func (InvariantMark) mark() {}

// LaterMark says that the feature of the item is built in a later milestone,
// with the number.
type LaterMark struct{ milestone int }

// NewLaterMark returns a mark for the milestone with the number. The number
// is at least 1, because it must be greater than a milestone that has
// passed.
func NewLaterMark(milestone int) (LaterMark, error) {
	if milestone < 1 {
		return LaterMark{}, fmt.Errorf("later milestone %d is less than 1", milestone)
	}
	return LaterMark{milestone: milestone}, nil
}

// Milestone returns the number of the milestone.
func (m LaterMark) Milestone() int { return m.milestone }

func (m LaterMark) String() string { return fmt.Sprintf("later = %d", m.milestone) }

func (LaterMark) mark() {}

// NotARule is why an item is not a rule.
type NotARule string

// The reasons why an item is not a rule.
const (
	// Reason is the reason for a rule.
	Reason NotARule = "reason"
	// Example is an example.
	Example NotARule = "example"
	// Pointer points to another section.
	Pointer NotARule = "pointer"
	// Label only groups or introduces the items after it, and holds no rule
	// itself.
	Label NotARule = "label"
	// Reference is in a section that does not define rules.
	Reference NotARule = "reference"
	// NonGuarantee states only what the DB does not promise, such as an
	// order that it does not fix. No test can check a missing promise.
	NonGuarantee NotARule = "non_guarantee"
)

var notARules = []NotARule{Reason, Example, Pointer, Label, Reference, NonGuarantee}

// NotARuleMark says that the item is not a rule.
type NotARuleMark struct{ why NotARule }

// NewNotARuleMark returns a mark that says why the item is not a rule.
func NewNotARuleMark(why string) (NotARuleMark, error) {
	if !slices.Contains(notARules, NotARule(why)) {
		return NotARuleMark{}, fmt.Errorf("not_a_rule %q is not one of %s", why, joinQuoted(notARules))
	}
	return NotARuleMark{why: NotARule(why)}, nil
}

// Why returns why the item is not a rule.
func (m NotARuleMark) Why() NotARule { return m.why }

func (m NotARuleMark) String() string { return "not_a_rule = " + string(m.why) }

func (NotARuleMark) mark() {}

func joinQuoted[T ~string](values []T) string {
	var s []string
	for _, v := range values {
		s = append(s, fmt.Sprintf("%q", v))
	}
	return strings.Join(s, ", ")
}
