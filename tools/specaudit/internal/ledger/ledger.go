// Package ledger builds the rule ledger from the design documents, keeps the
// marks of its items, and judges whether the marks complete a milestone.
//
// Every paragraph, list item, and table row of a design document is one item.
// An item is identified by its file, the headings above it, and the hash of
// its text. When the text of an item changes, the item gets a new hash, and
// its old mark no longer applies. The rows of a generated range are not
// items, because the definition files are their specification.
package ledger

import (
	"crypto/sha256"
	"encoding/hex"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jinford/osmiadb/tools/specaudit/internal/mdoc"
)

// Path is the slash-separated path of the ledger file, relative to the root
// of the repository.
const Path = "spec/ledger.toml"

// Kind is the kind of block that an item comes from.
type Kind string

// The kinds of items.
const (
	Paragraph Kind = "paragraph"
	ListItem  Kind = "list_item"
	TableRow  Kind = "table_row"
)

var kinds = []Kind{Paragraph, ListItem, TableRow}

// Item is one item of the ledger.
type Item struct {
	// File is the slash-separated path of the document, relative to the root
	// of the repository.
	File string
	// Section holds the headings above the item, from the top level down.
	Section []string
	Kind    Kind
	// Hash is the short hash of Text.
	Hash string
	// Text is the normalized text of the item. The cells of a table row are
	// joined with " | ".
	Text string
	// Mark is the mark of the item, or nil.
	Mark Mark
}

// Where returns the file and the headings of the item, for messages.
func (it Item) Where() string {
	return it.File + " > " + strings.Join(it.Section, " > ")
}

// Excerpt returns the start of the text of the item, for messages.
func (it Item) Excerpt() string {
	const max = 60
	r := []rune(it.Text)
	if len(r) <= max {
		return it.Text
	}
	return string(r[:max]) + "…"
}

// Hash returns the short hash of a normalized text.
func Hash(text string) string {
	sum := sha256.Sum256([]byte(text))
	return hex.EncodeToString(sum[:6])
}

// The design documents are the Japanese documents in these directories,
// except the map of the documents and the plan of the implementation. These
// two define no behavior of the database, so they hold no rule.
var (
	documentGlobs      = []string{"docs/*.ja.md", "docs/design/*.ja.md"}
	notDesignDocuments = []string{"docs/README.ja.md", "docs/roadmap.ja.md"}
)

// Documents returns the slash-separated paths of the design documents under
// root, in sorted order.
func Documents(root string) ([]string, error) {
	var out []string
	for _, g := range documentGlobs {
		matches, err := filepath.Glob(filepath.Join(root, filepath.FromSlash(g)))
		if err != nil {
			return nil, err
		}
		for _, m := range matches {
			rel, err := filepath.Rel(root, m)
			if err != nil {
				return nil, err
			}
			rel = filepath.ToSlash(rel)
			if !slices.Contains(notDesignDocuments, rel) {
				out = append(out, rel)
			}
		}
	}
	slices.Sort(out)
	return out, nil
}

// Build reads the design documents under root and returns their items, with
// no marks.
func Build(root string) ([]Item, error) {
	files, err := Documents(root)
	if err != nil {
		return nil, err
	}
	var out []Item
	for _, f := range files {
		doc, err := mdoc.Load(root, f)
		if err != nil {
			return nil, err
		}
		out = append(out, Items(doc)...)
	}
	return out, nil
}

// Items returns the items of one document.
func Items(doc *mdoc.Doc) []Item {
	var out []Item
	add := func(section []string, kind Kind, text string) {
		if text == "" {
			return
		}
		out = append(out, Item{File: doc.Path, Section: section, Kind: kind, Hash: Hash(text), Text: text})
	}
	for _, b := range doc.Blocks {
		switch b.Kind {
		case mdoc.Paragraph:
			if !b.Generated {
				add(b.Section, Paragraph, b.Text.Plain())
			}
		case mdoc.ListItem:
			if !b.Generated {
				add(b.Section, ListItem, b.Text.Plain())
			}
		case mdoc.Table:
			for _, r := range b.Rows {
				if r.Generated {
					continue
				}
				var cells []string
				for _, c := range r.Cells {
					cells = append(cells, c.Plain())
				}
				add(b.Section, TableRow, strings.Join(cells, " | "))
			}
		case mdoc.Heading, mdoc.Code:
			// A heading names a section, and a code block shows syntax or an
			// example. Neither is an item.
		}
	}
	return out
}

// key identifies an item: its file, its headings, and the hash of its text.
type key struct {
	file, section, hash string
}

func keyOf(it Item) key {
	return key{it.File, strings.Join(it.Section, "\x00"), it.Hash}
}

// Carry gives each fresh item the mark of the old item with the same key.
// When several items have the same key, the marks go to them in order. It
// returns the fresh items with their marks, and the old items whose marks
// found no fresh item.
func Carry(fresh, old []Item) (merged, dropped []Item) {
	waiting := map[key][]int{}
	for i, it := range old {
		k := keyOf(it)
		waiting[k] = append(waiting[k], i)
	}
	matched := make([]bool, len(old))
	merged = slices.Clone(fresh)
	for i := range merged {
		k := keyOf(merged[i])
		if q := waiting[k]; len(q) > 0 {
			merged[i].Mark = old[q[0]].Mark
			matched[q[0]] = true
			waiting[k] = q[1:]
		}
	}
	for i, it := range old {
		if !matched[i] && it.Mark != nil {
			dropped = append(dropped, it)
		}
	}
	return merged, dropped
}
