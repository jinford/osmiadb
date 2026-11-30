package main

import (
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
	if err := passed("TestA")(r); err != nil {
		t.Errorf("passed(TestA) = %v, want nil", err)
	}
	// TestE passed, but it is not a conformance test.
	for _, name := range []string{"TestB", "TestC", "TestD", "TestE"} {
		if err := passed("TestA", name)(r); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("passed(TestA, %s) = %v, want an error that names %s", name, err, name)
		}
	}
	if got := r.output[testID{pkg: conformancePackage, name: "TestC"}]; len(got) != 1 || got[0] != "broken\n" {
		t.Errorf("the output of TestC is %q, want the line broken", got)
	}
}

func TestParseTestResultsFailsOnALineThatIsNotAnEvent(t *testing.T) {
	if _, err := parseTestResults(strings.NewReader("ok\tp\t0.1s\n")); err == nil {
		t.Error("parseTestResults of the text output = nil, want an error")
	}
}
