package conformance

import (
	"maps"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	osmiav1 "github.com/osmiadb/osmia/api/go/osmia/v1"
	"google.golang.org/protobuf/proto"
)

// requestMaxBytes is the limit of the size of a request, counted in the
// bytes of its Protobuf encoding.
const requestMaxBytes = 64 << 20

// statementPadBytes is the number of the spaces after the SQL of each
// statement of sizedRequest. It keeps each statement below the limit of the
// size of a statement.
const statementPadBytes = 1<<20 - 1<<10

// sizedRequest returns a request whose Protobuf encoding has n bytes: a
// batch of statements that read the table accounts, each with spaces after
// its SQL.
func sizedRequest(t *testing.T, n int) *osmiav1.ExecuteTxRequest {
	t.Helper()
	const sql = "SELECT * FROM accounts"
	req := &osmiav1.ExecuteTxRequest{}
	for proto.Size(req) < n {
		req.Statements = append(req.Statements, &osmiav1.SqlStep{Sql: sql + strings.Repeat(" ", statementPadBytes)})
	}
	last := req.Statements[len(req.Statements)-1]
	for size := proto.Size(req); size != n; size = proto.Size(req) {
		pad := len(last.Sql) - len(sql) - (size - n)
		if pad < 0 {
			t.Fatalf("no request of %d bytes: the last statement cannot lose %d bytes", n, size-n)
		}
		last.Sql = sql + strings.Repeat(" ", pad)
	}
	return req
}

// A request whose Protobuf encoding has exactly 64 MiB runs. One with a
// byte more fails with SIZE_LIMIT_EXCEEDED and limit=request, on both entry
// points, as both count the Protobuf encoding. The server then serves the
// next request.
func TestARequestOverTheSizeLimitFails(t *testing.T) {
	parallel(t)
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory, configSingleNode},
		run: func(t *testing.T, c combination) {
			largeMessages.Lock()
			defer largeMessages.Unlock()
			s := startIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			if got := cl.executeTx(t, &osmiav1.ExecuteTxRequest{Statements: []*osmiav1.SqlStep{{Sql: createAccounts}}}); got.code != 0 {
				t.Fatalf("ExecuteTx of CREATE TABLE = %v, want a response", got)
			}
			at := sizedRequest(t, requestMaxBytes)
			got, res := cl.executeTxResponse(t, at)
			if got.code != 0 || len(res.GetResults()) != len(at.GetStatements()) {
				t.Errorf("ExecuteTx of %d bytes = %v, want a result for each of its %d statements", requestMaxBytes, got, len(at.GetStatements()))
			}
			t.Logf("covers limit/at リクエスト（Query を含む）と応答（Query を除く）")
			got = cl.executeTx(t, sizedRequest(t, requestMaxBytes+1))
			if got.code != connect.CodeResourceExhausted || got.reason != "SIZE_LIMIT_EXCEEDED" || !maps.Equal(got.metadata, map[string]string{"limit": "request"}) {
				t.Errorf("ExecuteTx of %d bytes = %v, want RESOURCE_EXHAUSTED with SIZE_LIMIT_EXCEEDED and limit=request", requestMaxBytes+1, got)
			}
			if got := cl.getServerInfo(t); got.code != 0 {
				t.Errorf("GetServerInfo after the large request = %v, want a response", got)
			}
			t.Logf("covers reason SIZE_LIMIT_EXCEEDED")
			t.Logf("covers metadata limit")
			t.Logf("covers metadata_value limit=request")
			t.Logf("covers limit/over リクエスト（Query を含む）と応答（Query を除く）")
		},
	})
}
