// Command pincheck checks that the workflows and the actions of the
// repository name each action from outside the repository by a commit.
//
// The owner of an action can move a tag or a branch to other code, and that
// code then runs with the permissions of the workflow. A commit hash names
// one fixed tree. So each "uses:" of an action from another repository names
// a full commit hash of 40 hexadecimal digits, with the tag of that commit in
// a comment on the same line:
//
//	uses: actions/checkout@11d5960a326750d5838078e36cf38b85af677262 # v4.4.0
//
// A "uses:" of a Docker image names the digest of the image. A "uses:" of
// an action of the repository starts with "./" and needs nothing.
//
// It reads the files .github/workflows/*.yml and *.yaml, and every action.yml
// and action.yaml under .github/actions. Each problem is printed to standard
// output as "file:line: message". The exit code is 0 when every "uses:" is
// pinned, 1 when one is not, and 2 when the check cannot run.
//
// Usage:
//
//	go run ./tools/pincheck [root]
//
// The root is the repository directory. It defaults to the current directory.
package main

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"regexp"
	"slices"
	"strings"
)

const (
	exitUnpinned = 1
	exitError    = 2
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdout, os.Stderr))
}

func run(args []string, stdout, stderr io.Writer) int {
	if len(args) > 1 {
		return fail(stderr, errors.New("usage: pincheck [root]"))
	}
	root := "."
	if len(args) == 1 {
		root = args[0]
	}
	problems, err := check(os.DirFS(root))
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
	if _, err := fmt.Fprintf(stderr, "pincheck: actions not pinned to a commit: %d\n", len(problems)); err != nil {
		return exitError
	}
	return exitUnpinned
}

func fail(stderr io.Writer, err error) int {
	// The exit code reports the failure even when stderr cannot be written.
	_, _ = fmt.Fprintf(stderr, "pincheck: %v\n", err)
	return exitError
}

// files returns the workflows and the actions of the repository, sorted.
func files(fsys fs.FS) ([]string, error) {
	var names []string
	for _, pattern := range []string{".github/workflows/*.yml", ".github/workflows/*.yaml"} {
		m, err := fs.Glob(fsys, pattern)
		if err != nil {
			return nil, err
		}
		names = append(names, m...)
	}
	err := fs.WalkDir(fsys, ".github/actions", func(p string, d fs.DirEntry, err error) error {
		if errors.Is(err, fs.ErrNotExist) && p == ".github/actions" {
			return fs.SkipDir
		}
		if err != nil {
			return err
		}
		if base := path.Base(p); !d.IsDir() && (base == "action.yml" || base == "action.yaml") {
			names = append(names, p)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	slices.Sort(names)
	return names, nil
}

var (
	// usesLine matches a "uses:" key, as a key of a mapping or as the first
	// key of an item of a sequence. Group 1 is the rest of the line.
	usesLine = regexp.MustCompile(`^\s*(?:-\s+)?uses:\s*(.*)$`)
	commit   = regexp.MustCompile(`@[0-9a-f]{40}$`)
	digest   = regexp.MustCompile(`@sha256:[0-9a-f]{64}$`)
)

func check(fsys fs.FS) ([]string, error) {
	names, err := files(fsys)
	if err != nil {
		return nil, err
	}
	var problems []string
	for _, name := range names {
		f, err := fsys.Open(name)
		if err != nil {
			return nil, err
		}
		s := bufio.NewScanner(f)
		for line := 1; s.Scan(); line++ {
			m := usesLine.FindStringSubmatch(s.Text())
			if m == nil {
				continue
			}
			if msg := checkUses(m[1]); msg != "" {
				problems = append(problems, fmt.Sprintf("%s:%d: %s", name, line, msg))
			}
		}
		err = s.Err()
		if cerr := f.Close(); err == nil {
			err = cerr
		}
		if err != nil {
			return nil, fmt.Errorf("read %s: %w", name, err)
		}
	}
	return problems, nil
}

// checkUses checks the value of one "uses:" key, with the comment after it.
// It returns the problem, or "" when the value is pinned.
func checkUses(rest string) string {
	value, comment, _ := strings.Cut(rest, "#")
	value = strings.Trim(strings.TrimSpace(value), `"'`)
	switch {
	case strings.HasPrefix(value, "./"):
		return ""
	case strings.HasPrefix(value, "docker://"):
		if !digest.MatchString(value) {
			return fmt.Sprintf("the image %q is not named by a digest; name it as image@sha256:<digest>", value)
		}
		return ""
	case !commit.MatchString(value):
		return fmt.Sprintf("the action %q is not named by a full commit hash; name it as owner/repo@<40 hexadecimal digits> # <tag>", value)
	case strings.TrimSpace(comment) == "":
		return fmt.Sprintf("the action %q has no comment with its tag; add # <tag> after it", value)
	}
	return ""
}
