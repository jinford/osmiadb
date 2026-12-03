package conformance

import (
	"testing"

	"connectrpc.com/connect/v2"
	osmiav1 "github.com/osmiadb/osmia/api/go/osmia/v1"
)

// getShardMap calls GetShardMap.
func (c *client) getShardMap(t *testing.T) outcome {
	t.Helper()
	res, err := c.db.GetShardMap(t.Context(), &osmiav1.GetShardMapRequest{})
	return record(t, "GetShardMap", res, err)
}

// This server has a single shard and no ShardMap, so GetShardMap fails
// with UNIMPLEMENTED, with no reason.
func TestGetShardMapFailsWithUnimplemented(t *testing.T) {
	parallel(t)
	runScenario(t, scenario{
		entryPoints: entryPoints,
		run: func(t *testing.T, c combination) {
			s := startServer(t)
			got := newClient(t, s, c.entryPoint).getShardMap(t)
			if got.code != connect.CodeUnimplemented || got.reason != "" || len(got.metadata) != 0 {
				t.Errorf("GetShardMap = %+v, want UNIMPLEMENTED without google.rpc.ErrorInfo", got)
			}
		},
	})
}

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
			cl.batch(t, sqlStep("CREATE TABLE facts (id INT64, PRIMARY KEY (id))"))
			got := cl.executeTx(t, &osmiav1.ExecuteTxRequest{
				Statements: []*osmiav1.SqlStep{sqlStep("INSERT INTO facts VALUES (1)")},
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
			cl.batch(t, sqlStep("CREATE TABLE samples (id INT64, at TIMESTAMP, ms FLOAT64, PRIMARY KEY (id))"))
			want := failure{code: connect.CodeUnimplemented}
			for _, sql := range []string{
				"CREATE APPEND ONLY TABLE events (at TIMESTAMP, TIME INDEX (at))",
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
