package conformance

import (
	"bufio"
	"context"
	"net"
	"net/http"
	"slices"
	"syscall"
	"testing"
	"time"
)

// stopWaitPatience is how long the test waits for osmia to exit after the
// limit of the wait has passed. The clock fault makes the limit pass at once,
// so this is far shorter than the limit itself.
const stopWaitPatience = 10 * time.Second

func TestStopWaitClosesTheRequestsInProgressAfterTheLimit(t *testing.T) {
	ln, path := listenControl(t)
	addr := freeAddress(t)
	p := startOsmiaTest(t, []string{"--in-memory", "--listen", addr}, []string{controlEnv + "=" + path})
	conn := acceptFrom(t, ln, p)
	t.Cleanup(func() {
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
	})
	r := bufio.NewScanner(conn)
	for _, req := range []string{`{"op":"fault","kind":"clock","name":"stop_wait","on":true}`, `{"op":"resume"}`} {
		if _, err := conn.Write([]byte(req + "\n")); err != nil {
			t.Fatalf("send %s: %v", req, err)
		}
		if !r.Scan() {
			t.Fatalf("no response to %s: %v", req, r.Err())
		}
		if r.Text() != "{}" {
			t.Fatalf("the response to %s is %s, want {}", req, r.Text())
		}
	}
	s := &osmiaServer{p: p, addr: addr}
	s.waitForPort(t)

	var d net.Dialer
	held, err := d.DialContext(t.Context(), "tcp", addr)
	if err != nil {
		t.Fatalf("connect to %s: %v", addr, err)
	}
	t.Cleanup(func() {
		if err := held.Close(); err != nil {
			t.Error(err)
		}
	})
	if _, err := held.Write([]byte(shutdownHeldRequest)); err != nil {
		t.Fatalf("send the head of a request: %v", err)
	}
	br := bufio.NewReader(held)
	res, err := http.ReadResponse(br, nil)
	if err != nil {
		t.Fatalf("read the answer to the head of the request: %v", err)
	}
	if res.StatusCode != http.StatusContinue {
		t.Fatalf("the answer to the head of the request is %d, want 100", res.StatusCode)
	}

	// The test never sends the body, so the request stays in progress.
	if err := p.proc.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("send SIGTERM to osmia: %v", err)
	}
	patience, cancel := context.WithTimeout(t.Context(), stopWaitPatience)
	defer cancel()
	select {
	case <-p.exited:
	case <-patience.Done():
		t.Fatalf("osmia did not exit within %s after the limit of the wait passed", stopWaitPatience)
	}
	if code := p.wait(t); code != 0 {
		t.Errorf("osmia exited with %d after the limit of the wait, want 0", code)
	} else {
		t.Logf("covers server_exit_code 0")
	}
	if res, err := http.ReadResponse(br, nil); err == nil {
		t.Errorf("the request in progress got the response %d, want a closed connection", res.StatusCode)
	}
	var events []any
	for _, l := range p.logLines() {
		events = append(events, l.fields["event"])
	}
	i := slices.Index(events, any("server_stopping"))
	if i < 0 || !slices.Equal(events[i:], []any{"server_stopping", "server_stopped"}) {
		t.Errorf("the log ends with the events %q, want server_stopping and then server_stopped", events)
	} else {
		t.Logf("covers event server_stopping")
		t.Logf("covers event server_stopped")
	}
}
