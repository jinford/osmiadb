package conformance

import (
	"encoding/base64"
	"fmt"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
)

// The output check runs over the output of every test. It checks every log
// line that each osmia process writes, and every error that a client gets
// through an outcome:
//
//   - EL-1: no secret and no data value appears in an error or a log line. The
//     tests use the marker values below for secrets and data values, and the
//     check looks for them.
//   - EL-2: the message and the metadata of one error have errorMaxBytes or
//     fewer.
//   - EL-4: each log line is one JSON object. Each line at info or higher has
//     an event of the events definition.
//
// A violation fails the test that caused it. TestOutputCheckOfEveryTest runs
// after the other tests, and reports what the check found over all of them.

// The marker values that the tests use for secrets and data values. Each one
// is a string that the server has no reason to write.
const (
	markerAdminToken     = "mkAdminTokenQ7v2Lx9"
	markerAuthorization  = "mkAuthorizationR4w8Kp3"
	markerSQLLiteral     = "mkSqlLiteralT6n1Hz5"
	markerParameter      = "mkParameterU3c7Jb2"
	markerIdempotencyKey = "mkIdempotencyKeyV9f4Ns6"
	markerReceipt        = "mkReceiptW2d5Gm8"
	markerPayload        = "mkPayloadX8k3Ft1"
	markerHeaderValue    = "mkHeaderValueY5p9Dq4"
	markerOrderingKey    = "mkOrderingKeyZ1s6Bw7"
	markerEventName      = "mkEventNameA4h2Cv9"
	markerRequestBody    = "mkRequestBodyB7j8Er3"
)

// outputMarkers are the strings that must not appear in any error or log line:
// each marker value, and its form in base64, because a request can carry a
// value as bytes.
var outputMarkers = func() []string {
	var out []string
	for _, m := range []string{
		markerAdminToken, markerAuthorization, markerSQLLiteral, markerParameter,
		markerIdempotencyKey, markerReceipt, markerPayload, markerHeaderValue,
		markerOrderingKey, markerEventName, markerRequestBody,
	} {
		out = append(out, m, base64.StdEncoding.EncodeToString([]byte(m)))
	}
	return out
}()

// errorMaxBytes is the limit on the size of one error: the bytes of the
// message, and of each key and value of the metadata, added together.
const errorMaxBytes = 2048

// outputViolation is one violation of an invariant that the output check
// found.
type outputViolation struct {
	// invariant is the name of the invariant, such as "EL-1".
	invariant string
	detail    string
}

func (v outputViolation) String() string { return v.invariant + ": " + v.detail }

// outputLeaks returns a violation of EL-1 for each marker in text. where says
// what text is, for the detail of the violation.
func outputLeaks(where, text string) []outputViolation {
	var out []outputViolation
	for _, m := range outputMarkers {
		if strings.Contains(text, m) {
			out = append(out, outputViolation{"EL-1", fmt.Sprintf("%s has the marker value %q: %q", where, m, text)})
		}
	}
	return out
}

// errorViolations returns the violations of EL-1 and EL-2 in an error with
// message and metadata.
func errorViolations(message string, metadata map[string]string) []outputViolation {
	out := outputLeaks("the message of an error", message)
	size := len(message)
	for k, v := range metadata {
		size += len(k) + len(v)
		out = append(out, outputLeaks("the metadata of an error", k+"="+v)...)
	}
	if size > errorMaxBytes {
		out = append(out, outputViolation{"EL-2", fmt.Sprintf("an error has %d bytes of message and metadata, more than the limit of %d", size, errorMaxBytes)})
	}
	return out
}

// logViolations returns the violations of EL-4 in the log lines of one
// process. defined holds the events of the events definition.
func logViolations(defined map[string]logEvent, lines []outputLine) []outputViolation {
	var out []outputViolation
	for _, l := range lines {
		if l.fields == nil {
			out = append(out, outputViolation{"EL-4", fmt.Sprintf("the log line %q is not one JSON object", l.text)})
			continue
		}
		level, _ := l.fields["level"].(string)
		if !slices.Contains(logLevels, level) {
			out = append(out, outputViolation{"EL-4", fmt.Sprintf("the log line %q has no level of %v", l.text, logLevels)})
			continue
		}
		if level == "debug" {
			continue
		}
		name, _ := l.fields["event"].(string)
		if _, ok := defined[name]; !ok {
			out = append(out, outputViolation{"EL-4", fmt.Sprintf("the log line %q at the level %s has no event of the events definition", l.text, level)})
		}
	}
	return out
}

