package conformance

import (
	"bufio"
	"context"
	"encoding/json/v2"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// The tests in this file check that the ports for tests are in the test-only
// build, and not in the release build.

// testportPackage is the import path of the package that holds the ports.
const testportPackage = "github.com/jinford/osmiadb/internal/testport"

// controlEnv names the environment variable that gives the test-only build
// the path of the control socket.
const controlEnv = "OSMIA_TEST_CONTROL"

func TestRunnerOnlyTheTestOnlyBuildHasThePorts(t *testing.T) {
	if got := testportSymbols(t, osmiaPath(t)); len(got) != 0 {
		t.Errorf("the release binary has %d symbols of %s, want none: %q", len(got), testportPackage, got)
	}
	got := testportSymbols(t, osmiaTestPath(t))
	for _, port := range []string{"faults", "scenes", "defects"} {
		if !slices.Contains(got, testportPackage+"."+port) {
			t.Errorf("the test-only binary has no symbol %s.%s", testportPackage, port)
		}
	}
}

// testportSymbols returns the names of the symbols of the binary at path that
// belong to the package of the ports.
func testportSymbols(t *testing.T, path string) []string {
	t.Helper()
	out, err := exec.Command("go", "tool", "nm", path).Output()
	if err != nil {
		t.Fatalf("list the symbols of %s: %v", path, err)
	}
	var names []string
	for line := range strings.Lines(string(out)) {
		fields := strings.Fields(line)
		if len(fields) == 0 {
			continue
		}
		if name := fields[len(fields)-1]; strings.HasPrefix(name, testportPackage+".") {
			names = append(names, name)
		}
	}
	return names
}

func TestRunnerReleaseBuildIgnoresTheControlSocket(t *testing.T) {
	ln, path := listenControl(t)
	p := startOsmia(t, []string{badFlag}, []string{controlEnv + "=" + path})
	if code := p.wait(t); code != 2 {
		t.Errorf("osmia exited with %d, want 2", code)
	}
	// The process has exited, so a connection that it made waits in the
	// queue of the listener. A deadline in the past makes Accept return at
	// once when the queue is empty.
	if err := ln.SetDeadline(time.Unix(1, 0)); err != nil {
		t.Fatal(err)
	}
	conn, err := ln.Accept()
	if err == nil {
		t.Error("the release binary connected to the control socket")
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
	} else if ne, ok := errors.AsType[net.Error](err); !ok || !ne.Timeout() {
		t.Fatalf("accept: %v", err)
	}
}

func TestRunnerTestOnlyBuildServesThePorts(t *testing.T) {
	ln, path := listenControl(t)
	p := startOsmiaTest(t, []string{badFlag}, []string{controlEnv + "=" + path})
	conn := acceptFrom(t, ln, p)
	r := bufio.NewScanner(conn)
	send := func(req string) map[string]any {
		t.Helper()
		if _, err := conn.Write([]byte(req + "\n")); err != nil {
			t.Fatalf("send %s: %v", req, err)
		}
		if !r.Scan() {
			t.Fatalf("no response to %s: %v", req, r.Err())
		}
		var resp map[string]any
		if err := json.Unmarshal(r.Bytes(), &resp); err != nil {
			t.Fatalf("decode the response to %s: %v", req, err)
		}
		if resp["error"] != nil {
			t.Errorf("%s failed: %v", req, resp["error"])
		}
		return resp
	}

	resp := send(`{"op":"ports"}`)
	if got, want := resp["ports"], []any{"fault", "scene", "defect"}; !jsonEqual(got, want) {
		t.Errorf("ports = %v, want %v", got, want)
	}
	if got, want := resp["fault_kinds"], []any{"disk", "clock", "network"}; !jsonEqual(got, want) {
		t.Errorf("fault kinds = %v, want %v", got, want)
	}
	for _, kind := range []string{"disk", "clock", "network"} {
		send(`{"op":"fault","kind":"` + kind + `","name":"any","on":true}`)
	}
	send(`{"op":"defect","name":"any","on":true}`)
	if got := send(`{"op":"scene","name":"any"}`)["count"]; got != 0.0 {
		t.Errorf("scene count = %v, want 0", got)
	}
	select {
	case <-p.exited:
		t.Fatal("the test-only binary exited before the resume request")
	default:
	}
	send(`{"op":"resume"}`)
	if code := p.wait(t); code != 2 {
		t.Errorf("osmia exited with %d after the resume request, want 2", code)
	}
	if err := conn.Close(); err != nil {
		t.Error(err)
	}
}

func TestRunnerTestOnlyBuildFailsWithoutTheControlSocket(t *testing.T) {
	p := startOsmiaTest(t, nil, []string{controlEnv + "=" + filepath.Join(t.TempDir(), "missing.sock")})
	if code := p.wait(t); code != 2 {
		t.Errorf("osmia exited with %d, want 2", code)
	}
	lines := p.stderrLines()
	if len(lines) != 1 || !strings.Contains(lines[0].text, "connect to the test control socket") {
		t.Errorf("osmia wrote %q to stderr, want 1 line about the control socket", lines)
	}
}

// listenControl listens on a new Unix domain socket, and returns the listener
// and the path of the socket. The listener closes when the test ends.
func listenControl(t *testing.T) (*net.UnixListener, string) {
	t.Helper()
	// A socket path has a short limit, so the directory is not t.TempDir.
	dir, err := os.MkdirTemp("", "osmia-control-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	path := filepath.Join(dir, "control.sock")
	ln, err := net.ListenUnix("unix", &net.UnixAddr{Name: path, Net: "unix"})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := ln.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
			t.Error(err)
		}
	})
	return ln, path
}

// acceptFrom returns the connection that the process p makes to ln. It fails
// the test when p exits and ln has no connection for the test.
func acceptFrom(t *testing.T, ln *net.UnixListener, p *process) net.Conn {
	t.Helper()
	// The exit of the process closes the listener, and that ends the Accept
	// below. So the test waits in Accept only, and it looks at the exit after
	// Accept returned.
	closed := make(chan error, 1)
	stop := context.AfterFunc(p.life, func() { closed <- ln.Close() })
	conn, err := ln.Accept()
	if !stop() {
		// The process has exited, and its exit closes the listener.
		if cerr := <-closed; cerr != nil {
			t.Errorf("close the listener of the control socket: %v", cerr)
		}
	}
	if err != nil && p.life.Err() != nil {
		t.Fatalf("the process exited with %d before it connected to the control socket", p.wait(t))
	}
	if err != nil {
		t.Fatalf("accept: %v", err)
	}
	return conn
}

// jsonEqual reports whether a decoded JSON value equals want.
func jsonEqual(got any, want []any) bool {
	g, ok := got.([]any)
	return ok && slices.Equal(g, want)
}
