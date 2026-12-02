// Command archcheck checks the direction of the dependencies between the
// packages under internal/. The design document holds the rule: a table of
// layers in the section ディレクトリ構成 of docs/design/architecture.ja.md.
// archcheck reads the table from the document, so the rule is written in one
// place.
//
// A row of the table has a layer, the packages of the layer, and the
// responsibility of the packages, which can be empty. A layer is a number, or
// テスト. A package uses only the packages of a layer with a larger number. A
// package of a responsibility does not use a package of another
// responsibility. A package under a package of the table, such as loglayer/wal,
// belongs to the layer of that package, and the packages under one package of
// the table may use each other. The table can also name a package under
// another package of the table, such as queryprocessor/txn: a package then
// belongs to the package of the table with the longest path that holds it.
// Only test files use a package of the layer テスト. Every package under
// internal/ belongs to a layer.
//
// archcheck lists the dependencies with go list -deps, without the test files,
// for the release build and for the test-only build. Run it from the root of
// the repository:
//
//	go run ./tools/archcheck
//
// The exit code is 0 when every dependency follows the table, 3 when
// archcheck reports a dependency or a package, and 1 when it cannot check.
package main

import (
	"bufio"
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"regexp"
	"slices"
	"strconv"
	"strings"
)

// module is the path of the module whose internal/ archcheck checks.
const module = "github.com/osmiadb/osmia"

// prefix starts the import path of each package under internal/.
const prefix = module + "/internal/"

// testLayer is the name of the layer of the packages that only test files
// use.
const testLayer = "テスト"

// heading is the heading of the section that holds the table, and header is
// the header row of the table.
const (
	heading = "### ディレクトリ構成"
	header  = "| 層 | パッケージ | 責務 |"
)

// tags are the build tags of the builds that archcheck checks: the release
// build and the test-only build.
var tags = []string{"", "osmiatest"}

func main() {
	doc := flag.String("doc", "docs/design/architecture.ja.md", "the design document that holds the table of layers")
	flag.Parse()
	code, err := run(*doc, os.Stdout)
	if err != nil {
		fmt.Fprintf(os.Stderr, "archcheck: %v\n", err)
		os.Exit(1)
	}
	os.Exit(code)
}

// run checks the packages of the module against the table in the document
// doc. It writes each finding to w, and returns the exit code.
func run(doc string, w io.Writer) (int, error) {
	src, err := os.ReadFile(doc)
	if err != nil {
		return 0, err
	}
	layers, err := parseLayers(src)
	if err != nil {
		return 0, fmt.Errorf("read the table of layers in %s: %w", doc, err)
	}
	var findings []string
	for _, tag := range tags {
		pkgs, err := list(tag)
		if err != nil {
			return 0, err
		}
		for _, f := range check(layers, pkgs) {
			if tag != "" {
				f += " (build tag " + tag + ")"
			}
			if !slices.Contains(findings, f) {
				findings = append(findings, f)
			}
		}
	}
	for _, f := range findings {
		if _, err := fmt.Fprintln(w, f); err != nil {
			return 0, err
		}
	}
	if len(findings) > 0 {
		return 3, nil
	}
	return 0, nil
}

// Layer is the layer of a package. A larger Rank is a lower layer. Test is
// true for the layer of the packages that only test files use.
// Responsibility is the responsibility of the package, or empty when the
// package belongs to none.
type Layer struct {
	Rank           int
	Test           bool
	Responsibility string
}

// codeSpan matches a code span of a cell.
var codeSpan = regexp.MustCompile("`([^`]+)`")

