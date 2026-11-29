// Package mdoc reads a Markdown document into a flat sequence of blocks.
// Each block knows the headings above it, its line, and whether it is inside
// a generated range.
package mdoc

import (
	"bytes"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"unicode"

	"github.com/yuin/goldmark"
	"github.com/yuin/goldmark/ast"
	"github.com/yuin/goldmark/extension"
	east "github.com/yuin/goldmark/extension/ast"
	"github.com/yuin/goldmark/text"
)

// Kind is the kind of a block.
type Kind int

// The kinds of blocks. A table is one block that holds all of its rows.
const (
	Heading Kind = iota + 1
	Paragraph
	ListItem
	Table
	Code
)

// Inline is one piece of the text of a block.
type Inline struct {
	// Text is the text of the piece. For a code span, it is the code without
	// the backticks.
	Text string
	// Code is true when the piece is a code span.
	Code bool
	// Link is the destination of the link that holds the piece, or "".
	Link string
}

// Text is the inline content of a block.
type Text []Inline

// Plain returns the text with each code span in backticks, and with each run
// of white space replaced by one space.
func (t Text) Plain() string {
	var b strings.Builder
	for _, in := range t {
		if in.Code {
			b.WriteString("`" + in.Text + "`")
		} else {
			b.WriteString(in.Text)
		}
	}
	return normalizeSpace(b.String())
}

// Bare returns the text with the code spans written without backticks, and
// with each run of white space replaced by one space.
func (t Text) Bare() string {
	var b strings.Builder
	for _, in := range t {
		b.WriteString(in.Text)
	}
	return normalizeSpace(b.String())
}

// CodeSpans returns the code spans in order.
func (t Text) CodeSpans() []string {
	var out []string
	for _, in := range t {
		if in.Code {
			out = append(out, normalizeSpace(in.Text))
		}
	}
	return out
}

// Links returns the distinct link destinations in order.
func (t Text) Links() []string {
	var out []string
	for _, in := range t {
		if in.Link != "" && (len(out) == 0 || out[len(out)-1] != in.Link) {
			out = append(out, in.Link)
		}
	}
	return out
}

// Row is one body row of a table.
type Row struct {
	Cells     []Text
	Line      int
	Generated bool
}

// Block is one block of a document.
type Block struct {
	Kind Kind
	// Level is the level of a heading, or the depth of a list item, starting
	// at 1 for an item of a list that is not inside another list.
	Level int
	// Section holds the plain text of each heading above the block, from the
	// top level down. For a heading, it ends with the heading itself.
	Section []string
	// Anchor is the anchor that a link uses to point to a heading.
	Anchor string
	// Text is the text of a heading, a paragraph, or a list item. The text of
	// a list item does not include the items of a list inside it.
	Text Text
	// Header and Rows are the cells of a table.
	Header []Text
	Rows   []Row
	// Code and Info are the content and the info string of a code block.
	Code string
	Info string
	// Line is the line where the block starts, counting from 1.
	Line int
	// Generated is true when the block is inside a generated range.
	Generated bool
}

// Doc is a parsed document.
type Doc struct {
	// Path is the slash-separated path of the file, relative to the root
	// that it was loaded from.
	Path   string
	Blocks []Block
}

var markdown = goldmark.New(goldmark.WithExtensions(extension.Table))

// Load reads and parses the file at the slash-separated path rel under root.
func Load(root, rel string) (*Doc, error) {
	src, err := os.ReadFile(filepath.Join(root, filepath.FromSlash(rel)))
	if err != nil {
		return nil, err
	}
	return Parse(rel, src)
}

// Parse parses src as the document at the slash-separated path rel.
func Parse(rel string, src []byte) (*Doc, error) {
	root := markdown.Parser().Parse(text.NewReader(src))
	p := &parser{src: src, lines: lineStarts(src), slugs: map[string]int{}}
	ranges, err := p.generatedRanges(rel, root)
	if err != nil {
		return nil, err
	}
	p.ranges = ranges
	p.walk(root, 0)
	return &Doc{Path: rel, Blocks: p.blocks}, nil
}

