package main

import (
	"fmt"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"strings"
)

// docsDir holds the Markdown files that can have generated ranges.
const docsDir = "docs"

const markerPrefix = "<!-- defgen"

// markerRE matches the line that begins or ends a generated range.
var markerRE = regexp.MustCompile(`^<!-- defgen (begin|end): (\S+) -->$`)

// renderDocs adds to want each Markdown file under docsDir that has a
// generated range, with every range made again from its source.
func renderDocs(lists map[string]*list, want outputs) error {
	return filepath.WalkDir(docsDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || filepath.Ext(p) != ".md" {
			return err
		}
		doc, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		slash := filepath.ToSlash(p)
		out, err := renderDoc(slash, string(doc), lists)
		if err != nil {
			return err
		}
		if out != "" {
			want[slash] = []byte(out)
		}
		return nil
	})
}

// renderDoc returns doc with every generated range made again from its
// source. It returns "" when doc has no generated range.
func renderDoc(name, doc string, lists map[string]*list) (string, error) {
	var (
		out    []string
		body   []string // the lines of the open range
		source string   // the source of the open range, or "" outside a range
		begin  int      // the line number of the marker that opens the range
		ranges int
	)
	for i, line := range strings.Split(doc, "\n") {
		n := i + 1
		if !strings.HasPrefix(line, markerPrefix) {
			if source == "" {
				out = append(out, line)
			} else {
				body = append(body, line)
			}
			continue
		}
		m := markerRE.FindStringSubmatch(line)
		switch {
		case m == nil:
			return "", fmt.Errorf("%s:%d: the defgen marker is not valid; write \"<!-- defgen begin: <source> -->\" or \"<!-- defgen end: <source> -->\"", name, n)
		case !fs.ValidPath(m[2]):
			return "", fmt.Errorf("%s:%d: the source %q is not a path from the root of the repository", name, n, m[2])
		case m[1] == "begin" && source != "":
			return "", fmt.Errorf("%s:%d: a range begins inside the range for %s that begins on line %d", name, n, source, begin)
		case m[1] == "begin":
			source, begin, body = m[2], n, nil
			out = append(out, line)
		case source == "":
			return "", fmt.Errorf("%s:%d: the range for %s ends, but it does not begin", name, n, m[2])
		case m[2] != source:
			return "", fmt.Errorf("%s:%d: the range for %s that begins on line %d ends with the source %s", name, n, source, begin, m[2])
		default:
			gen, err := renderRange(source, body, lists)
			if err != nil {
				return "", fmt.Errorf("%s:%d: %w", name, begin, err)
			}
			out = append(append(out, gen...), line)
			source = ""
			ranges++
		}
	}
	if source != "" {
		return "", fmt.Errorf("%s:%d: the range for %s does not end", name, begin, source)
	}
	if ranges == 0 {
		return "", nil
	}
	return strings.Join(out, "\n"), nil
}

// renderRange returns the lines of the range for source. body holds the
// lines that the range has now.
func renderRange(source string, body []string, lists map[string]*list) ([]string, error) {
	switch path.Ext(source) {
	case ".proto":
		src, err := os.ReadFile(filepath.FromSlash(source))
		if err != nil {
			return nil, err
		}
		lines := strings.Split(strings.TrimSuffix(string(src), "\n"), "\n")
		return append(append([]string{"```protobuf"}, lines...), "```"), nil
	case ".txtpb":
		l, ok := lists[source]
		if !ok {
			return nil, fmt.Errorf("%s is not a list in %s", source, defsDir)
		}
		return l.rows(body)
	default:
		return nil, fmt.Errorf("defgen cannot make a range from %s; the source must be a .proto or a .txtpb file", source)
	}
}

// delimiterRE matches the delimiter row of a table.
var delimiterRE = regexp.MustCompile(`^\|(\s*:?-+:?\s*\|)+$`)

// rows returns the lines of a table range: the header row and the delimiter
// row from body, and then one row for each item.
//
// A table cannot hold a line that is not a row, so the range of a table
// begins above its header row. People write the header row and the delimiter
// row, and defgen keeps them.
func (l *list) rows(body []string) ([]string, error) {
	if len(body) < 2 || !strings.HasPrefix(body[0], "|") || !delimiterRE.MatchString(body[1]) {
		return nil, fmt.Errorf("the range for %s must begin with the header row and the delimiter row of the table", l.path)
	}
	if n := countCells(body[0]); n != len(l.fields) {
		return nil, fmt.Errorf("the header row has %d columns, but an item of %s has %d fields", n, l.path, len(l.fields))
	}
	out := []string{body[0], body[1]}
	for _, item := range l.items {
		row := make([]string, len(item))
		for j, v := range item {
			row[j] = l.cell(j, v)
		}
		out = append(out, "| "+strings.Join(row, " | ")+" |")
	}
	return out, nil
}

// cell returns the Markdown of the cell for the field j with the value v.
// The cell of the name is a code span. A repeated string is a code span for
// each string, joined by ", ", or "—" when it has no string. An enum is the
// name of its value without the prefix, in lowercase.
func (l *list) cell(j int, v value) string {
	escape := func(s string) string { return strings.ReplaceAll(s, "|", `\|`) }
	switch l.fields[j].kind {
	case enumField:
		return shortName(v.enum)
	case stringsField:
		if len(v.strs) == 0 {
			return "—"
		}
		spans := make([]string, len(v.strs))
		for i, s := range v.strs {
			spans[i] = "`" + escape(s) + "`"
		}
		return strings.Join(spans, ", ")
	case stringField:
	}
	if j == 0 {
		return "`" + escape(v.str) + "`"
	}
	return escape(v.str)
}

// countCells returns the number of cells in a table row. An escaped "|" does
// not separate cells.
func countCells(row string) int {
	row = strings.TrimSpace(row)
	row = strings.TrimPrefix(row, "|")
	row = strings.TrimSuffix(row, "|")
	n := 1
	for i := 0; i < len(row); i++ {
		switch row[i] {
		case '\\':
			i++
		case '|':
			n++
		}
	}
	return n
}
