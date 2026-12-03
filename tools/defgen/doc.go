package main

import (
	"fmt"
	"io/fs"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"
)

// docsDir holds the Markdown files that can have generated ranges.
const docsDir = "docs"

const markerPrefix = "<!-- defgen"

// markerRE matches the line that begins or ends a generated range.
var markerRE = regexp.MustCompile(`^<!-- defgen (begin|end): (\S+) -->$`)

// tabledSource is a list each of whose tables must have a range in the
// documents, so that no item of the list is missing from the documents.
type tabledSource interface {
	// tables returns the names of the tables of the list.
	tables() []string
}

// renderDocs adds to want each Markdown file under docsDir of root that has a
// generated range, with every range made again from its source. It fails
// when a table of a tabledSource has no range.
func renderDocs(root fs.FS, lists map[string]source, want outputs) error {
	rendered := map[string]bool{}
	err := fs.WalkDir(root, docsDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || path.Ext(p) != ".md" {
			return err
		}
		doc, err := fs.ReadFile(root, p)
		if err != nil {
			return err
		}
		out, err := renderDoc(root, p, string(doc), lists, rendered)
		if err != nil {
			return err
		}
		if out != "" {
			want[p] = []byte(out)
		}
		return nil
	})
	if err != nil {
		return err
	}
	for _, file := range slices.Sorted(maps.Keys(lists)) {
		t, ok := lists[file].(tabledSource)
		if !ok {
			continue
		}
		for _, table := range t.tables() {
			if src := file + "#" + table; !rendered[src] {
				return fmt.Errorf("no document under %s has a range for %s; add the range where the documents show the item", docsDir, src)
			}
		}
	}
	return nil
}

// renderDoc returns doc with every generated range made again from its
// source, and adds the source of each range to rendered. It returns "" when
// doc has no generated range.
func renderDoc(root fs.FS, name, doc string, lists map[string]source, rendered map[string]bool) (string, error) {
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
			gen, err := renderRange(root, source, body, lists)
			if err != nil {
				return "", fmt.Errorf("%s:%d: %w", name, begin, err)
			}
			rendered[source] = true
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

// renderRange returns the lines of the range for src. body holds the lines
// that the range has now. src is the path of a file, and for a table of a
// list other than its main table, "#" and the name of the table.
func renderRange(root fs.FS, src string, body []string, lists map[string]source) ([]string, error) {
	file, table, _ := strings.Cut(src, "#")
	switch path.Ext(file) {
	case ".proto":
		if table != "" {
			return nil, fmt.Errorf("the source %s names a table, but %s is not a list", src, file)
		}
		data, err := fs.ReadFile(root, file)
		if err != nil {
			return nil, err
		}
		lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
		return append(append([]string{"```protobuf"}, lines...), "```"), nil
	case ".txtpb":
		l, ok := lists[file]
		if !ok {
			return nil, fmt.Errorf("%s is not a list in %s", file, defsDir)
		}
		return l.rows(table, body)
	default:
		return nil, fmt.Errorf("defgen cannot make a range from %s; the source must be a .proto or a .txtpb file", file)
	}
}

// delimiterRE matches the delimiter row of a table.
var delimiterRE = regexp.MustCompile(`^\|(\s*:?-+:?\s*\|)+$`)

// rows returns the lines of the table range of the list. Each field of an
// item fills one cell.
func (l *list) rows(table string, body []string) ([]string, error) {
	if table != "" {
		return nil, fmt.Errorf("the source %s#%s names a table, but the list %s has one table; remove \"#%s\"", l.path, table, l.path, table)
	}
	cells := make([][]string, len(l.items))
	for i, item := range l.items {
		cells[i] = make([]string, len(item))
		for j, v := range item {
			cells[i][j] = l.cell(j, v)
		}
	}
	return tableRows(l.path, len(l.fields), body, cells)
}

// tableRows returns the lines of a table range: the header row and the
// delimiter row from body, and then one row for each item. Each item has n
// cells in Markdown, and tableRows escapes the "|" in them.
//
// A table cannot hold a line that is not a row, so the range of a table
// begins above its header row. People write the header row and the delimiter
// row, and defgen keeps them.
func tableRows(src string, n int, body []string, items [][]string) ([]string, error) {
	if len(body) < 2 || !strings.HasPrefix(body[0], "|") || !delimiterRE.MatchString(body[1]) {
		return nil, fmt.Errorf("the range for %s must begin with the header row and the delimiter row of the table", src)
	}
	if c := countCells(body[0]); c != n {
		return nil, fmt.Errorf("the header row has %d columns, but an item of %s has %d fields", c, src, n)
	}
	out := []string{body[0], body[1]}
	for _, item := range items {
		row := make([]string, len(item))
		for j, v := range item {
			row[j] = strings.ReplaceAll(v, "|", `\|`)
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
	switch l.fields[j].kind {
	case enumField:
		return shortName(v.enum)
	case stringsField:
		if len(v.strs) == 0 {
			return "—"
		}
		return codeSpans(v.strs)
	case stringField:
	}
	if j == 0 {
		return codeSpan(v.str)
	}
	return v.str
}

// codeSpan returns v in a code span.
func codeSpan(v string) string { return "`" + v + "`" }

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
