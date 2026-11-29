// Command milestone runs every completion condition of a milestone and of all
// milestones before it. It runs from a clean working tree and fails when any
// condition fails, or when a condition leaves the working tree changed.
//
// Usage:
//
//	go run ./tools/milestone <number>
package main

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strconv"
)

// step is one completion condition. It passes when its command exits with 0.
type step struct {
	name string
	argv []string
}

// steps holds the completion conditions that each milestone adds. A milestone
// also runs the conditions of every milestone before it.
var steps = [][]step{
	0: {
		{"build the osmia binary", []string{"go", "build", "-trimpath", "-o", "bin/osmia", "./cmd/osmia"}},
		{"lint the Protobuf files", []string{"go", "tool", "buf", "lint"}},
		{"build the Protobuf files", []string{"go", "tool", "buf", "build"}},
		{"build the public Go code", []string{"go", "build", "./api/go/..."}},
		{"check the generated outputs", []string{"go", "run", "./tools/defgen", "-check"}},
		{"check the links of the documents", []string{"go", "run", "./tools/doccheck"}},
		{"extract the items of every list", []string{"go", "run", "./tools/specaudit", "lists"}},
		{"check the rule ledger", []string{"go", "run", "./tools/specaudit", "check", "-milestone", "0"}},
		{"check the list items against the implementation", []string{"go", "run", "./tools/specaudit", "coverage", "-milestone", "0"}},
		{"run the tests", []string{"go", "test", "./...", "./api/go/...", "./sdk/go/..."}},
	},
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		if _, werr := fmt.Fprintf(os.Stderr, "milestone: %v\n", err); werr != nil {
			os.Exit(2)
		}
		os.Exit(1)
	}
}

func run(args []string) error {
	if len(args) != 1 {
		return errors.New("usage: go run ./tools/milestone <number>")
	}
	n, err := strconv.Atoi(args[0])
	if err != nil || n < 0 || n >= len(steps) {
		return fmt.Errorf("milestone %q has no completion conditions; the known milestones are 0 to %d", args[0], len(steps)-1)
	}
	if err := requireCleanTree("before the first condition"); err != nil {
		return err
	}
	for m := 0; m <= n; m++ {
		for _, s := range steps[m] {
			if err := runStep(m, s); err != nil {
				return err
			}
			if err := requireCleanTree("after " + strconv.Quote(s.name)); err != nil {
				return err
			}
		}
	}
	_, err = fmt.Fprintf(os.Stderr, "milestone: every completion condition of milestones 0 to %d passed\n", n)
	return err
}

func runStep(m int, s step) error {
	if _, err := fmt.Fprintf(os.Stderr, "milestone %d: %s\n", m, s.name); err != nil {
		return err
	}
	cmd := exec.Command(s.argv[0], s.argv[1:]...)
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	cmd.Env = append(os.Environ(), "CGO_ENABLED=0")
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("milestone %d condition %q failed: %w", m, s.name, err)
	}
	return nil
}

// requireCleanTree fails when tracked or untracked files differ from HEAD.
// Ignored files, such as the built binary, do not count.
func requireCleanTree(when string) error {
	out, err := exec.Command("git", "status", "--porcelain").Output()
	if err != nil {
		return fmt.Errorf("read the working tree status: %w", err)
	}
	if len(bytes.TrimSpace(out)) != 0 {
		return fmt.Errorf("the working tree is not clean %s:\n%s", when, out)
	}
	return nil
}
