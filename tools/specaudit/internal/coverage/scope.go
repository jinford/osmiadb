package coverage

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"github.com/pelletier/go-toml/v2"

	"github.com/jinford/osmiadb/tools/specaudit/internal/lists"
)

// ScopePath is the slash-separated path of the scope file, relative to the
// root of the repository.
const ScopePath = "spec/lists.toml"

// scopeHeader is the comment at the start of the scope file.
const scopeHeader = `# The milestone from which each list item is checked. "go run ./tools/specaudit
# write" writes this file from the lists, and keeps the milestone of each item
# whose kind and name did not change.
#
# Edit only the milestones. Add "milestone = N" to an item to check it from
# milestone N. An item without a milestone is not checked.

`

// Key names one list item by its kind and its name.
type Key struct {
	Kind string
	Name string
}

func (k Key) String() string { return k.Kind + " " + k.Name }

// Scope gives the milestone from which each list item is checked. An item
// that the scope does not name, or names without a milestone, is not checked.
type Scope struct {
	entries []ScopeEntry
}

// ScopeEntry is one item of the scope. Milestone is 0 when the item has no
// milestone.
type ScopeEntry struct {
	Key       Key
	Milestone int
}

// scopeTOML is the form of the scope file.
type scopeTOML struct {
	Item []scopeItemTOML `toml:"item"`
}

type scopeItemTOML struct {
	Kind      string `toml:"kind"`
	Name      string `toml:"name"`
	Milestone *int   `toml:"milestone,omitempty"`
}

// ReadScope reads a scope file. The file has one [[item]] table for each
// item, with the keys kind and name, and the key milestone when the item is
// checked:
//
//	[[item]]
//	kind = "rpc"
//	name = "DatabaseService.GetServerInfo"
//	milestone = 1
//
// It fails on an unknown key, on an item without a kind or a name, on a
// milestone less than 1, and on an item that it names twice.
func ReadScope(r io.Reader) (*Scope, error) {
	data, err := io.ReadAll(r)
	if err != nil {
		return nil, err
	}
	var f scopeTOML
	dec := toml.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		var strict *toml.StrictMissingError
		if errors.As(err, &strict) {
			return nil, fmt.Errorf("unknown key: %s", strict.String())
		}
		return nil, err
	}
	s := &Scope{}
	seen := map[Key]bool{}
	for i, it := range f.Item {
		n := i + 1
		switch {
		case it.Kind == "":
			return nil, fmt.Errorf("item %d has no kind", n)
		case it.Name == "":
			return nil, fmt.Errorf("item %d (%s) has no name", n, it.Kind)
		case it.Milestone != nil && *it.Milestone < 1:
			return nil, fmt.Errorf("item %d (%s %s) has the milestone %d, and the first milestone that builds a feature is 1", n, it.Kind, it.Name, *it.Milestone)
		}
		k := Key{it.Kind, it.Name}
		if seen[k] {
			return nil, fmt.Errorf("item %d names %s, which an earlier item also names", n, k)
		}
		seen[k] = true
		e := ScopeEntry{Key: k}
		if it.Milestone != nil {
			e.Milestone = *it.Milestone
		}
		s.entries = append(s.entries, e)
	}
	return s, nil
}

// BuildScope returns the scope with one entry for each distinct item, in the
// order of the items. Each entry keeps the milestone that old gives to the
// same kind and name. dropped holds the entries of old that have a milestone
// and name no item.
func BuildScope(items []lists.Item, old *Scope) (merged *Scope, dropped []ScopeEntry) {
	milestones := map[Key]int{}
	if old != nil {
		for _, e := range old.entries {
			milestones[e.Key] = e.Milestone
		}
	}
	merged = &Scope{}
	seen := map[Key]bool{}
	for _, it := range items {
		k := Key{it.Kind, it.Name}
		if seen[k] {
			continue
		}
		seen[k] = true
		merged.entries = append(merged.entries, ScopeEntry{Key: k, Milestone: milestones[k]})
	}
	if old != nil {
		for _, e := range old.entries {
			if !seen[e.Key] && e.Milestone > 0 {
				dropped = append(dropped, e)
			}
		}
	}
	return merged, dropped
}

// Encode returns the scope file for the scope.
func (s *Scope) Encode() ([]byte, error) {
	f := scopeTOML{Item: make([]scopeItemTOML, 0, len(s.entries))}
	for _, e := range s.entries {
		t := scopeItemTOML{Kind: e.Key.Kind, Name: e.Key.Name}
		if e.Milestone > 0 {
			m := e.Milestone
			t.Milestone = &m
		}
		f.Item = append(f.Item, t)
	}
	var b bytes.Buffer
	b.WriteString(scopeHeader)
	enc := toml.NewEncoder(&b)
	enc.SetIndentTables(false)
	if err := enc.Encode(f); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// Entries returns the entries of the scope, in the order of the file.
func (s *Scope) Entries() []ScopeEntry {
	if s == nil {
		return nil
	}
	return s.entries
}

// upTo returns the items that are checked at milestone n, in the order of
// the scope.
func (s *Scope) upTo(n int) []Key {
	var out []Key
	for _, e := range s.Entries() {
		if e.Milestone > 0 && e.Milestone <= n {
			out = append(out, e.Key)
		}
	}
	return out
}

// keys returns every item that the scope names.
func (s *Scope) keys() []Key {
	var out []Key
	for _, e := range s.Entries() {
		out = append(out, e.Key)
	}
	return out
}

// Count returns the number of items that are checked at milestone n.
func (s *Scope) Count(n int) int { return len(s.upTo(n)) }
