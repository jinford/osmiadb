package main

import (
	"maps"
	"strings"
	"testing"
)

const (
	reasonsSchemaFile = "proto/osmia/defs/v1/reasons.proto"
	reasonsDoc        = "docs/design/api.ja.md"
)

func TestChangeInTheListOfErrors(t *testing.T) {
	t.Parallel()
	dir := generatedTree(t)
	replace(t, dir, reasonsPath, "The slots for jobs are full", "Every slot for jobs is in use")
	code, out := runDefgen(t, dir, "-check")
	want := "defgen: docs/design/api.ja.md differs from a fresh generation\n" +
		"defgen: run \"go run ./tools/defgen\" to regenerate the outputs\n"
	if code != exitFailure || out != want {
		t.Errorf("defgen -check exited with %d:\n%s\nwant:\n%s", code, out, want)
	}

	replace(t, dir, reasonsPath, "code: ABORTED", "code: UNAVAILABLE")
	code, out = runDefgen(t, dir, "-check")
	want = "defgen: api/go/reasons/zz_generated.go differs from a fresh generation\n" +
		"defgen: docs/design/api.ja.md differs from a fresh generation\n" +
		"defgen: internal/gen/defs/reasons/zz_generated.go differs from a fresh generation\n" +
		"defgen: run \"go run ./tools/defgen\" to regenerate the outputs\n"
	if code != exitFailure || out != want {
		t.Errorf("defgen -check exited with %d:\n%s\nwant:\n%s", code, out, want)
	}
}

func TestRendersTheListOfErrors(t *testing.T) {
	t.Parallel()
	doc := readFile(t, "../../"+reasonsDoc)
	for _, row := range []string{
		"| `TX_CONFLICT` | `ABORTED` | An interactive transaction had a conflict. Or, a batch transaction that runs for a long time kept having conflicts | Retries automatically |\n",
		"| — | `UNAUTHENTICATED` | The authentication failed | Retries with a new token when the application gives a callback that gets a token |\n",
		"| `stepIndex` | The number of the statement that failed. It is the position in the `statements` of `ExecuteTx`, counted from 0 | Errors in running a statement |\n",
		"| `limit` | The limit that was exceeded. One of `row`, `request`, `response`, `event` | `SIZE_LIMIT_EXCEEDED` |\n",
	} {
		if !strings.Contains(doc, row) {
			t.Errorf("%s has no row %q", reasonsDoc, row)
		}
	}
}

