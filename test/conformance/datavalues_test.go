package conformance

import (
	"errors"
	"io"
	"strconv"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	osmiav1 "github.com/osmiadb/osmia/api/go/osmia/v1"
)

// The tests in this file give the SQL statements marker values in their
// literals, their parameters, and the rows that they write and read. Each
// statement fails, and the output check looks for the markers in each error
// and in each log line.

// createMarked creates the table that holds the marker values. Its primary
// key is a STRING, so that a duplicate key is a marker value.
const createMarked = "CREATE TABLE marked (k STRING, n INT64, note Nullable(STRING), PRIMARY KEY (k))"

// markerIntegerSQL is markerInteger as an integer literal of SQL.
var markerIntegerSQL = strconv.FormatInt(markerInteger, 10)

// callError sends the statement step through method, ExecuteTx or Query, and
// returns the error that the client got. It records the outcome, so that the
// output check checks the error. It fails the test when the call does not
// fail.
func callError(t *testing.T, cl *client, method string, step *osmiav1.SqlStep) wireError {
	t.Helper()
	var err error
	switch method {
	case "ExecuteTx":
		var res *osmiav1.ExecuteTxResponse
		res, err = cl.db.ExecuteTx(t.Context(), &osmiav1.ExecuteTxRequest{Statements: []*osmiav1.SqlStep{step}})
		record(t, method, res, err)
	case "Query":
		err = queryError(t, cl, &osmiav1.QueryRequest{Sql: step.GetSql(), Params: step.GetParams()})
		record(t, method, nil, err)
	default:
		t.Fatalf("callError has no method %q", method)
	}
	if err == nil {
		t.Fatalf("%s of %q succeeded, want an error", method, step.GetSql())
	}
	return decodeError(t, err)
}

// queryError sends req through Query and reads the parts of the result. It
// returns the error of the call, or nil when every part arrived.
func queryError(t *testing.T, cl *client, req *osmiav1.QueryRequest) error {
	t.Helper()
	stream, err := cl.db.Query(t.Context(), req)
	if err != nil {
		return err
	}
	for {
		_, err := stream.Receive()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if cerr := stream.Close(); cerr != nil {
				t.Fatalf("close the stream of Query: %v", cerr)
			}
			return err
		}
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("close the stream of Query: %v", err)
	}
	return nil
}

// reasonOf returns the reason of the ErrorInfo of w, or "" when w has none.
func reasonOf(w wireError) string {
	if len(w.infos) == 0 {
		return ""
	}
	return w.infos[0].GetReason()
}