// Section returns the blocks under the heading with the anchor, from the
// heading up to the next heading of the same or a higher level. An empty
// anchor selects the whole document. The second result is false when no
// heading has the anchor.
func (d *Doc) Section(anchor string) ([]Block, bool) {
	if anchor == "" {
		return d.Blocks, true
	}
	for i, b := range d.Blocks {
		if b.Kind != Heading || b.Anchor != anchor {
			continue
		}
		end := len(d.Blocks)
		for j := i + 1; j < len(d.Blocks); j++ {
			if d.Blocks[j].Kind == Heading && d.Blocks[j].Level <= b.Level {
				end = j
				break
			}
		}
		return d.Blocks[i:end], true
	}
	return nil, false
}

// Heading returns the heading with the anchor.
func (d *Doc) Heading(anchor string) (Block, bool) {
	for _, b := range d.Blocks {
		if b.Kind == Heading && b.Anchor == anchor {
			return b, true
		}
	}
	return Block{}, false
}

// ResolveLink splits a link destination written in the document at from into
// the slash-separated path of the target file and the anchor. It returns
// false for a link that leaves the files, such as a URL.
func ResolveLink(from, dest string) (file, anchor string, ok bool) {
	if dest == "" || strings.Contains(dest, "://") || strings.HasPrefix(dest, "mailto:") {
		return "", "", false
	}
	file, anchor, _ = strings.Cut(dest, "#")
	if file == "" {
		return from, anchor, true
	}
	return path.Clean(path.Join(path.Dir(from), file)), anchor, true
}

type span struct{ start, end int }

type parser struct {
	src    []byte
	lines  []int
	ranges []span
	blocks []Block
	stack  []string
	levels []int
	slugs  map[string]int
}

func lineStarts(src []byte) []int {
	starts := []int{0}
	for i, c := range src {
		if c == '\n' {
			starts = append(starts, i+1)
		}
	}
	return starts
}

func (p *parser) line(offset int) int {
	return sort.Search(len(p.lines), func(i int) bool { return p.lines[i] > offset })
}

func (p *parser) generated(offset int) bool {
	for _, r := range p.ranges {
		if offset >= r.start && offset < r.end {
			return true
		}
	}
	return false
}

var (
	commentPattern = regexp.MustCompile(`(?s)<!--(.*?)-->`)
	markerPattern  = regexp.MustCompile(`^defgen (begin|end): (\S+)$`)
)

// markerWord starts the text of every comment that marks a generated range.
const markerWord = "defgen"

