// Package coverage checks the list items against the implementation and the
// tests.
//
// An item is in the implementation when non-generated, non-test Go code
// under cmd/ or internal/ uses the generated identifier of the item. The code
// also uses an item when it calls a generated function that reaches that
// item and no other one, such as the function that registers one metric.
//   - An RPC is in the implementation when a type of that code implements the
//     handler interface of its service with its own method, and not with the
//     method of the embedded Unimplemented handler.
//   - A service is in the implementation when the code registers its handler.
//   - A message or a field is in the implementation when it belongs to the
//     request or the response of an implemented RPC, or when the code sets or
//     reads it.
//   - An endpoint that is a path is in the implementation when a string
//     constant of that code is the path, or ends with a space and the path, as
//     a pattern of http.ServeMux does.
//   - A statement, a type, and an operator are in the implementation when
//     code outside the parser uses an identifier of the parser for it: the
//     constant of the kind of a statement or the type of its node, the
//     constant of the kind of a type, and the constant of an operator or the
//     type of the node that an operator makes. The parser itself does not
//     count, because a statement that the parser accepts and nothing runs is
//     not in the implementation.
//   - A value of a field of the metadata is in the implementation when one
//     call gets both the generated identifier of the field and the value as
//     a string constant, as a call that makes the field of an error does.
//   - A bound, such as a limit, and an invariant have no identifier in the
//     code. A passing test of a value beyond the bound shows that the code
//     enforces the bound. A passing check of an invariant shows that the code
//     keeps it.
//
// An item is in a test when a test that passed wrote a log line that covers
// the item in the output of "go test -json". The comment of coversPrefix
// gives the lines.
//
// The scope says from which milestone each item is checked. The check also
// looks in the other direction: for code that can return a reason, a log
// line at info or higher, or an RPC field that no list has.
package coverage

import (
	"fmt"
	"slices"
	"strings"

	"github.com/osmiadb/osmia/tools/specaudit/internal/lists"
)

// Input is what the check of milestone n needs.
type Input struct {
	Milestone int
	// Items is every item of every list.
	Items []lists.Item
	// Scope gives the milestone of each item. A nil scope has no item.
	Scope *Scope
	Impl  *Implementation
	// Results is the output of the conformance tests. It is nil when the
	// check has no test results.
	Results *Results
}

// Judge returns the problems that keep the list items from passing the check
// of the milestone.
func (in Input) Judge() []string {
	var out []string
	// An item without its generated identifier means that the rules of the
	// names here and in the generator differ, so every item is checked for it.
	where := map[Key]lists.Item{}
	for _, it := range in.Items {
		k := Key{it.Kind, it.Name}
		if _, ok := where[k]; ok {
			continue
		}
		where[k] = it
		if msg, ok := in.Impl.unresolved[k]; ok {
			out = append(out, fmt.Sprintf("%s:%d: %s: %s", it.File, it.Line, k, msg))
		}
	}
	for _, k := range in.Scope.keys() {
		if _, ok := where[k]; !ok {
			out = append(out, fmt.Sprintf("the scope names %s, and no list has that item", k))
		}
	}
	for _, k := range in.Scope.upTo(in.Milestone) {
		it, ok := where[k]
		if !ok {
			continue
		}
		at := fmt.Sprintf("%s:%d: %s", it.File, it.Line, k)
		switch {
		case k.Kind == "invariant":
			if !in.covered(k) {
				out = append(out, fmt.Sprintf("%s: no test that passed wrote the log line %q", at, coversPrefix+k.Kind+" "+k.Name))
			}
			continue
		case slices.Contains(boundKinds, k.Kind):
			if !in.bound(k, overBound) {
				out = append(out, fmt.Sprintf("%s: is not in the implementation: no conformance test that passed wrote the log line %q, which shows that a value beyond the bound fails", at, coversPrefix+k.Kind+"/"+overBound+" "+k.Name))
			}
			if !in.bound(k, atBound) {
				out = append(out, fmt.Sprintf("%s: no conformance test that passed wrote the log line %q, which shows that a value at the bound passes", at, coversPrefix+k.Kind+"/"+atBound+" "+k.Name))
			}
			continue
		}
		if !in.Impl.supported[k.Kind] {
			out = append(out, fmt.Sprintf("%s: the check cannot find an item of the kind %q in the implementation", at, k.Kind))
			continue
		}
		if _, ok := in.Impl.unresolved[k]; ok {
			continue
		}
		// No code uses an exit code that the Go runtime sets.
		if !in.Impl.used[k] && !slices.Contains(it.Attrs, lists.GoRuntime) {
			out = append(out, fmt.Sprintf("%s: is not in the implementation: %s", at, notUsed(k)))
		}
		if !in.covered(k) {
			out = append(out, fmt.Sprintf("%s: no conformance test that passed wrote the log line %q", at, coversPrefix+k.Kind+" "+k.Name))
		}
	}
	if in.Results != nil {
		for _, c := range in.Results.claims {
			if _, ok := where[c.key]; !ok {
				out = append(out, fmt.Sprintf("%s covers %s, and no list has that item", c.test, c.key))
			}
		}
	}
	return append(out, in.Impl.Reverse...)
}

// notUsed says what the check did not find in the code for an item that
// the implementation does not have.
func notUsed(k Key) string {
	switch k.Kind {
	case "statement", "type", "operator":
		return "no non-generated code under cmd/ or internal/ outside the parser uses the identifier of the parser for it"
	case "metadata_value":
		field, value, _ := strings.Cut(k.Name, "=")
		return fmt.Sprintf("no call of non-generated code under cmd/ or internal/ gets both the generated identifier of the field %s and the constant %q", field, value)
	}
	return "no non-generated code under cmd/ or internal/ uses it"
}

// covered tells whether a passing test covers the item. A test covers a
// service also when it covers one of its RPCs. It covers a message also when
// it covers an RPC whose request or response is the message, or a field of
// the message.
func (in Input) covered(k Key) bool {
	if in.Results == nil {
		return false
	}
	if in.Results.covered[k] {
		return true
	}
	switch k.Kind {
	case "service", "message":
		for c := range in.Results.covered {
			if in.partOf(c, k) {
				return true
			}
		}
	}
	return false
}

// partOf tells whether covering the item c also covers the service or the
// message k.
func (in Input) partOf(c, k Key) bool {
	switch {
	case k.Kind == "service" && c.Kind == "rpc":
		service, _, _ := strings.Cut(c.Name, ".")
		return service == k.Name
	case k.Kind == "message" && c.Kind == "field":
		msg, _, _ := cutLast(c.Name)
		return msg == k.Name
	case k.Kind == "message" && c.Kind == "rpc":
		for _, it := range in.Items {
			if it.Kind != "rpc" || it.Name != c.Name {
				continue
			}
			for _, at := range it.Attrs {
				if (at.Key == "request" || at.Key == "response") && strings.TrimPrefix(at.Value, "stream ") == k.Name {
					return true
				}
			}
		}
	}
	return false
}

// bound tells whether a passing conformance test covers the boundary value b
// of the bound k.
func (in Input) bound(k Key, b string) bool {
	return in.Results != nil && in.Results.bounds[k][b]
}
