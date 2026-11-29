package ledger

import (
	"fmt"
	"slices"
	"strings"

	"github.com/jinford/osmiadb/tools/specaudit/internal/mdoc"
)

// The plan of the implementation gives each milestone a heading that starts
// with milestonePrefix and the number. Under it, a paragraph with the text
// buildHeading starts the list of what the milestone builds. The sections
// that this list links to are the scope of the milestone.
const (
	planDoc         = "docs/roadmap.ja.md"
	milestonePrefix = "Milestone %d："
	buildHeading    = "作るもの"
)

// referenceMarker is the first paragraph of a section that only explains
// how the design is built today. Such a section is never in a scope.
const referenceMarker = "位置づけ：参考"

// Scope is the set of sections that a milestone covers.
type Scope struct {
	include []sectionRef
	exclude []sectionRef
}

type sectionRef struct {
	file string
	// path holds the headings of the section. An empty path is the whole
	// file.
	path []string
}

func (r sectionRef) contains(it Item) bool {
	return r.file == it.File && len(it.Section) >= len(r.path) && slices.Equal(it.Section[:len(r.path)], r.path)
}

// Contains reports whether the item is in the scope.
func (s Scope) Contains(it Item) bool {
	if slices.ContainsFunc(s.exclude, func(r sectionRef) bool { return r.contains(it) }) {
		return false
	}
	return slices.ContainsFunc(s.include, func(r sectionRef) bool { return r.contains(it) })
}

// MilestoneScope reads the sections that the list of what milestone n builds
// links to. A link to a file that is not a design document, such as a link
// to a section of the plan itself, adds nothing. A milestone that builds
// nothing has an empty scope.
func MilestoneScope(root string, n int) (Scope, error) {
	plan, err := mdoc.Load(root, planDoc)
	if err != nil {
		return Scope{}, err
	}
	blocks, err := milestoneSection(plan, n)
	if err != nil {
		return Scope{}, err
	}
	design, err := Documents(root)
	if err != nil {
		return Scope{}, err
	}
	docs := map[string]*mdoc.Doc{}
	var s Scope
	for _, link := range buildLinks(blocks) {
		file, anchor, ok := mdoc.ResolveLink(planDoc, link.dest)
		if !ok || !slices.Contains(design, file) {
			continue
		}
		doc, ok := docs[file]
		if !ok {
			doc, err = mdoc.Load(root, file)
			if err != nil {
				return Scope{}, err
			}
			docs[file] = doc
			s.exclude = append(s.exclude, referenceSections(doc)...)
		}
		ref := sectionRef{file: file}
		if anchor != "" {
			h, ok := doc.Heading(anchor)
			if !ok {
				return Scope{}, fmt.Errorf("%s:%d: milestone %d links to %q, and %s has no heading with the anchor %q", planDoc, link.line, n, link.dest, file, anchor)
			}
			ref.path = h.Section
		}
		s.include = append(s.include, ref)
	}
	return s, nil
}

// milestoneSection returns the blocks under the heading of milestone n.
func milestoneSection(plan *mdoc.Doc, n int) ([]mdoc.Block, error) {
	prefix := fmt.Sprintf(milestonePrefix, n)
	for _, b := range plan.Blocks {
		if b.Kind == mdoc.Heading && strings.HasPrefix(b.Text.Bare(), prefix) {
			blocks, _ := plan.Section(b.Anchor)
			return blocks, nil
		}
	}
	return nil, fmt.Errorf("%s has no heading that starts with %q, so milestone %d has no scope", planDoc, prefix, n)
}

type link struct {
	dest string
	line int
}

// buildLinks returns the links of the list items that follow the paragraph
// that starts the list of what the milestone builds.
func buildLinks(blocks []mdoc.Block) []link {
	var out []link
	for i, b := range blocks {
		if b.Kind != mdoc.Paragraph || b.Text.Bare() != buildHeading {
			continue
		}
		for _, item := range blocks[i+1:] {
			if item.Kind != mdoc.ListItem {
				break
			}
			for _, dest := range item.Text.Links() {
				out = append(out, link{dest, item.Line})
			}
		}
	}
	return out
}

// referenceSections returns the sections of a document whose first block is
// the paragraph that marks a reference section.
func referenceSections(doc *mdoc.Doc) []sectionRef {
	var out []sectionRef
	for i, b := range doc.Blocks {
		if b.Kind != mdoc.Heading || i+1 >= len(doc.Blocks) {
			continue
		}
		next := doc.Blocks[i+1]
		if next.Kind == mdoc.Paragraph && next.Text.Bare() == referenceMarker {
			out = append(out, sectionRef{file: doc.Path, path: b.Section})
		}
	}
	return out
}
