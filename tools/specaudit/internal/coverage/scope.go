package coverage

import (
	"bytes"
	"errors"
	"fmt"
	"io"

	"github.com/pelletier/go-toml/v2"
)

// Key names one list item by its kind and its name.
type Key struct {
	Kind string
	Name string
}

func (k Key) String() string { return k.Kind + " " + k.Name }

// Scope gives the milestone from which each list item is checked. An item
// that the scope does not name is not checked.
type Scope struct {
	entries []scopeEntry
}

type scopeEntry struct {
	key       Key
	milestone int
}

// scopeTOML is the form of the scope file.
type scopeTOML struct {
	Item []struct {
		Kind      string `toml:"kind"`
		Name      string `toml:"name"`
		Milestone *int   `toml:"milestone"`
	} `toml:"item"`
}

// ReadScope reads a scope file. The file has one [[item]] table for each
// item, with the keys kind, name, and milestone:
//
//	[[item]]
//	kind = "rpc"
//	name = "DatabaseService.GetServerInfo"
//	milestone = 1
//
// It fails on an unknown key, on an item without a kind, a name, or a
// milestone, on a milestone less than 1, and on an item that it names twice.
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
		case it.Milestone == nil:
			return nil, fmt.Errorf("item %d (%s %s) has no milestone", n, it.Kind, it.Name)
		case *it.Milestone < 1:
			return nil, fmt.Errorf("item %d (%s %s) has the milestone %d, and the first milestone that builds a feature is 1", n, it.Kind, it.Name, *it.Milestone)
		}
		k := Key{it.Kind, it.Name}
		if seen[k] {
			return nil, fmt.Errorf("item %d names %s, which an earlier item also names", n, k)
		}
		seen[k] = true
		s.entries = append(s.entries, scopeEntry{k, *it.Milestone})
	}
	return s, nil
}

// upTo returns the items that are checked at milestone n, in the order of
// the scope.
func (s *Scope) upTo(n int) []Key {
	if s == nil {
		return nil
	}
	var out []Key
	for _, e := range s.entries {
		if e.milestone <= n {
			out = append(out, e.key)
		}
	}
	return out
}

// keys returns every item that the scope names.
func (s *Scope) keys() []Key {
	if s == nil {
		return nil
	}
	out := make([]Key, len(s.entries))
	for i, e := range s.entries {
		out[i] = e.key
	}
	return out
}

// Count returns the number of items that are checked at milestone n.
func (s *Scope) Count(n int) int { return len(s.upTo(n)) }
