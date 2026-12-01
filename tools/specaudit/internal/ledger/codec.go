package ledger

import (
	"bytes"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/pelletier/go-toml/v2"
)

// header is the comment at the start of the ledger file.
const header = `# The rule ledger. "go run ./tools/specaudit write" writes this file from the
# design documents, and keeps the mark of each item whose text did not change.
#
# Edit only the marks. An item has no mark, or exactly one of these keys:
#   test = ["<import path>.<TestName>", ...]  conformance tests check the item, or
#                                            tools/defgen tests check a rule on the
#                                            content of a definition file
#   invariant = "TX-1"                       the verification harness checks it
#   later = 3                                a later milestone builds its feature
#   not_a_rule = "reason"                    "reason", "example", "pointer", "label",
#                                            "reference", or "non_guarantee"

`

// fileTOML is the form of the ledger file.
type fileTOML struct {
	Item []itemTOML `toml:"item"`
}

// itemTOML is the form of one item in the ledger file. The mark keys are
// pointers, so that a key with an empty value is told apart from a missing
// key.
type itemTOML struct {
	File      string    `toml:"file"`
	Section   []string  `toml:"section"`
	Kind      string    `toml:"kind"`
	Hash      string    `toml:"hash"`
	Test      *[]string `toml:"test,omitempty"`
	Invariant *string   `toml:"invariant,omitempty"`
	Later     *int      `toml:"later,omitempty"`
	NotARule  *string   `toml:"not_a_rule,omitempty"`
	Text      string    `toml:"text"`
}

// Encode returns the ledger file for the items.
func Encode(items []Item) ([]byte, error) {
	f := fileTOML{Item: make([]itemTOML, 0, len(items))}
	for _, it := range items {
		t := itemTOML{File: it.File, Section: it.Section, Kind: string(it.Kind), Hash: it.Hash, Text: it.Text}
		switch m := it.Mark.(type) {
		case nil:
		case TestMark:
			var ids []string
			for _, id := range m.ids {
				ids = append(ids, id.String())
			}
			t.Test = &ids
		case InvariantMark:
			t.Invariant = &m.id
		case LaterMark:
			t.Later = &m.milestone
		case NotARuleMark:
			why := string(m.why)
			t.NotARule = &why
		default:
			return nil, fmt.Errorf("item at %s has a mark of type %T, which the ledger file cannot hold", it.Where(), it.Mark)
		}
		f.Item = append(f.Item, t)
	}
	var b bytes.Buffer
	b.WriteString(header)
	enc := toml.NewEncoder(&b)
	enc.SetIndentTables(false)
	if err := enc.Encode(f); err != nil {
		return nil, err
	}
	return b.Bytes(), nil
}

// Decode reads a ledger file. It fails on an unknown key, on a value of the
// wrong type, on an item with more than one mark, and on a mark whose
// payload is not valid.
func Decode(data []byte) ([]Item, error) {
	var f fileTOML
	dec := toml.NewDecoder(bytes.NewReader(data))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&f); err != nil {
		var strict *toml.StrictMissingError
		if errors.As(err, &strict) {
			var errs []error
			for _, e := range strict.Errors {
				row, col := e.Position()
				errs = append(errs, fmt.Errorf("line %d, column %d: unknown key %s", row, col, strings.Join(e.Key(), ".")))
			}
			return nil, errors.Join(errs...)
		}
		var de *toml.DecodeError
		if errors.As(err, &de) {
			row, col := de.Position()
			if k := de.Key(); len(k) > 0 {
				return nil, fmt.Errorf("line %d, column %d: key %s: %s", row, col, strings.Join(k, "."), de.Error())
			}
			return nil, fmt.Errorf("line %d, column %d: %s", row, col, de.Error())
		}
		return nil, err
	}
	var items []Item
	var errs []error
	for i, t := range f.Item {
		it, err := t.item()
		if err != nil {
			errs = append(errs, fmt.Errorf("item %d (%s > %v): %w", i+1, t.File, t.Section, err))
			continue
		}
		items = append(items, it)
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return items, nil
}

func (t itemTOML) item() (Item, error) {
	it := Item{File: t.File, Section: t.Section, Kind: Kind(t.Kind), Hash: t.Hash, Text: t.Text}
	if t.File == "" || t.Hash == "" || t.Text == "" {
		return Item{}, errors.New("the item needs file, hash, and text")
	}
	if !slices.Contains(kinds, it.Kind) {
		return Item{}, fmt.Errorf("kind %q is not one of %s", t.Kind, joinQuoted(kinds))
	}
	present := 0
	for _, p := range []bool{t.Test != nil, t.Invariant != nil, t.Later != nil, t.NotARule != nil} {
		if p {
			present++
		}
	}
	if present > 1 {
		return Item{}, fmt.Errorf("the item has %d marks, and an item may have only one", present)
	}
	mark, err := t.mark()
	if err != nil {
		return Item{}, err
	}
	it.Mark = mark
	return it, nil
}

// mark returns the one mark that the item has, or nil.
func (t itemTOML) mark() (Mark, error) {
	switch {
	case t.Test != nil:
		var ids []TestID
		for _, s := range *t.Test {
			id, err := ParseTestID(s)
			if err != nil {
				return nil, err
			}
			ids = append(ids, id)
		}
		m, err := NewTestMark(ids)
		if err != nil {
			return nil, err
		}
		return m, nil
	case t.Invariant != nil:
		m, err := NewInvariantMark(*t.Invariant)
		if err != nil {
			return nil, err
		}
		return m, nil
	case t.Later != nil:
		m, err := NewLaterMark(*t.Later)
		if err != nil {
			return nil, err
		}
		return m, nil
	case t.NotARule != nil:
		m, err := NewNotARuleMark(*t.NotARule)
		if err != nil {
			return nil, err
		}
		return m, nil
	}
	return nil, nil
}