// Each SQL statement below fails, and has marker values in its literals, in
// its parameters, or in the rows that it reads. The output check finds none
// of them in the errors that the client gets, and in the log lines at the
// level debug. A TYPE_MISMATCH names the types, which the rule allows.
func TestMarkedDataValuesStayOutOfSQLErrorsAndLogs(t *testing.T) {
	parallel(t)
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory, configSingleNode},
		run: func(t *testing.T, c combination) {
			// At the level debug, the server writes a line for each request.
			// The rule covers every level.
			s := startIn(t, c.configuration, "--log-level", "debug")
			cl := newClient(t, s, c.entryPoint)
			lit := "'" + markerSQLLiteral + "'"
			str := stringValue(markerParameter)
			num := int64Value(markerInteger)
			cl.batch(t,
				sqlStep(createMarked),
				sqlStep("INSERT INTO marked VALUES ("+lit+", "+markerIntegerSQL+", "+lit+"), (?, ?, ?)", str, num, str),
			)

			both := []string{"ExecuteTx", "Query"}
			execOnly := []string{"ExecuteTx"}
			for _, cs := range []struct {
				what    string
				step    *osmiav1.SqlStep
				reason  string
				methods []string
			}{
				{"a key of a literal that a row has", sqlStep("INSERT INTO marked VALUES (" + lit + ", 1, NULL)"), "UNIQUE_VIOLATION", execOnly},
				{"a key of a parameter that a row has", sqlStep("INSERT INTO marked VALUES (?, ?, NULL)", str, num), "UNIQUE_VIOLATION", execOnly},
				{"a key that an update gives two rows", sqlStep("UPDATE marked SET k = " + lit), "UNIQUE_VIOLATION", execOnly},
				{"NULL in a column that does not allow NULL", sqlStep("INSERT INTO marked (k, note) VALUES (?, " + lit + ")", stringValue(markerParameter+"x")), "NOT_NULL_VIOLATION", execOnly},
				{"a parameter of another type", sqlStep("INSERT INTO marked VALUES (?, 1, NULL)", num), "TYPE_MISMATCH", execOnly},
				{"a literal of another type", sqlStep("SELECT k FROM marked WHERE n = " + lit), "TYPE_MISMATCH", both},
				{"a parameter of another type in WHERE", sqlStep("SELECT k FROM marked WHERE k = ?", num), "TYPE_MISMATCH", both},
				{"an integer literal out of range", sqlStep("SELECT " + markerIntegerSQL + "000000000 AS n"), "VALUE_OUT_OF_RANGE", both},
				{"a parameter that leaves the range", sqlStep("SELECT ? + 9223372036854775807 AS n", num), "VALUE_OUT_OF_RANGE", both},
				{"a value of a row that leaves the range", sqlStep("SELECT n + 9223372036854775807 AS s FROM marked"), "VALUE_OUT_OF_RANGE", both},
				{"a negative LIMIT", sqlStep("SELECT k FROM marked ORDER BY k LIMIT ?", int64Value(-markerInteger)), "INVALID_VALUE", both},
				{"two literals in a row", sqlStep("SELECT " + lit + " " + lit + " AS v"), "SQL_SYNTAX", both},
				{"a literal that does not end", sqlStep("SELECT k FROM marked WHERE k = " + lit[:len(lit)-1]), "SQL_SYNTAX", both},
				{"two integers in a row", sqlStep("SELECT " + markerIntegerSQL + " " + markerIntegerSQL + " AS v"), "SQL_SYNTAX", both},
				{"more values than parameters", sqlStep("SELECT k FROM marked WHERE k = ?", str, num), "INVALID_REQUEST", both},
				{"a missing column", sqlStep("SELECT k FROM marked WHERE nope = " + lit), "OBJECT_NOT_FOUND", both},
				{"an unbuilt form", sqlStep("SELECT k FROM marked WHERE note IN ("+lit+", ?)", str), "UNIMPLEMENTED", both},
			} {
				for _, method := range cs.methods {
					w := callError(t, cl, method, cs.step)
					reason := reasonOf(w)
					if cs.reason == "UNIMPLEMENTED" {
						// UNIMPLEMENTED has no reason: its code alone
						// identifies it.
						if w.code != connect.CodeUnimplemented || reason != "" {
							t.Errorf("%s of %s = %v %q %q, want the code %v", method, cs.what, w.code, reason, w.message, connect.CodeUnimplemented)
						}
						continue
					}
					if reason != cs.reason {
						t.Errorf("%s of %s = %v %q %q, want the reason %s", method, cs.what, w.code, reason, w.message, cs.reason)
					}
					if cs.reason == "TYPE_MISMATCH" && (!strings.Contains(w.message, "INT64") || !strings.Contains(w.message, "STRING")) {
						t.Errorf("%s of %s has the message %q, want the types INT64 and STRING", method, cs.what, w.message)
					}
				}
			}

			// The rows still hold the marker values: the server read them for
			// the statements above.
			cl.checkBoth(t, "SELECT k, n FROM marked ORDER BY k", nil,
				[]*osmiav1.Column{{Name: "k", Type: "STRING"}, {Name: "n", Type: "INT64"}},
				[]*osmiav1.Row{values(str, num), values(stringValue(markerSQLLiteral), num)}, true)

			if code := s.stop(t); code != 0 {
				t.Fatalf("osmia exited with %d after SIGTERM, want 0", code)
			}
			debug := 0
			for _, l := range s.p.logLines() {
				if l.fields["level"] == "debug" {
					debug++
				}
			}
			if debug == 0 {
				t.Errorf("osmia wrote no debug line at the level debug: %q", s.p.logLines())
			}
			secretsCheckLines(t, s.p)
		},
	})
}

// longName is a name of 3,000 bytes, longer than the limit of one error.
// Each block of ten letters has its number, so that a start of the name
// differs from a later part of it.
var longName = func() string {
	var b strings.Builder
	b.WriteString("long")
	for i := 0; b.Len() < 3000; i++ {
		b.WriteString("_" + strconv.Itoa(i) + "abcdefgh")
	}
	return b.String()
}()

// nameMaxBytes is the limit on the bytes of the name of an object.
const nameMaxBytes = 63

// A statement whose name is longer than the limit of one error fails with an
// error of at most that limit. The error holds the start of the name, cut,
// and not the whole name.
func TestALongNameIsCutInTheError(t *testing.T) {
	parallel(t)
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory, configSingleNode},
		run: func(t *testing.T, c combination) {
			s := startIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			cl.batch(t, sqlStep(createMarked))
			for _, sql := range []string{
				"SELECT * FROM " + longName,
				"SELECT * FROM " + longName + ".marked",
				"SELECT " + longName + " FROM marked",
				"UPDATE marked SET " + longName + " = 1",
			} {
				for _, method := range []string{"ExecuteTx", "Query"} {
					if method == "Query" && strings.HasPrefix(sql, "UPDATE") {
						continue
					}
					what := method + " of " + sql[:min(len(sql), 30)] + "..."
					w := callError(t, cl, method, sqlStep(sql))
					// A name of more than nameMaxBytes is not valid, and no
					// object has it. The error can report either fact.
					if r := reasonOf(w); r != "OBJECT_NOT_FOUND" && r != "INVALID_VALUE" {
						t.Errorf("%s = %v %q, want OBJECT_NOT_FOUND or INVALID_VALUE", what, w.code, r)
					}
					if size := errorSize(w); size > errorSizeLimit {
						t.Errorf("%s has %d bytes of message and metadata, want at most %d", what, size, errorSizeLimit)
					}
					texts := []string{w.message}
					for _, info := range w.infos {
						for _, v := range info.GetMetadata() {
							texts = append(texts, v)
						}
					}
					cut := false
					for _, text := range texts {
						if strings.Contains(text, longName) {
							t.Errorf("%s holds the whole name of %d bytes: %q", what, len(longName), text[:min(len(text), 80)])
						}
						if strings.Contains(text, longName[:nameMaxBytes]) {
							cut = true
						}
					}
					if !cut {
						t.Errorf("%s holds no start of the name of %d bytes: %q", what, nameMaxBytes, texts)
					}
				}
			}
		},
	})
}
