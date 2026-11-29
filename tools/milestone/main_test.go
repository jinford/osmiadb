package main

import (
	"strings"
	"testing"
)

const results = `{"Action":"start","Package":"p"}
{"Action":"run","Package":"p","Test":"TestA"}
{"Action":"output","Package":"p","Test":"TestA","Output":"ok\n"}
{"Action":"pass","Package":"p","Test":"TestA"}
{"Action":"skip","Package":"p","Test":"TestB"}
{"Action":"output","Package":"p","Test":"TestC","Output":"broken\n"}
{"Action":"fail","Package":"p","Test":"TestC"}
{"Action":"fail","Package":"p"}
`

func TestPassedNeedsEachTestToPass(t *testing.T) {
	r, err := parseTestResults(strings.NewReader(results))
	if err != nil {
		t.Fatal(err)
	}
	if err := passed("TestA")(r); err != nil {
		t.Errorf("passed(TestA) = %v, want nil", err)
	}
	for _, name := range []string{"TestB", "TestC", "TestD"} {
		if err := passed("TestA", name)(r); err == nil || !strings.Contains(err.Error(), name) {
			t.Errorf("passed(TestA, %s) = %v, want an error that names %s", name, err, name)
		}
	}
	if got := r.output["TestC"]; len(got) != 1 || got[0] != "broken\n" {
		t.Errorf("the output of TestC is %q, want the line broken", got)
	}
}

func TestParseTestResultsFailsOnALineThatIsNotAnEvent(t *testing.T) {
	if _, err := parseTestResults(strings.NewReader("ok\tp\t0.1s\n")); err == nil {
		t.Error("parseTestResults of the text output = nil, want an error")
	}
}

func TestEveryReplacedStepIsReplacedByALaterMilestone(t *testing.T) {
	for m, ss := range steps {
		for _, s := range ss {
			if s.replacedFrom != 0 && (s.replacedFrom <= m || s.replacedFrom >= len(steps)) {
				t.Errorf("milestone %d step %q is replaced from milestone %d, want a later milestone that has steps", m, s.name, s.replacedFrom)
			}
		}
	}
}