// generatedRanges finds the HTML comments that mark the start and the end of
// a generated range: "<!-- defgen begin: <source> -->" and
// "<!-- defgen end: <source> -->", where <source> is the path of the
// definition file. The range runs from the start of the begin marker to the
// end of the end marker.
func (p *parser) generatedRanges(rel string, root ast.Node) ([]span, error) {
	var ranges []span
	open, openLine, openSource := -1, 0, ""
	err := ast.Walk(root, func(n ast.Node, entering bool) (ast.WalkStatus, error) {
		if !entering || n.Kind() != ast.KindHTMLBlock {
			return ast.WalkContinue, nil
		}
		lines := n.Lines()
		if lines.Len() == 0 {
			return ast.WalkContinue, nil
		}
		start := lines.At(0).Start
		end := lines.At(lines.Len() - 1).Stop
		var raw bytes.Buffer
		for i := range lines.Len() {
			seg := lines.At(i)
			raw.Write(seg.Value(p.src))
		}
		if hb, ok := n.(*ast.HTMLBlock); ok && hb.HasClosure() {
			end = hb.ClosureLine.Stop
			raw.Write(hb.ClosureLine.Value(p.src))
		}
		line := p.line(start)
		for _, m := range commentPattern.FindAllSubmatch(raw.Bytes(), -1) {
			body := strings.TrimSpace(string(m[1]))
			if !strings.HasPrefix(body, markerWord) {
				continue
			}
			mm := markerPattern.FindStringSubmatch(body)
			switch {
			case mm == nil:
				return ast.WalkStop, fmt.Errorf("%s:%d: comment %q starts with %q, and is not \"%s begin: <source>\" or \"%s end: <source>\"", rel, line, body, markerWord, markerWord, markerWord)
			case mm[1] == "begin" && open >= 0:
				return ast.WalkStop, fmt.Errorf("%s:%d: generated range begins inside the generated range that begins at line %d", rel, line, openLine)
			case mm[1] == "begin":
				open, openLine, openSource = start, line, mm[2]
			case open < 0:
				return ast.WalkStop, fmt.Errorf("%s:%d: generated range of %s ends without a begin marker", rel, line, mm[2])
			case mm[2] != openSource:
				return ast.WalkStop, fmt.Errorf("%s:%d: generated range of %s ends, and the range that begins at line %d is of %s", rel, line, mm[2], openLine, openSource)
			default:
				ranges = append(ranges, span{open, end})
				open = -1
			}
		}
		return ast.WalkContinue, nil
	})
	if err != nil {
		return nil, err
	}
	if open >= 0 {
		return nil, fmt.Errorf("%s:%d: generated range of %s has no end marker", rel, openLine, openSource)
	}
	return ranges, nil
}

func (p *parser) section() []string {
	return append([]string(nil), p.stack...)
}

func (p *parser) add(b Block, offset int) {
	b.Line = p.line(offset)
	b.Generated = p.generated(offset)
	if b.Kind != Heading {
		b.Section = p.section()
	}
	p.blocks = append(p.blocks, b)
}

// walk adds the blocks inside a container node. depth is the depth of the
// enclosing list items.
func (p *parser) walk(container ast.Node, depth int) {
	for n := container.FirstChild(); n != nil; n = n.NextSibling() {
		p.node(n, depth)
	}
}

// node adds the blocks of one node.
func (p *parser) node(n ast.Node, depth int) {
	switch n := n.(type) {
	case *ast.Heading:
		p.heading(n)
	case *ast.Paragraph, *ast.TextBlock:
		p.add(Block{Kind: Paragraph, Text: p.inline(n)}, p.offset(n))
	case *ast.List:
		for item := n.FirstChild(); item != nil; item = item.NextSibling() {
			p.listItem(item, depth+1)
		}
	case *ast.Blockquote:
		p.walk(n, depth)
	case *ast.FencedCodeBlock:
		info := ""
		if n.Info != nil {
			info = strings.TrimSpace(string(n.Info.Segment.Value(p.src)))
		}
		p.add(Block{Kind: Code, Code: p.content(n), Info: info}, p.offset(n))
	case *ast.CodeBlock:
		p.add(Block{Kind: Code, Code: p.content(n)}, p.offset(n))
	case *east.Table:
		p.table(n)
	}
}

func (p *parser) heading(n *ast.Heading) {
	t := p.inline(n)
	for len(p.levels) > 0 && p.levels[len(p.levels)-1] >= n.Level {
		p.levels = p.levels[:len(p.levels)-1]
		p.stack = p.stack[:len(p.stack)-1]
	}
	p.levels = append(p.levels, n.Level)
	p.stack = append(p.stack, t.Plain())
	slug := Slug(t.Bare())
	if k := p.slugs[slug]; k > 0 {
		p.slugs[slug] = k + 1
		slug = fmt.Sprintf("%s-%d", slug, k)
	} else {
		p.slugs[slug] = 1
	}
	p.add(Block{Kind: Heading, Level: n.Level, Section: p.section(), Anchor: slug, Text: t}, p.offset(n))
}

