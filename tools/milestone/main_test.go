package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const results = `{"Action":"start","Package":"github.com/jinford/osmiadb/test/conformance"}
{"Action":"run","Package":"github.com/jinford/osmiadb/test/conformance","Test":"TestA"}
{"Action":"output","Package":"github.com/jinford/osmiadb/test/conformance","Test":"TestA","Output":"ok\n"}
{"Action":"pass","Package":"github.com/jinford/osmiadb/test/conformance","Test":"TestA"}
{"Action":"skip","Package":"github.com/jinford/osmiadb/test/conformance","Test":"TestB"}
{"Action":"output","Package":"github.com/jinford/osmiadb/test/conformance","Test":"TestC","Output":"broken\n"}
{"Action":"fail","Package":"github.com/jinford/osmiadb/test/conformance","Test":"TestC"}
{"Action":"fail","Package":"github.com/jinford/osmiadb/test/conformance"}
{"Action":"pass","Package":"github.com/jinford/osmiadb/test/other","Test":"TestE"}
`

func TestPassedNeedsEachTestToPass(t *testing.T) {
	r, err := parseTestResults(strings.NewReader(results))
	if err != nil {
		t.Fatal(err)
	}
	if err := passed(conformancePackage, "TestA")(r); err != nil {
		t.Errorf("passed(TestA) = %v, want nil", err)
	}
	// TestE passed, but it is not a conformance test.
	for _, name := range []string{"TestB", "TestC", "TestD", "TestE"} {
		if err := passed(conformancePackage, "TestA", name)(r); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("passed(TestA, %s) = %v, want an error that names %s", name, err, name)
		}
	}
	if got := r.output[testID{pkg: conformancePackage, name: "TestC"}]; len(got) != 1 || got[0] != "broken\n" {
		t.Errorf("the output of TestC is %q, want the line broken", got)
	}
}

func TestFailedTestsHasTheOutputOfAPackageThatDoesNotStart(t *testing.T) {
	path := filepath.Join(t.TempDir(), "tests.json")
	const out = `{"Action":"output","Package":"github.com/jinford/osmiadb/test/harness","Output":"flag provided but not defined: -completion-kills\n"}
{"Action":"fail","Package":"github.com/jinford/osmiadb/test/harness"}
`
	if err := os.WriteFile(path, []byte(out), 0o600); err != nil {
		t.Fatal(err)
	}
	if got := failedTests(path); !strings.Contains(got, "FAIL: github.com/jinford/osmiadb/test/harness\n") || !strings.Contains(got, "-completion-kills") {
		t.Errorf("failedTests = %q, want the package and its output", got)
	}
}

func TestPassedOnEachNeedsEachTestToPassOnEachName(t *testing.T) {
	const pkg = "github.com/jinford/osmiadb/test/boundary"
	event := func(action, test string) string {
		return `{"Action":"` + action + `","Package":"` + pkg + `","Test":"` + test + `"}` + "\n"
	}
	both := event("pass", "TestA/mem") + event("skip", "TestA/mem/restart") + event("pass", "TestA/wal") + event("pass", "TestA") +
		event("pass", "TestB/mem") + event("pass", "TestB/wal") + event("pass", "TestB")
	for _, tc := range []struct {
		name    string
		results string
		want    string
	}{
		{"every test passed on each name", both, ""},
		{"no test ran", strings.ReplaceAll(event("pass", "TestA"), pkg, pkg+"/other"), "no test"},
		{"a subtest failed", both + event("fail", "TestB/wal"), "TestB/wal"},
		{"a subtest did not run", event("pass", "TestA/mem") + event("pass", "TestA"), "TestA/wal"},
		{"a subtest was skipped", both + event("skip", "TestA/wal"), "TestA/wal"},
		{"a test failed", both + event("fail", "TestB"), "TestB ended"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, err := parseTestResults(strings.NewReader(tc.results))
			if err != nil {
				t.Fatal(err)
			}
			err = passedOnEach(pkg, "mem", "wal")(r)
			if tc.want == "" {
				if err != nil {
					t.Errorf("passedOnEach = %v, want nil", err)
				}
			} else if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Errorf("passedOnEach = %v, want an error that names %s", err, tc.want)
			}
		})
	}
}

func TestParseTestResultsFailsOnALineThatIsNotAnEvent(t *testing.T) {
	if _, err := parseTestResults(strings.NewReader("ok\tp\t0.1s\n")); err == nil {
		t.Error("parseTestResults of the text output = nil, want an error")
	}
}
