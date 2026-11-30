package main

import (
	"fmt"
	"strings"
	"testing"

	"golang.org/x/tools/go/analysis/analysistest"
)

func TestAnalyzerReportsWaitsThatTestCodeWritesByHand(t *testing.T) {
	analysistest.Run(t, analysistest.TestData(), Analyzer, "a", "test/suite", "nilchannel", "bothready", "withmain")
}

// errors collects the errors that analysistest reports.
type errors struct{ list []string }

func (e *errors) Errorf(format string, args ...any) {
	e.list = append(e.list, fmt.Sprintf(format, args...))
}

// TestAnalyzerReportsTestsWithoutTestMain checks the report on a package
// whose tests have no TestMain. The report is a diagnostic of the generated
// main package of the test binary, which has no comment that can expect it,
// so analysistest finds it unexpected.
func TestAnalyzerReportsTestsWithoutTestMain(t *testing.T) {
	var e errors
	analysistest.Run(&e, analysistest.TestData(), Analyzer, "nomain")
	want := "nomain/nomain_test.go:5:6: unexpected diagnostic: the tests of nomain have no TestMain"
	if len(e.list) != 1 || !strings.Contains(e.list[0], want) {
		t.Errorf("analysistest reported %q, want one report that contains %q", e.list, want)
	}
}