// listItem adds a list item, then the blocks inside it. The text of the item
// is the text of its paragraphs. A list inside the item adds its own items.
func (p *parser) listItem(item ast.Node, depth int) {
	var t Text
	var rest []ast.Node
	for c := item.FirstChild(); c != nil; c = c.NextSibling() {
		switch c.(type) {
		case *ast.Paragraph, *ast.TextBlock:
			if len(t) > 0 {
				t = append(t, Inline{Text: " "})
			}
			t = append(t, p.inline(c)...)
		default:
			rest = append(rest, c)
		}
	}
	p.add(Block{Kind: ListItem, Level: depth, Text: t}, p.offset(item))
	for _, c := range rest {
		p.node(c, depth)
	}
}

func (p *parser) table(n *east.Table) {
	b := Block{Kind: Table}
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		var cells []Text
		for cell := c.FirstChild(); cell != nil; cell = cell.NextSibling() {
			cells = append(cells, p.inline(cell))
		}
		switch c.(type) {
		case *east.TableHeader:
			b.Header = cells
		case *east.TableRow:
			off := p.offset(c)
			b.Rows = append(b.Rows, Row{Cells: cells, Line: p.line(off), Generated: p.generated(off)})
		}
	}
	p.add(b, p.offset(n))
}

// offset returns the byte offset where a node starts.
func (p *parser) offset(n ast.Node) int {
	if pos := n.Pos(); pos >= 0 {
		return pos
	}
	if n.Type() == ast.TypeBlock && n.Lines().Len() > 0 {
		return n.Lines().At(0).Start
	}
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		if off := p.offset(c); off >= 0 {
			return off
		}
	}
	return -1
}

func (p *parser) content(n ast.Node) string {
	var b strings.Builder
	lines := n.Lines()
	for i := range lines.Len() {
		seg := lines.At(i)
		b.Write(seg.Value(p.src))
	}
	return b.String()
}

// inline returns the inline content of a node.
func (p *parser) inline(n ast.Node) Text {
	var out Text
	p.collect(n, "", &out)
	return out
}

func (p *parser) collect(n ast.Node, link string, out *Text) {
	for c := n.FirstChild(); c != nil; c = c.NextSibling() {
		switch c := c.(type) {
		case *ast.Text:
			*out = append(*out, Inline{Text: string(c.Value(p.src)), Link: link})
			if c.SoftLineBreak() || c.HardLineBreak() {
				*out = append(*out, Inline{Text: " ", Link: link})
			}
		case *ast.String:
			*out = append(*out, Inline{Text: string(c.Value), Link: link})
		case *ast.CodeSpan:
			var b strings.Builder
			for t := c.FirstChild(); t != nil; t = t.NextSibling() {
				switch t := t.(type) {
				case *ast.Text:
					b.Write(t.Value(p.src))
				case *ast.String:
					b.Write(t.Value)
				}
			}
			*out = append(*out, Inline{Text: b.String(), Code: true, Link: link})
		case *ast.Link:
			p.collect(c, string(c.Destination), out)
		case *ast.AutoLink:
			*out = append(*out, Inline{Text: string(c.Label(p.src)), Link: string(c.URL(p.src))})
		case *ast.RawHTML:
			// Inline HTML, such as a comment, is not part of the text.
		default:
			p.collect(c, link, out)
		}
	}
}

func normalizeSpace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

// Slug returns the anchor that GitHub gives to a heading with the text s:
// the lowercase text without punctuation and symbols, with each space
// replaced by a hyphen.
func Slug(s string) string {
	var b strings.Builder
	for _, r := range strings.ToLower(s) {
		switch {
		case r == ' ':
			b.WriteByte('-')
		case r == '-' || r == '_' || unicode.IsLetter(r) || unicode.IsMark(r) || unicode.IsNumber(r):
			b.WriteRune(r)
		}
	}
	return b.String()
}