// processViolations returns the violations of EL-1 and EL-4 in the output of
// one osmia process.
func processViolations(defined map[string]logEvent, stdout, stderr []outputLine) []outputViolation {
	out := logViolations(defined, stdout)
	for _, l := range stdout {
		out = append(out, outputLeaks("a log line", l.text)...)
	}
	for _, l := range stderr {
		out = append(out, outputLeaks("a line of stderr", l.text)...)
	}
	return out
}

// outputCheck is the output check of the test run.
var outputCheck = &outputChecker{watched: map[*process]bool{}}

// outputChecker collects what the output check found since the last
// summary.
type outputChecker struct {
	mu sync.Mutex
	// watched holds the osmia processes whose output is not checked yet.
	watched map[*process]bool
	// processes and errors count the processes and the errors that the check
	// checked.
	processes, errors int
	// violations are the violations that the check found, each with the name
	// of the test that caused it.
	violations []string
}

// watch makes the check check the output of the osmia process p when the
// test that started it ends.
func (c *outputChecker) watch(p *process) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.watched[p] = true
}

// checkProcess checks the output of p, after p has exited, when p is an osmia
// process. It fails t for each violation.
func (c *outputChecker) checkProcess(t *testing.T, p *process) {
	t.Helper()
	c.mu.Lock()
	watched := c.watched[p]
	delete(c.watched, p)
	c.mu.Unlock()
	if !watched {
		return
	}
	c.report(t, processViolations(definedEvents(t), p.stdoutLines(), p.stderrLines()), 1, 0)
}

// checkError checks the error ce that a call of method returned. It fails t
// for each violation.
func (c *outputChecker) checkError(t *testing.T, method string, ce *connect.Error) {
	t.Helper()
	var metadata map[string]string
	for _, d := range ce.Details() {
		m, err := connectproto.UnmarshalErrorDetail(d)
		if err != nil {
			t.Errorf("decode a detail of the error of %s: %v", method, err)
			continue
		}
		if info, ok := m.(*errdetails.ErrorInfo); ok {
			metadata = info.GetMetadata()
		}
	}
	vs := errorViolations(ce.Message(), metadata)
	for i := range vs {
		vs[i].detail = method + ": " + vs[i].detail
	}
	c.report(t, vs, 0, 1)
}

// report records what one check of t found, and fails t for each violation.
func (c *outputChecker) report(t *testing.T, vs []outputViolation, processes, errs int) {
	t.Helper()
	c.mu.Lock()
	defer c.mu.Unlock()
	c.processes += processes
	c.errors += errs
	for _, v := range vs {
		t.Errorf("output check: %v", v)
		c.violations = append(c.violations, t.Name()+": "+v.String())
	}
}

// summary returns what the check found since the last summary, and starts
// the next summary from nothing.
func (c *outputChecker) summary() (processes, errs int, violations []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	processes, errs, violations = c.processes, c.errors, c.violations
	c.processes, c.errors, c.violations = 0, 0, nil
	return processes, errs, violations
}

// TestOutputCheckOfEveryTest reports what the output check found over every
// test. It is a parallel top-level test, so it runs after every top-level test
// that is not parallel has ended, with its subtests and its cleanups.
func TestOutputCheckOfEveryTest(t *testing.T) {
	t.Parallel()
	processes, errs, violations := outputCheck.summary()
	if processes == 0 {
		t.Skip("no test before this one started osmia")
	}
	for _, v := range violations {
		t.Errorf("output check: %s", v)
	}
	if len(violations) > 0 {
		return
	}
	t.Logf("the output check found no violation in the output of %d osmia processes and in %d errors", processes, errs)
	t.Logf("covers invariant EL-1")
	t.Logf("covers invariant EL-4")
	if errs > 0 {
		t.Logf("covers invariant EL-2")
	}
}

