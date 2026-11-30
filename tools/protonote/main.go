// Command protonote checks that each field that a change adds to a message
// of the internal encoding has a note. The internal encoding is the messages
// of the .proto files under proto/internal: the data that the database keeps
// on the disk.
//
// A binary that does not know a field skips it. That is safe only when the
// field does not change the state that the State Machine writes. So the
// leading comment of each added field has a line that starts with "Skip:".
// The line says why an old binary loses nothing when it skips the field:
//
//	// The time of the entry, for the logs.
//	// Skip: an old binary writes the same state without it, because the State
//	// Machine never reads it.
//	google.protobuf.Timestamp log_time = 3;
//
// A field is added when the message was in the base, and the base had no
// field with its number. The fields of a message that the base did not have
// need no note: an old binary does not read that message.
//
// Each field without a note is printed to standard output as
// "file:line: message". The exit code is 0 when each added field has a note,
// 1 when one does not, and 2 when the check cannot run.
//
// Usage:
//
//	go run ./tools/protonote <base> [root]
//
// The base is the root of the repository before the change. The root is the
// repository directory after the change. It defaults to the current
// directory.
package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/bufbuild/protocompile"
	"google.golang.org/protobuf/reflect/protoreflect"
)

const (
	exitMissing = 1
	exitError   = 2

	// internalDir is the directory of the internal encoding, under the
	// import path protoDir.
	protoDir    = "proto"
	internalDir = "internal"

	marker = "Skip:"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) < 1 || len(args) > 2 {
		return fail(stderr, errors.New("usage: protonote <base> [root]"))
	}
	root := "."
	if len(args) == 2 {
		root = args[1]
	}
	problems, err := check(args[0], root)
	if err != nil {
		return fail(stderr, err)
	}
	for _, p := range problems {
		if _, err := fmt.Fprintln(stdout, p); err != nil {
			return fail(stderr, err)
		}
	}
	if len(problems) == 0 {
		return 0
	}
	if _, err := fmt.Fprintf(stderr, "protonote: added fields without a note: %d\n", len(problems)); err != nil {
		return exitError
	}
	return exitMissing
}

func fail(stderr io.Writer, err error) int {
	// The exit code reports the failure even when stderr cannot be written.
	_, _ = fmt.Fprintf(stderr, "protonote: %v\n", err)
	return exitError
}

func check(base, root string) ([]string, error) {
	before, err := compile(base)
	if err != nil {
		return nil, fmt.Errorf("compile the base %s: %w", base, err)
	}
	// numbers holds the field numbers of each message of the base.
	numbers := map[protoreflect.FullName][]protoreflect.FieldNumber{}
	for _, fd := range before {
		walk(fd.Messages(), func(m protoreflect.MessageDescriptor) {
			for i := range m.Fields().Len() {
				numbers[m.FullName()] = append(numbers[m.FullName()], m.Fields().Get(i).Number())
			}
		})
	}
	after, err := compile(root)
	if err != nil {
		return nil, fmt.Errorf("compile %s: %w", root, err)
	}
	var problems []string
	for _, fd := range after {
		walk(fd.Messages(), func(m protoreflect.MessageDescriptor) {
			old, ok := numbers[m.FullName()]
			if !ok {
				return
			}
			for i := range m.Fields().Len() {
				f := m.Fields().Get(i)
				if slices.Contains(old, f.Number()) {
					continue
				}
				loc := fd.SourceLocations().ByDescriptor(f)
				if hasNote(loc.LeadingComments) {
					continue
				}
				problems = append(problems, fmt.Sprintf(
					"%s:%d: the field %s = %d is new in the message %s, and its comment has no line that starts with %q; say why an old binary that skips it loses nothing",
					filepath.ToSlash(filepath.Join(protoDir, fd.Path())), loc.StartLine+1, f.Name(), f.Number(), m.FullName(), marker))
			}
		})
	}
	return problems, nil
}

// hasNote reports whether the comment has a line that starts with the marker
// and has text after it.
func hasNote(comment string) bool {
	for line := range strings.Lines(comment) {
		if text, ok := strings.CutPrefix(strings.TrimSpace(line), marker); ok && strings.TrimSpace(text) != "" {
			return true
		}
	}
	return false
}

// walk calls fn for each message and each nested message.
func walk(ms protoreflect.MessageDescriptors, fn func(protoreflect.MessageDescriptor)) {
	for i := range ms.Len() {
		m := ms.Get(i)
		fn(m)
		walk(m.Messages(), fn)
	}
}

// compile compiles the .proto files of the internal encoding under the
// repository directory root. It returns no file when the directory does not
// exist.
func compile(root string) ([]protoreflect.FileDescriptor, error) {
	importPath := filepath.Join(root, protoDir)
	var names []string
	err := fs.WalkDir(os.DirFS(importPath), internalDir, func(p string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && p == internalDir {
			return fs.SkipDir
		}
		if err != nil {
			return err
		}
		if !d.IsDir() && strings.HasSuffix(p, ".proto") {
			names = append(names, p)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	if len(names) == 0 {
		return nil, nil
	}
	c := protocompile.Compiler{
		Resolver:       protocompile.WithStandardImports(&protocompile.SourceResolver{ImportPaths: []string{importPath}}),
		SourceInfoMode: protocompile.SourceInfoStandard,
	}
	files, err := c.Compile(context.Background(), names...)
	if err != nil {
		return nil, err
	}
	fds := make([]protoreflect.FileDescriptor, len(files))
	for i, f := range files {
		fds[i] = f
	}
	return fds, nil
}