func TestRejectsABrokenListOfErrors(t *testing.T) {
	t.Parallel()
	const (
		errorsBegin = "<!-- defgen begin: defs/reasons.txtpb#errors -->\n"
		errorsEnd   = "<!-- defgen end: defs/reasons.txtpb#errors -->\n"
	)
	edit := func(name, old, new string) func(t *testing.T, dir string) {
		return func(t *testing.T, dir string) { replace(t, dir, name, old, new) }
	}
	// Each needle is the first one in the file.
	tests := []struct {
		name string
		edit func(t *testing.T, dir string)
		want string
	}{
		{
			name: "an error with no gRPC code",
			edit: edit(reasonsPath, "  code: ABORTED\n", ""),
			want: "defs/reasons.txtpb: error 1: the field code must be a gRPC code other than OK",
		},
		{
			name: "an error with the gRPC code OK",
			edit: edit(reasonsPath, "code: ABORTED", "code: OK"),
			want: "defs/reasons.txtpb: error 1: the field code must be a gRPC code other than OK",
		},
		{
			name: "an error with no retry",
			edit: edit(reasonsPath, "  retry: RETRY_ALWAYS\n", ""),
			want: "defs/reasons.txtpb: error 1: the field retry must be a value of osmia.defs.v1.Retry other than the zero value",
		},
		{
			name: "an error with no situation",
			edit: edit(reasonsPath, `situation: "A follower got the request. The `+"`metadata`"+` has the address of the leader"`, `situation: ""`),
			want: "defs/reasons.txtpb: error 2: the field situation is empty",
		},
		{
			name: "an error with a line break in the situation",
			edit: edit(reasonsPath, "A follower got the request.", `A follower\ngot the request.`),
			want: "defs/reasons.txtpb: error 2: the field situation has a line break, but an item must fit in one row of a table",
		},
		{
			name: "an error with a name that is not valid",
			edit: edit(reasonsPath, `name: "NOT_LEADER"`, `name: "NOT LEADER"`),
			want: `defs/reasons.txtpb: error 2: the name "NOT LEADER" must be letters and digits`,
		},
		{
			name: "a reason with two gRPC codes",
			edit: edit(reasonsPath, `name: "LEADER_UNAVAILABLE"`+"\n  code: UNAVAILABLE", `name: "TX_CONFLICT"`+"\n  code: UNAVAILABLE"),
			want: "defs/reasons.txtpb: error 3: the reason TX_CONFLICT has the gRPC code UNAVAILABLE, but error 1 gives it the gRPC code ABORTED; one reason always has the same gRPC code",
		},
		{
			name: "a reason that is not unique",
			edit: edit(reasonsPath, `name: "LEADER_UNAVAILABLE"`, `name: "NOT_LEADER"`),
			want: "defs/reasons.txtpb: error 3: the reason NOT_LEADER is not unique; error 2 has it",
		},
		{
			name: "two errors with no reason and one gRPC code",
			edit: edit(reasonsPath, "code: PERMISSION_DENIED", "code: CANCELLED"),
			want: "defs/reasons.txtpb: error 33: the gRPC code CANCELLED has two errors with no reason; error 32 is the other",
		},
		{
			name: "a reason that gives an identifier of the Go code",
			edit: edit(reasonsPath, `name: "DIVISION_BY_ZERO"`, `name: "LOOKUP"`),
			want: "defs/reasons.txtpb: the reason LOOKUP gives the Go identifier Lookup, which the Go code of the list also gives",
		},
		{
			name: "a reason that gives the identifier of a value of Retry",
			edit: edit(reasonsPath, `name: "DIVISION_BY_ZERO"`, `name: "RETRY_NEVER"`),
			want: "defs/reasons.txtpb: the reason RETRY_NEVER gives the Go identifier RetryNever, which the value RETRY_NEVER also gives",
		},
		{
			name: "a reason that gives the identifier of an error with no reason",
			edit: edit(reasonsPath, `name: "DIVISION_BY_ZERO"`, `name: "INTERNAL"`),
			want: "defs/reasons.txtpb: the error with the gRPC code INTERNAL and no reason gives the Go identifier Internal, which the reason INTERNAL also gives",
		},
		{
			name: "a metadata field with a reason that no error has",
			edit: edit(reasonsPath, `reasons: "NOT_LEADER"`, `reasons: "NOT_A_LEADER"`),
			want: "defs/reasons.txtpb: metadata field 9: the reason NOT_A_LEADER of leaderAddress is not the reason of an error in the list",
		},
		{
			name: "a metadata field with the same reason twice",
			edit: edit(reasonsPath, `reasons: "NOT_LEADER"`, `reasons: "NOT_LEADER"`+"\n  reasons: \"NOT_LEADER\""),
			want: "defs/reasons.txtpb: metadata field 9: the reason NOT_LEADER is in the reasons of leaderAddress twice",
		},
		{
			name: "a metadata field with both reasons and errors in words",
			edit: edit(reasonsPath, `reasons: "NOT_LEADER"`, `reasons: "NOT_LEADER"`+"\n  errors_with_field: \"Errors of a follower\""),
			want: "defs/reasons.txtpb: metadata field 9: the field leaderAddress must have either reasons or errors_with_field, and not both",
		},
		{
			name: "a metadata field with neither reasons nor errors in words",
			edit: edit(reasonsPath, "  reasons: \"NOT_LEADER\"\n", ""),
			want: "defs/reasons.txtpb: metadata field 9: the field leaderAddress must have either reasons or errors_with_field, and not both",
		},
		{
			name: "a metadata field with no description",
			edit: edit(reasonsPath, `description: "The address of the leader for clients"`, `description: ""`),
			want: "defs/reasons.txtpb: metadata field 9: the field description of leaderAddress is empty",
		},
		{
			name: "a metadata field with a line break",
			edit: edit(reasonsPath, "The address of the leader", `The address\nof the leader`),
			want: "defs/reasons.txtpb: metadata field 9: a field of leaderAddress has a line break, but an item must fit in one row of a table",
		},
		{
			name: "a metadata field with a name that is not valid",
			edit: edit(reasonsPath, `name: "leaderAddress"`, `name: "leader address"`),
			want: `defs/reasons.txtpb: metadata field 9: the name "leader address" must be letters and digits`,
		},
		{
			name: "a metadata field with a name that is not unique",
			edit: edit(reasonsPath, `name: "leaderAddress"`, `name: "column"`),
			want: `defs/reasons.txtpb: metadata field 9: the name "column" is not unique; metadata field 8 has it`,
		},
		{
			name: "a metadata field with a value that is not unique",
			edit: edit(reasonsPath, `values: "request"`, `values: "row"`),
			want: `defs/reasons.txtpb: metadata field 10: the value "row" of limit is not unique`,
		},
		{
			name: "a metadata field with a value that cannot be in a code span",
			edit: edit(reasonsPath, `values: "request"`, "values: \"`request`\""),
			want: "defs/reasons.txtpb: metadata field 10: the value \"`request`\" of limit must not be empty, and must have no \"`\" and no line break, because it is in a code span",
		},
		{
			name: "a metadata field that gives the identifier of another field",
			edit: edit(reasonsPath, `name: "jobId"`, `name: "leader_address"`),
			want: "defs/reasons.txtpb: the metadata field leader_address gives the Go identifier MetadataLeaderAddress, which the metadata field leaderAddress also gives",
		},
		{
			name: "a value of Retry with no comment",
			edit: edit(reasonsSchemaFile, "  // Does not retry\n", ""),
			want: "defs/reasons.txtpb: the value osmia.defs.v1.RETRY_NEVER must have a leading comment of one line, because the comment is the text of the table",
		},
		{
			name: "a value of Retry with a comment of two lines",
			edit: edit(reasonsSchemaFile, "  // Does not retry\n", "  // Does not\n  // retry\n"),
			want: "defs/reasons.txtpb: the value osmia.defs.v1.RETRY_NEVER must have a leading comment of one line",
		},
		{
			name: "a schema without a value of Retry that the retry for a gRPC code alone uses",
			edit: edit(reasonsSchemaFile, "RETRY_IF_IDEMPOTENCY_KEY = 2;", "RETRY_IF_KEY = 2;"),
			want: "defs/reasons.txtpb: the retry RETRY_IF_IDEMPOTENCY_KEY for a gRPC code alone is not a value of the enum Retry other than the zero value",
		},
		{
			name: "a schema without the value of Retry for the other gRPC codes",
			edit: edit(reasonsSchemaFile, "RETRY_NEVER = 4;", "RETRY_NO = 4;"),
			want: "defs/reasons.txtpb: the retry RETRY_NEVER for a gRPC code alone is not a value of the enum Retry other than the zero value",
		},
		{
			name: "a schema with no field for the situation",
			edit: edit(reasonsSchemaFile, "string situation = 3;", "string when = 3;"),
			want: "defs/reasons.txtpb: the message osmia.defs.v1.Reason must have the field situation, a string",
		},
		{
			name: "a schema whose gRPC code is not google.rpc.Code",
			edit: edit(reasonsSchemaFile, "google.rpc.Code code = 2;", "Retry code = 2;"),
			want: "defs/reasons.txtpb: the field osmia.defs.v1.Reason.code must be a google.rpc.Code, not a osmia.defs.v1.Retry",
		},
		{
			name: "a range of the list of errors that names no table",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, reasonsDoc, errorsBegin, "<!-- defgen begin: defs/reasons.txtpb -->\n")
				replace(t, dir, reasonsDoc, errorsEnd, "<!-- defgen end: defs/reasons.txtpb -->\n")
			},
			want: "the source defs/reasons.txtpb must name a table of the list after \"#\": defs/reasons.txtpb#errors or defs/reasons.txtpb#metadata_fields",
		},
		{
			name: "a range of the list of errors that names an unknown table",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, reasonsDoc, errorsBegin, "<!-- defgen begin: defs/reasons.txtpb#codes -->\n")
				replace(t, dir, reasonsDoc, errorsEnd, "<!-- defgen end: defs/reasons.txtpb#codes -->\n")
			},
			want: "the source defs/reasons.txtpb#codes must name a table of the list",
		},
		{
			name: "a header row of the errors with too few columns",
			edit: edit(reasonsDoc, "| `reason` | gRPC コード | 返す場面 | 公式 SDK のやり直し |\n| --- | --- | --- | --- |\n", "| `reason` | gRPC コード | 返す場面 |\n| --- | --- | --- |\n"),
			want: "the header row has 3 columns, but an item of defs/reasons.txtpb#errors has 4 fields",
		},
		{
			name: "a range of a list with one table that names a table",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, "docs/colors.md", "<!-- defgen begin: defs/colors.txtpb -->\n", "<!-- defgen begin: defs/colors.txtpb#colors -->\n")
				replace(t, dir, "docs/colors.md", "<!-- defgen end: defs/colors.txtpb -->\n", "<!-- defgen end: defs/colors.txtpb#colors -->\n")
			},
			want: `docs/colors.md:5: the source defs/colors.txtpb#colors names a table, but the list defs/colors.txtpb has one table; remove "#colors"`,
		},
		{
			name: "a range of a proto file that names a table",
			edit: func(t *testing.T, dir string) {
				replace(t, dir, "docs/colors.md", "<!-- defgen end: defs/colors.txtpb -->\n", "<!-- defgen end: defs/colors.txtpb -->\n\n<!-- defgen begin: proto/osmia/v1/test_service.proto#x -->\n<!-- defgen end: proto/osmia/v1/test_service.proto#x -->\n")
			},
			want: "docs/colors.md:10: the source proto/osmia/v1/test_service.proto#x names a table, but proto/osmia/v1/test_service.proto is not a list",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			dir := newTree(t)
			tt.edit(t, dir)
			before := snapshot(t, dir)

			code, out := runDefgen(t, dir)
			if code != exitFailure {
				t.Errorf("defgen exited with %d, want %d:\n%s", code, exitFailure, out)
			}
			if !strings.Contains(out, tt.want) {
				t.Errorf("the output does not contain %q:\n%s", tt.want, out)
			}
			if !maps.Equal(before, snapshot(t, dir)) {
				t.Error("defgen changed the tree")
			}
		})
	}
}
