package conformance

import (
	"context"
	"errors"
	"net"
	"os"
	"slices"
	"syscall"
	"testing"
	"time"

	"connectrpc.com/connect/v2"
)

// osmiaServer is an osmia server that a test started with startServer.
type osmiaServer struct {
	p    *process
	addr string
}

// startServer starts the osmia binary with --in-memory, on a free port of
// 127.0.0.1, and with args after them. It returns when the port accepts
// connections. When the test ends, it stops the server with SIGTERM, and
// fails the test when the server does not exit with 0.
func startServer(t *testing.T, args ...string) *osmiaServer {
	t.Helper()
	addr := freeAddress(t)
	s := &osmiaServer{addr: addr}
	s.p = startOsmia(t, append([]string{"--in-memory", "--listen", addr}, args...), nil)
	t.Cleanup(func() {
		select {
		case <-s.p.exited:
			return
		default:
		}
		if code := s.stop(t); code != 0 {
			t.Errorf("osmia exited with %d after SIGTERM, want 0", code)
		}
	})
	s.waitForPort(t)
	return s
}

// freeAddress returns an address of 127.0.0.1 with a port that no one
// listens on.
func freeAddress(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("find a free port: %v", err)
	}
	addr := ln.Addr().String()
	if err := ln.Close(); err != nil {
		t.Fatalf("close the listener of the free port: %v", err)
	}
	return addr
}

// retryPause is the time between two tries to connect to the server.
const retryPause = 10 * time.Millisecond

// waitForPort returns when the port of the server accepts a connection. It
// fails the test when the server exits first.
func (s *osmiaServer) waitForPort(t *testing.T) {
	t.Helper()
	var d net.Dialer
	for {
		conn, err := d.DialContext(t.Context(), "tcp", s.addr)
		if err == nil {
			if err := conn.Close(); err != nil {
				t.Fatalf("close the connection to %s: %v", s.addr, err)
			}
			return
		}
		pause, cancel := context.WithTimeout(t.Context(), retryPause)
		select {
		case <-s.p.exited:
			cancel()
			t.Fatalf("osmia exited with %d before %s accepted a connection", s.p.wait(t), s.addr)
		case <-pause.Done():
			cancel()
		}
		if t.Context().Err() != nil {
			t.Fatalf("%s did not accept a connection: %v", s.addr, err)
		}
	}
}

// baseURL returns the URL of the server.
func (s *osmiaServer) baseURL() string { return "http://" + s.addr }

// stop sends SIGTERM to the server, and returns its exit code.
func (s *osmiaServer) stop(t *testing.T) int {
	t.Helper()
	if err := s.p.proc.Signal(syscall.SIGTERM); err != nil && !errors.Is(err, os.ErrProcessDone) {
		t.Fatalf("send SIGTERM to osmia: %v", err)
	}
	return s.p.wait(t)
}

func TestServerAnswersAndStopsOnSIGTERM(t *testing.T) {
	runScenario(t, scenario{
		entryPoints: entryPoints,
		run: func(t *testing.T, c combination) {
			s := startServer(t)
			got := newClient(t, s, c.entryPoint).getServerInfo(t)
			if got.code != connect.CodeUnimplemented && got.code != 0 {
				t.Errorf("GetServerInfo = %+v, want a response or UNIMPLEMENTED", got)
			}
			if code := s.stop(t); code != 0 {
				t.Errorf("osmia exited with %d after SIGTERM, want 0", code)
			}
			lines := s.p.logLines()
			if !slices.ContainsFunc(lines, func(l outputLine) bool {
				return l.fields["event"] == "server_started" && l.fields["address"] == s.addr
			}) {
				t.Errorf("no log line of server_started with the address %s: %q", s.addr, lines)
			}
			if len(lines) == 0 || lines[len(lines)-1].fields["event"] != "server_stopped" {
				t.Errorf("the last log line is not server_stopped: %q", lines)
			}
		},
	})
}
