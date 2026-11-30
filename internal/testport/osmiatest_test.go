//go:build osmiatest

package testport

import (
	"bufio"
	"encoding/json/v2"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// listen listens on a new Unix domain socket, and sets ControlEnv to its path.
func listen(t *testing.T) net.Listener {
	t.Helper()
	// A socket path has a short limit, so the directory is not t.TempDir.
	dir, err := os.MkdirTemp("", "testport-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	path := filepath.Join(dir, "control.sock")
	ln, err := net.Listen("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := ln.Close(); err != nil {
			t.Error(err)
		}
	})
	t.Setenv(ControlEnv, path)
	return ln
}

// startAsync runs Start in a goroutine, and returns a channel that gets its
// result.
func startAsync() <-chan error {
	c := make(chan error, 1)
	//testcheck:allow Start waits for the requests of the test, so it runs beside the test
	go func() { c <- Start() }()
	return c
}

func TestRequestsChangeAndReadThePorts(t *testing.T) {
	ln := listen(t)
	started := startAsync()
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
	}()
	r := bufio.NewScanner(conn)
	send := func(req string) map[string]any {
		t.Helper()
		if _, err := conn.Write([]byte(req + "\n")); err != nil {
			t.Fatal(err)
		}
		if !r.Scan() {
			t.Fatalf("no response to %s: %v", req, r.Err())
		}
		var got map[string]any
		if err := json.Unmarshal(r.Bytes(), &got); err != nil {
			t.Fatal(err)
		}
		return got
	}

	send(`{"op":"fault","kind":"disk","name":"sync","on":true}`)
	send(`{"op":"defect","name":"skip","on":true}`)
	if !Fault(Disk, "sync") || Fault(Network, "sync") || !Defect("skip") || Defect("other") {
		t.Error("the requests did not turn on exactly the fault and the defect they name")
	}
	send(`{"op":"defect","name":"skip","on":false}`)
	if Defect("skip") {
		t.Error("the defect is on after the request that turns it off")
	}
	Scene("split")
	Scene("split")
	if got := send(`{"op":"scene","name":"split"}`); got["count"] != 2.0 {
		t.Errorf("scene count = %v, want 2", got["count"])
	}
	if got := send(`{"op":"scene","name":"never"}`); got["count"] != 0.0 {
		t.Errorf("scene count of a scene that did not happen = %v, want 0", got["count"])
	}

	select {
	case err := <-started:
		t.Fatalf("Start returned %v before the resume request", err)
	default:
	}
	send(`{"op":"resume"}`)
	if err := <-started; err != nil {
		t.Fatalf("Start returned %v after the resume request, want nil", err)
	}
	if got := send(`{"op":"scene","name":"split"}`); got["count"] != 2.0 {
		t.Errorf("after resume, scene count = %v, want 2", got["count"])
	}
}

func TestBadRequestsGetAnError(t *testing.T) {
	for _, req := range []string{
		`not json`,
		`{"op":"ports","extra":1}`,
		`{"op":"reset"}`,
		`{"op":"fault","kind":"memory","name":"n","on":true}`,
		`{"op":"fault","kind":"disk","on":true}`,
		`{"op":"defect","on":true}`,
		`{"op":"scene"}`,
	} {
		resp := handle([]byte(req), func() { t.Errorf("%s resumed the process", req) })
		if resp.Error == "" {
			t.Errorf("%s got no error", req)
		}
	}
}

func TestStartWithoutTheVariableDoesNothing(t *testing.T) {
	t.Setenv(ControlEnv, "")
	if err := Start(); err != nil {
		t.Errorf("Start = %v, want nil", err)
	}
}

func TestStartFailsWhenItCannotConnect(t *testing.T) {
	t.Setenv(ControlEnv, filepath.Join(t.TempDir(), "missing.sock"))
	if err := Start(); err == nil || !strings.Contains(err.Error(), "connect to the test control socket") {
		t.Errorf("Start = %v, want an error about the connection", err)
	}
}

func TestStartFailsWhenTheConnectionEndsBeforeResume(t *testing.T) {
	ln := listen(t)
	started := startAsync()
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	if err := conn.Close(); err != nil {
		t.Fatal(err)
	}
	if err := <-started; err == nil || !strings.Contains(err.Error(), "before the resume request") {
		t.Errorf("Start = %v, want an error about the connection that ended", err)
	}
}

func TestStartFailsWhenARequestIsTooLong(t *testing.T) {
	ln := listen(t)
	started := startAsync()
	conn, err := ln.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
	}()
	//testcheck:allow the write waits until Start reads the request or closes the connection
	go func() {
		// The write fails when Start closes the connection first.
		_, _ = conn.Write([]byte(strings.Repeat("x", bufio.MaxScanTokenSize+1)))
	}()
	if err := <-started; err == nil || !strings.Contains(err.Error(), "read a request") {
		t.Errorf("Start = %v, want an error about the request", err)
	}
}
