package conformance

import (
	"maps"
	"strings"
	"testing"

	"connectrpc.com/connect/v2"
	osmiav1 "github.com/osmiadb/osmia/api/go/osmia/v1"
)

// requestMaxBytes is the limit of the size of a request.
const requestMaxBytes = 64 << 20

// A request whose message is larger than 64 MiB fails with
// SIZE_LIMIT_EXCEEDED and limit=request. The server then serves the next
// request.
func TestARequestOverTheSizeLimitFails(t *testing.T) {
	parallel(t)
	runScenario(t, scenario{
		entryPoints:    entryPoints,
		configurations: []configuration{configInMemory, configSingleNode},
		run: func(t *testing.T, c combination) {
			s := startIn(t, c.configuration)
			cl := newClient(t, s, c.entryPoint)
			big := strings.Repeat(markerParameter, requestMaxBytes/len(markerParameter)+1)
			got := cl.executeTx(t, &osmiav1.ExecuteTxRequest{Statements: []*osmiav1.SqlStep{
				{Sql: "SELECT * FROM accounts", Params: []*osmiav1.Value{stringValue(big)}},
			}})
			if got.code != connect.CodeResourceExhausted || got.reason != "SIZE_LIMIT_EXCEEDED" || !maps.Equal(got.metadata, map[string]string{"limit": "request"}) {
				t.Errorf("ExecuteTx with %d bytes in a parameter = %v, want RESOURCE_EXHAUSTED with SIZE_LIMIT_EXCEEDED and limit=request", len(big), got)
			}
			if got := cl.getServerInfo(t); got.code != 0 {
				t.Errorf("GetServerInfo after the large request = %v, want a response", got)
			}
			t.Logf("covers reason SIZE_LIMIT_EXCEEDED")
			t.Logf("covers metadata limit")
			t.Logf("covers metadata_value limit=request")
			t.Logf("covers limit/over リクエストと応答（Query を除く）")
		},
	})
}
