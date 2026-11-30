package server

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"io"
	"log/slog"
	"net"
	"net/http"
	"sync"
	"testing"
	"testing/synctest"

	"github.com/osmiadb/osmia/internal/clock"
	"github.com/osmiadb/osmia/internal/config"
	"github.com/osmiadb/osmia/internal/logging"
	"github.com/osmiadb/osmia/internal/metrics"
)

// pipeListener is a listener whose connections are pipes in memory. A
// connection of dial waits in the queue until Accept takes it, as a
// connection waits in the queue of a listener of the operating system.
type pipeListener struct {
	queue chan net.Conn
	once  sync.Once
}

func newPipeListener() *pipeListener { return &pipeListener{queue: make(chan net.Conn, 1)} }

// dial returns the client end of a new connection to the listener.
func (l *pipeListener) dial() net.Conn {
	client, server := net.Pipe()
	l.queue <- server
	return client
}

func (l *pipeListener) Accept() (net.Conn, error) {
	conn, ok := <-l.queue
	if !ok {
		return nil, net.ErrClosed
	}
	return conn, nil
}

func (l *pipeListener) Close() error {
	l.once.Do(func() { close(l.queue) })
	return nil
}

func (l *pipeListener) Addr() net.Addr { return pipeAddr{} }

// pipeAddr is the address of a pipeListener.
type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "pipe" }

// pipeGetServerInfo calls GetServerInfo with the Connect protocol on a new
// connection to ln, and returns the HTTP status of the answer.
func pipeGetServerInfo(t *testing.T, ln *pipeListener) int {
	t.Helper()
	conn := ln.dial()
	defer func() {
		if err := conn.Close(); err != nil {
			t.Errorf("close the connection: %v", err)
		}
	}()
	req := "POST /osmia.v1.DatabaseService/GetServerInfo HTTP/1.1\r\nHost: osmia\r\nContent-Type: application/json\r\nContent-Length: 2\r\n\r\n{}"
	if _, err := conn.Write([]byte(req)); err != nil {
		t.Fatalf("send GetServerInfo: %v", err)
	}
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("read the answer to GetServerInfo: %v", err)
	}
	if err := res.Body.Close(); err != nil {
		t.Fatalf("close the body of GetServerInfo: %v", err)
	}
	return res.StatusCode
}

// pipeGet sends GET p on a new connection to ln, and returns the status of
// the answer.
func pipeGet(t *testing.T, ln *pipeListener, p string) int {
	t.Helper()
	conn := ln.dial()
	defer func() {
		if err := conn.Close(); err != nil {
			t.Errorf("close the connection: %v", err)
		}
	}()
	if _, err := conn.Write([]byte("GET " + p + " HTTP/1.1\r\nHost: osmia\r\n\r\n")); err != nil {
		t.Fatalf("send GET %s: %v", p, err)
	}
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	if err != nil {
		t.Fatalf("read the answer to GET %s: %v", p, err)
	}
	if err := res.Body.Close(); err != nil {
		t.Fatalf("close the body of GET %s: %v", p, err)
	}
	return res.StatusCode
}

// TestServeIsReadyOnlyAfterTheLineOfServerStarted checks the order of the
// start. While the server starts, /healthz answers 200 and /readyz answers
// 503. The server serves RPCs before it writes the line of server_started,
// so a client that read the line finds them served. Only after the line,
// /readyz answers 200, so a client that gets 200 knows that the line is
// written.
//
// The log of the server is a pipe, which passes the bytes of a write only to
// a read. So the server waits in the write of the line until the test reads
// it. The test runs in a bubble: when every other goroutine waits, the
// server waits in that write.
func TestServeIsReadyOnlyAfterTheLineOfServerStarted(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		logRead, logWrite := io.Pipe()
		// When the test fails, the close ends the write in which the server
		// waits.
		defer func() {
			if err := logRead.Close(); err != nil {
				t.Errorf("close the log: %v", err)
			}
		}()
		h, _, _ := testHalter()
		d := Deps{Config: config.Config{Listen: "pipe"}, Logger: logging.New(logWrite, slog.LevelInfo), Clock: clock.Real{}, Halt: h}
		reg, err := metrics.NewRegistry(d.Logger.WriteFailures)
		if err != nil {
			t.Fatalf("make the registry of the metrics: %v", err)
		}

		ln := newPipeListener()
		st := newState(d)
		hs := newHTTPServer(d, reg, st)
		served := make(chan error, 1)
		go func() { served <- hs.Serve(ln) }()
		for p, want := range map[string]int{"/healthz": http.StatusOK, "/readyz": http.StatusServiceUnavailable, "/leaderz": http.StatusServiceUnavailable} {
			if got := pipeGet(t, ln, p); got != want {
				t.Errorf("GET %s while the server starts = %d, want %d", p, got, want)
			}
		}

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		stopped := make(chan error, 1)
		go func() { stopped <- serve(ctx, d, st, hs, served, "pipe", nil) }()
		// Every other goroutine of the bubble waits now: the server waits in
		// the write of its first log line.
		synctest.Wait()
		if got := pipeGet(t, ln, "/readyz"); got != http.StatusServiceUnavailable {
			t.Fatalf("GET /readyz before the line of server_started = %d, want 503", got)
		}
		// A client that reads the line can send an RPC at once, so the
		// server serves RPCs before it writes the line.
		if got := pipeGetServerInfo(t, ln); got != http.StatusOK {
			t.Fatalf("GetServerInfo while the server writes the line of server_started = %d, want 200", got)
		}

		log := bufio.NewReader(logRead)
		for {
			line, err := log.ReadBytes('\n')
			if err != nil {
				t.Fatalf("read the log up to the line of server_started: %v", err)
			}
			var fields map[string]any
			if err := json.Unmarshal(line, &fields); err != nil {
				t.Fatalf("the log line %q is not a JSON object: %v", line, err)
			}
			if fields["event"] == "server_started" {
				break
			}
		}
		synctest.Wait()
		for _, p := range []string{"/readyz", "/leaderz"} {
			if got := pipeGet(t, ln, p); got != http.StatusOK {
				t.Errorf("GET %s after the line of server_started = %d, want 200", p, got)
			}
		}

		// The server writes more lines when it stops, so the test reads the
		// log to its end.
		drained := make(chan error, 1)
		go func() {
			_, err := io.Copy(io.Discard, log)
			drained <- err
		}()
		cancel()
		if err := <-stopped; err != nil {
			t.Errorf("serve returned %v after the end of its context, want nil", err)
		}
		if err := logWrite.Close(); err != nil {
			t.Errorf("close the log: %v", err)
		}
		if err := <-drained; err != nil {
			t.Errorf("read the log to its end: %v", err)
		}
	})
}
