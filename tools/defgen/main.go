// Command defgen generates code and the generated ranges of the documents
// from the definition files. It runs from the root of the repository.
//
// Usage:
//
//	go run ./tools/defgen [-check]
//
// Without -check, defgen writes every output that differs from a fresh
// generation, and removes the generated Go files that no source generates.
// With -check, defgen writes nothing, and fails when any output differs from
// a fresh generation.
//
// defgen makes these outputs:
//
//   - The Go code of the Protobuf packages, with "buf generate" and
//     buf.gen.yaml.
//   - For each list defs/<list>.txtpb, a Go package in internal/gen/defs/<list>.
//   - For the list of the kinds of keys defs/keys.txtpb, also the functions
//     that build and read the keys, in internal/format/keyspace.
//   - For the list of errors defs/reasons.txtpb, also a Go package in
//     api/go/reasons for the official Go SDK.
//   - Each generated range in the Markdown files under docs. A range starts
//     with the line "<!-- defgen begin: <source> -->" and ends with the line
//     "<!-- defgen end: <source> -->". <source> is the path of the source file
//     from the root of the repository. For a list with more than one table,
//     the source also names the table after "#", as in
//     "defs/reasons.txtpb#errors" and "defs/events.txtpb#audit".
//
// defgen checks every source before it writes anything. When a source breaks
// a rule, defgen writes nothing.
package main

import (
	"bytes"
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"maps"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strings"

	"google.golang.org/protobuf/reflect/protoregistry"
)

const (
	exitFailure = 1
	exitUsage   = 2
)

// generatedDirs are the directories that hold generated Go code. A generated
// Go file in them that no source generates is stale.
var generatedDirs = []string{"api/go", "internal/gen"}

// generatedRE matches the line that marks a generated Go file.
var generatedRE = regexp.MustCompile(`^// Code generated .* DO NOT EDIT\.$`)

func main() {
	var out strings.Builder
	code := run(os.Args[1:], &out)
	if _, err := io.WriteString(os.Stderr, out.String()); err != nil {
		os.Exit(exitFailure)
	}
	os.Exit(code)
}

func run(args []string, out *strings.Builder) int {
	flags := flag.NewFlagSet("defgen", flag.ContinueOnError)
	flags.SetOutput(out)
	check := flags.Bool("check", false, "write nothing, and fail when any output differs from a fresh generation")
	if err := flags.Parse(args); err != nil {
		return exitUsage
	}
	if flags.NArg() != 0 {
		fmt.Fprintf(out, "defgen: unexpected argument %q\n", flags.Arg(0))
		return exitUsage
	}
	cs, err := generateChanges()
	if err == nil && *check {
		return report(cs, out)
	}
	if err == nil {
		err = apply(cs, out)
	}
	if err != nil {
		fmt.Fprintf(out, "defgen: %v\n", err)
		return exitFailure
	}
	return 0
}

// generateChanges makes every output, and compares the outputs with the files
// on disk.
func generateChanges() ([]change, error) {
	// The Protobuf tools run in the current directory, so it is the root.
	root := os.DirFS(".")
	want, err := generate(root)
	if err != nil {
		return nil, err
	}
	return changes(root, want)
}

// outputs maps the slash-separated path of each output, from the root, to the
// content that the file must have.
type outputs map[string][]byte

// generate makes every output in memory, from the sources in root. It writes
// only to a temporary directory, which it removes.
func generate(root fs.FS) (_ outputs, err error) {
	tmp, err := os.MkdirTemp("", "defgen-")
	if err != nil {
		return nil, err
	}
	defer func() {
		if rerr := os.RemoveAll(tmp); rerr != nil && err == nil {
			err = rerr
		}
	}()

	want, err := listOutputs(root, func() (*protoregistry.Files, error) { return buildSchemas(tmp) })
	if err != nil {
		return nil, err
	}
	if err := bufGenerate(tmp, want); err != nil {
		return nil, err
	}
	return want, nil
}

