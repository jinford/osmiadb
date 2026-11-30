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
	"github.com/osmiadb/osmia/internal/version"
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

// TestServeAnswersNoRequestBeforeTheLineOfServerStarted checks the order of
// the start: the server writes the line of server_started, and only then it
// answers a request. A client that gets an answer then knows that the line
// is written.
//
// The log of the server is a pipe, which passes the bytes of a write only to
// a read. So the server waits in the write of the line until the test reads
// it. A connection with a request waits in the queue of the listener from
// before the start. The test runs in a bubble: when every other goroutine
// waits, it looks whether the request has its answer.
func TestServeAnswersNoRequestBeforeTheLineOfServerStarted(t *testing.T) {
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
		reg, err := metrics.NewRegistry(version.String(), d.Logger.WriteFailures)
		if err != nil {
			t.Fatalf("make the registry of the metrics: %v", err)
		}

		ln := newPipeListener()
		conn := ln.dial()
		defer func() {
			if err := conn.Close(); err != nil {
				t.Errorf("close the connection: %v", err)
			}
		}()
		type answer struct {
			status int
			err    error
		}
		answered := make(chan answer, 1)
		go func() {
			if _, err := conn.Write([]byte("GET /healthz HTTP/1.1\r\nHost: osmia\r\n\r\n")); err != nil {
				answered <- answer{err: err}
				return
			}
			res, err := http.ReadResponse(bufio.NewReader(conn), nil)
			if err != nil {
				answered <- answer{err: err}
				return
			}
			answered <- answer{status: res.StatusCode, err: res.Body.Close()}
		}()

		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		served := make(chan error, 1)
		go func() { served <- serve(ctx, d, reg, newState(d), ln, nil) }()

		// Every other goroutine of the bubble waits now: the server waits in
		// the write of its first log line.
		synctest.Wait()
		select {
		case a := <-answered:
			t.Fatalf("the server answered the request with %d (error %v) before it wrote the line of server_started", a.status, a.err)
		default:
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
		if a := <-answered; a.err != nil || a.status != http.StatusOK {
			t.Errorf("the request after the line of server_started got %d (error %v), want 200", a.status, a.err)
		}

		// The server writes more lines when it stops, so the test reads the
		// log to its end.
		drained := make(chan error, 1)
		go func() {
			_, err := io.Copy(io.Discard, log)
			drained <- err
		}()
		cancel()
		if err := <-served; err != nil {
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
