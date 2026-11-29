// Package coverage checks the list items against the implementation and the
// conformance tests.
//
// An item is in the implementation when non-generated, non-test Go code
// under cmd/ or internal/ uses the generated identifier of the item. An RPC
// is in the implementation when a type of that code implements the handler
// interface of its service with its own method, and not with the method of
// the embedded Unimplemented handler. An endpoint that is a path is in the
// implementation when a string constant of that code is the path, or ends
// with a space and the path, as a pattern of http.ServeMux does.
//
// An item is in a conformance test when a conformance test that passed wrote
// the log line "covers <kind> <name>" in the output of "go test -json".
//
// The scope says from which milestone each item is checked. The check also
// looks in the other direction: for code that can return a reason, a log
// line at info or higher, or an RPC field that no list has.
package coverage

import (
	"fmt"

	"github.com/jinford/osmiadb/tools/specaudit/internal/lists"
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
		if !in.Impl.supported[k.Kind] {
			out = append(out, fmt.Sprintf("%s: the check cannot find an item of the kind %q in the implementation", at, k.Kind))
			continue
		}
		if _, ok := in.Impl.unresolved[k]; ok {
			continue
		}
		if !in.Impl.used[k] {
			out = append(out, fmt.Sprintf("%s: is not in the implementation: no non-generated code under cmd/ or internal/ uses it", at))
		}
		if in.Results == nil || !in.Results.covered[k] {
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