// listOutputs reads and checks every list and every document of root. It
// returns the outputs that they give: each document that has a generated
// range, and the Go code of each list. When root has a list, listOutputs
// calls schemas for the compiled Protobuf files of the buf workspace.
func listOutputs(root fs.FS, schemas func() (*protoregistry.Files, error)) (outputs, error) {
	lists, err := readLists(root, schemas)
	if err != nil {
		return nil, err
	}
	want := outputs{}
	if err := renderDocs(root, lists, want); err != nil {
		return nil, err
	}
	for _, l := range lists {
		files, err := l.goFiles()
		if err != nil {
			return nil, err
		}
		maps.Copy(want, files)
	}
	return want, nil
}

// bufGenerate runs "buf generate" into a temporary directory, and adds every
// file that it writes to want.
func bufGenerate(tmp string, want outputs) error {
	dir := filepath.Join(tmp, "buf")
	if err := goTool("buf", "generate", "--output", dir); err != nil {
		return err
	}
	return filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		data, err := os.ReadFile(p)
		if err != nil {
			return err
		}
		want[filepath.ToSlash(rel)] = data
		return nil
	})
}

// goTool runs a tool of the Go module in the current directory. The tool
// writes its messages to the standard error of defgen.
func goTool(args ...string) error {
	cmd := exec.Command("go", append([]string{"tool"}, args...)...)
	cmd.Stdout = os.Stderr
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("go tool %s: %w", strings.Join(args, " "), err)
	}
	return nil
}

// change is a file whose content differs from a fresh generation.
type change struct {
	path  string
	data  []byte // the content that the file must have
	stale bool   // no source generates the file, so it must be removed
}

// changes compares want with the files of root.
func changes(root fs.FS, want outputs) ([]change, error) {
	var cs []change
	for _, p := range slices.Sorted(maps.Keys(want)) {
		have, err := fs.ReadFile(root, p)
		if err != nil && !errors.Is(err, fs.ErrNotExist) {
			return nil, err
		}
		if err != nil || !bytes.Equal(have, want[p]) {
			cs = append(cs, change{path: p, data: want[p]})
		}
	}
	for _, dir := range generatedDirs {
		err := fs.WalkDir(root, dir, func(p string, d fs.DirEntry, err error) error {
			if errors.Is(err, fs.ErrNotExist) && p == dir {
				return fs.SkipAll
			}
			if err != nil || d.IsDir() || path.Ext(p) != ".go" {
				return err
			}
			if _, ok := want[p]; ok {
				return nil
			}
			data, err := fs.ReadFile(root, p)
			if err != nil {
				return err
			}
			if isGenerated(data) {
				cs = append(cs, change{path: p, stale: true})
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return cs, nil
}

// isGenerated reports whether a Go file has the line that marks generated
// code before its package clause.
func isGenerated(src []byte) bool {
	for line := range strings.Lines(string(src)) {
		line = strings.TrimRight(line, "\r\n")
		if strings.HasPrefix(line, "package ") {
			return false
		}
		if generatedRE.MatchString(line) {
			return true
		}
	}
	return false
}

// report writes one line for each change, and fails when there is a change.
func report(cs []change, out *strings.Builder) int {
	if len(cs) == 0 {
		return 0
	}
	for _, c := range cs {
		if c.stale {
			fmt.Fprintf(out, "defgen: %s is generated code that no source generates\n", c.path)
		} else {
			fmt.Fprintf(out, "defgen: %s differs from a fresh generation\n", c.path)
		}
	}
	fmt.Fprintf(out, "defgen: run \"go run ./tools/defgen\" to regenerate the outputs\n")
	return exitFailure
}

// apply writes each changed file, and removes each stale file.
func apply(cs []change, out *strings.Builder) error {
	for _, c := range cs {
		p := filepath.FromSlash(c.path)
		if c.stale {
			if err := os.Remove(p); err != nil {
				return err
			}
			fmt.Fprintf(out, "defgen: removed %s\n", c.path)
			continue
		}
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(p, c.data, 0o644); err != nil {
			return err
		}
		fmt.Fprintf(out, "defgen: wrote %s\n", c.path)
	}
	return nil
}
