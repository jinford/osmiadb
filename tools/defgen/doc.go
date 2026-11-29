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
	file, part, hasPart := strings.Cut(source, "#")
	switch path.Ext(file) {
	case ".proto":
		if hasPart {
			return nil, fmt.Errorf("the source %s names a part of a .proto file, but defgen makes a range only from a whole .proto file", source)
		}
		src, err := os.ReadFile(filepath.FromSlash(file))
		if err != nil {
			return nil, err
		}
		lines := strings.Split(strings.TrimSuffix(string(src), "\n"), "\n")
		return append(append([]string{"```protobuf"}, lines...), "```"), nil
	case ".txtpb":
		l, ok := lists[file]
		if !ok {
			return nil, fmt.Errorf("%s is not a list in %s", file, defsDir)
		}
		t := l.table
		if hasPart {
			if t, ok = l.parts[part]; !ok {
				return nil, fmt.Errorf("the list %s has no table %q", file, part)
			}
		}
		return t.render(source, body)
	default:
		return nil, fmt.Errorf("defgen cannot make a range from %s; the source must be a .proto or a .txtpb file", source)
	}
}

// delimiterRE matches the delimiter row of a table.
var delimiterRE = regexp.MustCompile(`^\|(\s*:?-+:?\s*\|)+$`)

// render returns the lines of the range for source: the header row and the
// delimiter row from body, and then the rows of the table.
//
// A table cannot hold a line that is not a row, so the range of a table
// begins above its header row. People write the header row and the delimiter
// row, and defgen keeps them.
func (t table) render(source string, body []string) ([]string, error) {
	if len(body) < 2 || !strings.HasPrefix(body[0], "|") || !delimiterRE.MatchString(body[1]) {
		return nil, fmt.Errorf("the range for %s must begin with the header row and the delimiter row of the table", source)
	}
	if n := countCells(body[0]); n != t.columns {
		return nil, fmt.Errorf("the header row has %d columns, but an item of %s has %d fields", n, source, t.columns)
	}
	out := []string{body[0], body[1]}
	for _, row := range t.rows {
		out = append(out, "| "+strings.Join(row, " | ")+" |")
	}
	return out, nil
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