// parseLayers reads the table of layers in the section of the heading. It
// returns the layer of each package of the table, by the path of the package
// under internal/.
func parseLayers(src []byte) (map[string]Layer, error) {
	layers := map[string]Layer{}
	sc := bufio.NewScanner(bytes.NewReader(src))
	section, table := false, false
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		switch {
		case strings.HasPrefix(line, "#"):
			if table {
				return layers, nil
			}
			section = line == heading
		case section && !table && line == header:
			table = true
		case table && strings.HasPrefix(line, "| ---"):
		case table && strings.HasPrefix(line, "|"):
			cells := strings.Split(strings.Trim(line, "|"), "|")
			if len(cells) != 3 {
				return nil, fmt.Errorf("the row %q has %d cells, want 3", line, len(cells))
			}
			layer, err := parseLayer(strings.TrimSpace(cells[0]))
			if err != nil {
				return nil, err
			}
			layer.Responsibility = strings.TrimSpace(cells[2])
			if layer.Test && layer.Responsibility != "" {
				return nil, fmt.Errorf("the row %q gives a responsibility to the layer %s", line, testLayer)
			}
			names := codeSpan.FindAllStringSubmatch(cells[1], -1)
			if len(names) == 0 {
				return nil, fmt.Errorf("the row %q names no package", line)
			}
			for _, m := range names {
				if _, ok := layers[m[1]]; ok {
					return nil, fmt.Errorf("the package %s is in two rows", m[1])
				}
				layers[m[1]] = layer
			}
		case table:
			return layers, nil
		}
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	if len(layers) == 0 {
		return nil, fmt.Errorf("the section %q has no table with the header %q", heading, header)
	}
	return layers, nil
}

// parseLayer parses the cell of a layer.
func parseLayer(cell string) (Layer, error) {
	if cell == testLayer {
		return Layer{Test: true}, nil
	}
	n, err := strconv.Atoi(cell)
	if err != nil || n < 1 {
		return Layer{}, fmt.Errorf("the layer %q is not %s or a number from 1", cell, testLayer)
	}
	return Layer{Rank: n}, nil
}

// Package is a package of the module, with the packages that its files other
// than the test files import.
type Package struct {
	ImportPath string
	Imports    []string
}

// list returns the packages of the module, and the packages that they
// depend on, with the build tag tag.
func list(tag string) ([]Package, error) {
	cmd := exec.Command("go", "list", "-deps", "-json=ImportPath,Imports", "-tags", tag, "./...")
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("go list -tags %q: %w: %s", tag, err, stderr.String())
	}
	var pkgs []Package
	dec := json.NewDecoder(bytes.NewReader(out))
	for {
		var p Package
		if err := dec.Decode(&p); errors.Is(err, io.EOF) {
			return pkgs, nil
		} else if err != nil {
			return nil, fmt.Errorf("read the output of go list: %w", err)
		}
		pkgs = append(pkgs, p)
	}
}

// check returns a finding for each package under internal/ that has no layer,
// and for each import that does not follow the layers.
func check(layers map[string]Layer, pkgs []Package) []string {
	var findings []string
	for _, p := range pkgs {
		from, ok := strings.CutPrefix(p.ImportPath, prefix)
		if !ok {
			continue
		}
		fromRow, ok := row(layers, from)
		if !ok {
			findings = append(findings, fmt.Sprintf("internal/%s has no layer: add internal/%s to the table of layers", from, top(from)))
			continue
		}
		fromLayer := layers[fromRow]
		for _, imp := range p.Imports {
			to, ok := strings.CutPrefix(imp, prefix)
			if !ok {
				continue
			}
			toRow, ok := row(layers, to)
			if !ok || toRow == fromRow {
				// The package without a layer has its own finding.
				continue
			}
			toLayer := layers[toRow]
			switch {
			case toLayer.Test:
				findings = append(findings, fmt.Sprintf("internal/%s imports internal/%s, which only test files use", from, to))
			case fromLayer.Test:
				// A package that only test files use may use any layer.
			case toLayer.Rank <= fromLayer.Rank:
				findings = append(findings, fmt.Sprintf("internal/%s in layer %d imports internal/%s in layer %d; a package uses only the layers with a larger number", from, fromLayer.Rank, to, toLayer.Rank))
			}
			if fromLayer.Responsibility != "" && toLayer.Responsibility != "" && fromLayer.Responsibility != toLayer.Responsibility {
				findings = append(findings, fmt.Sprintf("internal/%s of the %s imports internal/%s of the %s; a package does not use a package of another responsibility", from, fromLayer.Responsibility, to, toLayer.Responsibility))
			}
		}
	}
	return findings
}

// row returns the package of the table that the package with the path path
// under internal/ belongs to: the package of the table with the longest
// path that is path or a parent of path. It is false when no package of the
// table holds path.
func row(layers map[string]Layer, path string) (string, bool) {
	for p := path; ; {
		if _, ok := layers[p]; ok {
			return p, true
		}
		i := strings.LastIndexByte(p, '/')
		if i < 0 {
			return "", false
		}
		p = p[:i]
	}
}

// top returns the first element of the path of a package under internal/.
func top(path string) string {
	first, _, _ := strings.Cut(path, "/")
	return first
}
