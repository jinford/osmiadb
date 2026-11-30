package conformance

import (
	"net/http"
	"testing"

	"connectrpc.com/connect/v2"
)

// While the server starts, its port is open. /healthz and /metrics answer
// 200, /readyz and /leaderz answer 503, and each RPC fails with
// LEADER_UNAVAILABLE. After
// the start, /readyz and /leaderz answer 200.
//
// The test-only build stalls the start before the server opens its data, as
// a long replay of the WAL would. The server writes the line of
// server_started only after the start, so the test cannot learn a port that
// the operating system chose. The server listens on its default address.
func TestHealthWhileTheServerStarts(t *testing.T) {
	parallel(t)
	useDefaultAddress(t)
	p, control := startControlled(t, []string{"--in-memory"})
	control(`{"op":"fault","kind":"disk","name":"startup_stall","on":true}`)
	control(`{"op":"resume"}`)
	for !connects(t, defaultAddress) {
		select {
		case <-p.exited:
			t.Fatalf("osmia exited with %d before it listened on %s", p.wait(t), defaultAddress)
		default:
		}
	}

	starting := &osmiaServer{addr: defaultAddress}
	for path, want := range map[string]int{"/healthz": http.StatusOK, "/readyz": http.StatusServiceUnavailable, "/leaderz": http.StatusServiceUnavailable} {
		if got := endpointsGet(t, starting, path).status; got != want {
			t.Errorf("GET %s while the server starts = %d, want %d", path, got, want)
		}
		t.Logf("covers endpoint %s", path)
	}
	if got := endpointsGet(t, starting, "/metrics").status; got != http.StatusOK {
		t.Errorf("GET /metrics while the server starts = %d, want 200", got)
	}
	t.Logf("covers endpoint /metrics")
	for _, e := range entryPoints {
		got := newClient(t, starting, e).getServerInfo(t)
		if got.code != connect.CodeUnavailable || got.reason != "LEADER_UNAVAILABLE" {
			t.Errorf("GetServerInfo on %s while the server starts = %+v, want UNAVAILABLE with the reason LEADER_UNAVAILABLE", e, got)
		}
	}
	t.Logf("covers reason LEADER_UNAVAILABLE")

	control(`{"op":"fault","kind":"disk","name":"startup_stall","on":false}`)
	s := awaitServer(t, p)
	for _, path := range []string{"/healthz", "/readyz", "/leaderz"} {
		if got := endpointsGet(t, s, path).status; got != http.StatusOK {
			t.Errorf("GET %s after the start = %d, want 200", path, got)
		}
	}
}
