package conformance

import (
	"testing"

	"connectrpc.com/connect/v2"
	osmiav1 "github.com/osmiadb/osmia/api/go/osmia/v1"
)

// This server has no Append-Only table: a batch with structured appends
// fails with UNIMPLEMENTED and writes nothing, also when its statements are
// valid.
func TestStructuredAppendsFailWithUnimplemented(t *testing.T) {
	parallel(t)
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory, configSingleNode},
		sends:          batchOnly("an interactive transaction has no structured appends"),
		run: func(t *testing.T, c combination) {
			s := startIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			cl.execDDL(t, sqlStep("CREATE TABLE facts (id INT64, PRIMARY KEY (id))"))
			got := cl.executeTx(t, &osmiav1.ExecuteTxRequest{
				Statements: []*osmiav1.SqlStep{sqlStep("INSERT INTO facts (id) VALUES (1)")},
				Appends: []*osmiav1.AppendBatch{{
					Table:   "facts",
					Columns: []string{"id"},
					Rows:    []*osmiav1.Row{values(int64Value(2))},
				}},
			})
			checkFailure(t, "ExecuteTx with appends", got, failure{code: connect.CodeUnimplemented})
			cl.checkBoth(t, "SELECT id FROM facts", nil, cols("id", "INT64"), nil, false)
		},
	})
}

// This server has no Append-Only table and does not run the functions of
// time series and of quantiles: CREATE APPEND ONLY TABLE and a call of one
// of the functions fail with UNIMPLEMENTED.
func TestAppendOnlyTablesAndTheirFunctionsFailWithUnimplemented(t *testing.T) {
	parallel(t)
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory, configSingleNode},
		sends:          eachSendMode,
		run: func(t *testing.T, c combination) {
			s := startIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			cl.execDDL(t, sqlStep("CREATE TABLE samples (id INT64, at TIMESTAMP, ms FLOAT64, PRIMARY KEY (id))"))
			want := failure{code: connect.CodeUnimplemented}
			cl.execDDLFails(t, want, sqlStep("CREATE APPEND ONLY TABLE events (at TIMESTAMP, TIME INDEX (at))"))
			for _, sql := range []string{
				"SELECT date_trunc('day', at) FROM samples",
				"SELECT date_trunc('day', at, 'Asia/Tokyo') FROM samples",
				"SELECT time_bucket(INTERVAL '5 minutes', at) FROM samples",
				"SELECT date_part('dow', at) FROM samples",
				"SELECT percentile(ms, 0.95) FROM samples",
			} {
				cl.fails(t, want, sqlStep(sql))
			}
		},
	})
}