// TestRunnerOutputCheckReportsViolations gives the output check output that
// breaks each invariant, and checks that it reports the violation. It also
// gives it output that breaks none, and checks that it reports nothing.
func TestRunnerOutputCheckReportsViolations(t *testing.T) {
	defined := definedEvents(t)
	// line decodes text as the runner decodes each line that a process writes.
	line := func(text string) outputLine {
		var p process
		var lines []outputLine
		p.addLine(&lines, []byte(text))
		return lines[0]
	}
	started := `{"time":"2026-11-30T01:23:45Z","level":"info","event":"server_started","message":"server started"}`
	cases := []struct {
		name   string
		got    []outputViolation
		wantEL string
	}{
		{"no violation in log lines", processViolations(defined, []outputLine{
			line(started),
			line(`{"time":"2026-11-30T01:23:45Z","level":"debug","message":"detail"}`),
		}, nil), ""},
		{"no violation in an error", errorViolations("internal error, trace ID 0123456789abcdef0123456789abcdef",
			map[string]string{"table": "public.users"}), ""},
		{"error of the limit size", errorViolations(strings.Repeat("x", errorMaxBytes-2), map[string]string{"a": "b"}), ""},

		{"secret in a log line", processViolations(defined, []outputLine{
			line(`{"time":"2026-11-30T01:23:45Z","level":"error","event":"startup_failed","message":"server did not start","error":"bad token ` + markerAdminToken + `"}`),
		}, nil), "EL-1"},
		{"data value in a debug line", processViolations(defined, []outputLine{
			line(`{"time":"2026-11-30T01:23:45Z","level":"debug","message":"statement","sql":"SELECT '` + markerSQLLiteral + `'"}`),
		}, nil), "EL-1"},
		{"data value in base64 in a log line", processViolations(defined, []outputLine{
			line(`{"time":"2026-11-30T01:23:45Z","level":"debug","message":"payload","payload":"` +
				base64.StdEncoding.EncodeToString([]byte(markerPayload)) + `"}`),
		}, nil), "EL-1"},
		{"secret on stderr", processViolations(defined, []outputLine{line(started)},
			[]outputLine{line("token " + markerAuthorization)}), "EL-1"},
		{"data value in the message of an error", errorViolations("the key "+markerParameter+" exists", nil), "EL-1"},
		{"data value in the metadata of an error", errorViolations("unique constraint is violated",
			map[string]string{"key": markerIdempotencyKey}), "EL-1"},

		{"error over the limit", errorViolations(strings.Repeat("x", errorMaxBytes+1), nil), "EL-2"},
		{"error over the limit with metadata", errorViolations(strings.Repeat("x", errorMaxBytes-2),
			map[string]string{"ab": "c"}), "EL-2"},

		{"log line that is not JSON", processViolations(defined, []outputLine{line("server started")}, nil), "EL-4"},
		{"log line that is a JSON array", processViolations(defined, []outputLine{line(`["info","server_started"]`)}, nil), "EL-4"},
		{"log line with no level", processViolations(defined, []outputLine{
			line(`{"time":"2026-11-30T01:23:45Z","event":"server_started","message":"server started"}`),
		}, nil), "EL-4"},
		{"info line with no event", processViolations(defined, []outputLine{
			line(`{"time":"2026-11-30T01:23:45Z","level":"info","message":"serving"}`),
		}, nil), "EL-4"},
		{"warn line with an event that is not in the list", processViolations(defined, []outputLine{
			line(`{"time":"2026-11-30T01:23:45Z","level":"warn","event":"status_report","message":"status"}`),
		}, nil), "EL-4"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if tc.wantEL == "" {
				if len(tc.got) != 0 {
					t.Errorf("the output check reported %v, want no violation", tc.got)
				}
				return
			}
			if len(tc.got) == 0 {
				t.Fatalf("the output check reported no violation, want a violation of %s", tc.wantEL)
			}
			for _, v := range tc.got {
				if v.invariant != tc.wantEL {
					t.Errorf("the output check reported %v, want only violations of %s", v, tc.wantEL)
				}
			}
		})
	}
}
