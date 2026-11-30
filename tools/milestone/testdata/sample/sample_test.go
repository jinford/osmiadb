// Package sample holds the tests that the tests of the milestone command run
// through steps.
package sample

import (
	"flag"
	"testing"
)

var (
	late = flag.Bool("late", false, "run TestOnlyWithTheFlag")
	fail = flag.Bool("fail", false, "make TestFailsWithTheFlag fail")
)

func TestSample(t *testing.T) {}

// TestOnlyWithTheFlag is skipped without the flag -late.
func TestOnlyWithTheFlag(t *testing.T) {
	if !*late {
		t.Skip("the test runs only with the flag -late")
	}
}

// TestFailsWithTheFlag fails with the flag -fail.
func TestFailsWithTheFlag(t *testing.T) {
	if *fail {
		t.Fatal("the test fails on purpose")
	}
}
