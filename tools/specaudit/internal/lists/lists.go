// Package lists extracts the items of the lists that the design documents
// keep, such as the error reasons, the log events, and the metrics.
//
// The plan of the implementation names each list and links to the places
// where the documents write it. This package reads that table, and runs the
// extractor that the locations table below gives for each link. The
// extractor of a list whose items are in a definition file reads that file.
// Each list
// item becomes an Item with a kind, a name, and attributes. A check of the
// items against the implementation and the tests reads the result of Extract,
// so it needs no change here.
package lists

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/jinford/osmiadb/tools/specaudit/internal/mdoc"
)

// Attr is one attribute of an item.
type Attr struct {
	Key   string
	Value string
}

// Item is one item of a list.
type Item struct {
	Kind  string
	Name  string
	Attrs []Attr
	// File and Line give the place where the item is first written.
	File string
	Line int
}

// List is one list and its items.
type List struct {
	// Name is the name of the list, as the table of lists writes it.
	Name  string
	Items []Item
}

// The table of lists is in this document, under the heading with this
// anchor. Its first column names a list, and its second column links to the
// places that write the list.
const (
	tableDoc    = "docs/roadmap.ja.md"
	tableAnchor = "一覧の項目"
)

// Extract reads the table of lists and extracts the items of every list. It
// fails when the table links to a place that has no extractor, when an
// extractor is not used, when a linked place does not exist, or when an
// extractor finds no item of a kind that it declares.
func Extract(root string) ([]List, error) {
	docs := &docSet{root: root, docs: map[string]*mdoc.Doc{}}
	rows, err := readTable(docs)
	if err != nil {
		return nil, err
	}
	var errs []error
	used := map[string]bool{}
	var out []List
	for _, row := range rows {
		list := List{Name: row.name}
		for _, link := range row.links {
			used[link] = true
			loc, ok := locationFor(link)
			if !ok {
				errs = append(errs, fmt.Errorf("list %q links to %s, and no extractor reads that place", row.name, link))
				continue
			}
			items, err := loc.extract(docs, link)
			if err != nil {
				errs = append(errs, fmt.Errorf("list %q at %s: %w", row.name, link, err))
				continue
			}
			list.Items = append(list.Items, items...)
		}
		list.Items = merge(list.Items)
		out = append(out, list)
	}
	for _, loc := range locations {
		if !used[loc.link] {
			errs = append(errs, fmt.Errorf("the extractor for %s is not used, because the table of lists does not link to that place", loc.link))
		}
	}
	if len(errs) > 0 {
		return nil, errors.Join(errs...)
	}
	return out, nil
}

type tableRow struct {
	name  string
	links []string
}

// readTable reads the names and the links of the table of lists. A link is
// written relative to the directory of the documents.
func readTable(docs *docSet) ([]tableRow, error) {
	doc, err := docs.load(tableDoc)
	if err != nil {
		return nil, err
	}
	blocks, ok := doc.Section(tableAnchor)
	if !ok {
		return nil, fmt.Errorf("%s has no heading with the anchor %q, so the table of lists cannot be read", tableDoc, tableAnchor)
	}
	for _, b := range blocks {
		if b.Kind != mdoc.Table || len(b.Header) < 2 {
			continue
		}
		var rows []tableRow
		for _, r := range b.Rows {
			if len(r.Cells) < 2 {
				continue
			}
			row := tableRow{name: r.Cells[0].Plain()}
			for _, dest := range r.Cells[1].Links() {
				file, anchor, ok := mdoc.ResolveLink(tableDoc, dest)
				if !ok || !strings.HasPrefix(file, "docs/") {
					return nil, fmt.Errorf("%s:%d: list %q links to %q, which is not a document", tableDoc, r.Line, row.name, dest)
				}
				link := strings.TrimPrefix(file, "docs/")
				if anchor != "" {
					link += "#" + anchor
				}
				row.links = append(row.links, link)
			}
			if len(row.links) == 0 {
				return nil, fmt.Errorf("%s:%d: list %q links to no place", tableDoc, r.Line, row.name)
			}
			rows = append(rows, row)
		}
		if len(rows) == 0 {
			return nil, fmt.Errorf("%s:%d: the table of lists has no row", tableDoc, b.Line)
		}
		return rows, nil
	}
	return nil, fmt.Errorf("%s has no table under the heading with the anchor %q", tableDoc, tableAnchor)
}

func locationFor(link string) (location, bool) {
	for _, loc := range locations {
		if loc.link == link {
			return loc, true
		}
	}
	return location{}, false
}

// merge joins the items with the same kind and name. The joined item keeps
// the place of the first one, and every distinct attribute of all of them.
func merge(items []Item) []Item {
	var out []Item
	index := map[[2]string]int{}
	for _, it := range items {
		key := [2]string{it.Kind, it.Name}
		i, ok := index[key]
		if !ok {
			index[key] = len(out)
			out = append(out, it)
			continue
		}
		for _, a := range it.Attrs {
			if !slices.Contains(out[i].Attrs, a) {
				out[i].Attrs = append(out[i].Attrs, a)
			}
		}
	}
	return out
}

type docSet struct {
	root string
	docs map[string]*mdoc.Doc
}

// place returns the document and the blocks of a place that the table of
// lists links to.
func (s *docSet) place(link string) (*mdoc.Doc, []mdoc.Block, error) {
	file, anchor, _ := strings.Cut(link, "#")
	doc, err := s.load("docs/" + file)
	if err != nil {
		return nil, nil, err
	}
	blocks, ok := doc.Section(anchor)
	if !ok {
		return nil, nil, fmt.Errorf("%s has no heading with the anchor %q", doc.Path, anchor)
	}
	return doc, blocks, nil
}

func (s *docSet) section(link string) ([]mdoc.Block, error) {
	_, blocks, err := s.place(link)
	return blocks, err
}

func (s *docSet) load(rel string) (*mdoc.Doc, error) {
	if d, ok := s.docs[rel]; ok {
		return d, nil
	}
	d, err := mdoc.Load(s.root, rel)
	if err != nil {
		return nil, err
	}
	s.docs[rel] = d
	return d, nil
}
