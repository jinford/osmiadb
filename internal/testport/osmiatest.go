//go:build osmiatest

package testport

import (
	"bufio"
	"encoding/json/v2"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"slices"
	"strings"
	"sync"
)

// Enabled reports whether this build has the ports. It is true in the
// test-only build.
const Enabled = true

// The names of the ports, and the kinds of faults, as the ports request
// returns them.
var (
	portNames  = []string{"fault", "scene", "defect"}
	faultKinds = []FaultKind{Disk, Clock, Network}
)

// faultPoint is a point in the code where a fault of one kind can happen.
type faultPoint struct {
	kind FaultKind
	name string
}

// The state of the ports. mu guards all of it.
var (
	mu      sync.Mutex
	faults  = map[faultPoint]bool{}
	scenes  = map[string]uint64{}
	defects = map[string]bool{}
	// released is true after the control connection ended. Then no stall
	// waits, because the test can no longer turn a fault off. A process has
	// one control connection, so serve sets it to false when it starts.
	released bool
	// changed wakes the stalls when a fault changes, or when the control
	// connection ends.
	changed = sync.NewCond(&mu)
)

// Fault reports whether the test has turned on the fault of the kind at the
// point name.
func Fault(kind FaultKind, name string) bool {
	mu.Lock()
	defer mu.Unlock()
	return faults[faultPoint{kind, name}]
}

// Stall waits while the test has the fault of the kind at the point name
// on, as a disk or a network that does not answer would. It returns when the
// test turns the fault off, or when the control connection ends.
func Stall(kind FaultKind, name string) {
	mu.Lock()
	defer mu.Unlock()
	for faults[faultPoint{kind, name}] && !released {
		changed.Wait()
	}
}

// Scene adds one to the counter of the scene name.
func Scene(name string) {
	mu.Lock()
	defer mu.Unlock()
	scenes[name]++
}

// Defect reports whether the test has turned on the defect name.
func Defect(name string) bool {
	mu.Lock()
	defer mu.Unlock()
	return defects[name]
}

// SetDefect turns the defect name on or off, as the defect request does. It
// is for a test that runs the code of the DB in its own process, and so has
// no control connection.
func SetDefect(name string, on bool) {
	mu.Lock()
	defer mu.Unlock()
	defects[name] = on
}

// Start opens the control connection when the environment variable that
// ControlEnv names is set. It connects to the Unix domain socket at that path,
// and returns after the test sends the resume request. It returns an error
// when it cannot connect, or when the connection ends before the resume
// request. When the variable is not set, Start does nothing.
//
// After Start returns, the connection keeps serving requests. When it ends,
// the ports keep their state, and nothing can change it.
func Start() error {
	path := os.Getenv(ControlEnv)
	if path == "" {
		return nil
	}
	conn, err := net.Dial("unix", path)
	if err != nil {
		return fmt.Errorf("connect to the test control socket %s: %w", path, err)
	}
	resumed := make(chan struct{})
	ended := make(chan error, 1)
	go func() { ended <- serve(conn, resumed) }()
	select {
	case <-resumed:
		return nil
	case err := <-ended:
		return fmt.Errorf("the test control connection ended before the resume request: %w", err)
	}
}

// errClosed reports that the test closed the control connection.
var errClosed = errors.New("the test closed the connection")

// serve answers the requests on conn until conn ends, and then closes conn.
// It closes resumed after it answers the first resume request. It returns
// why conn ended.
func serve(conn io.ReadWriteCloser, resumed chan<- struct{}) (err error) {
	setReleased(false)
	defer func() {
		setReleased(true)
		if cerr := conn.Close(); cerr != nil {
			err = errors.Join(err, fmt.Errorf("close the connection: %w", cerr))
		}
	}()
	var once sync.Once
	s := bufio.NewScanner(conn)
	for s.Scan() {
		resume := false
		b, err := json.Marshal(handle(s.Bytes(), func() { resume = true }))
		if err != nil {
			return fmt.Errorf("encode a response: %w", err)
		}
		if _, err := conn.Write(append(b, '\n')); err != nil {
			return fmt.Errorf("write a response: %w", err)
		}
		// The process resumes only after the response is written, because a
		// resumed process can stop at once and close conn.
		if resume {
			once.Do(func() { close(resumed) })
		}
	}
	if err := s.Err(); err != nil {
		return fmt.Errorf("read a request: %w", err)
	}
	return errClosed
}

// setReleased sets released, and wakes the stalls.
func setReleased(r bool) {
	mu.Lock()
	defer mu.Unlock()
	released = r
	changed.Broadcast()
}

// request is one request on the control connection.
type request struct {
	Op   string    `json:"op"`
	Kind FaultKind `json:"kind"`
	Name string    `json:"name"`
	On   bool      `json:"on"`
}

// response is the answer to one request.
type response struct {
	Ports      []string    `json:"ports,omitempty"`
	FaultKinds []FaultKind `json:"fault_kinds,omitempty"`
	Count      *uint64     `json:"count,omitempty"`
	Error      string      `json:"error,omitempty"`
}

// handle runs the request in the line b, and returns the response.
func handle(b []byte, resume func()) response {
	var req request
	if err := json.Unmarshal(b, &req, json.RejectUnknownMembers(true)); err != nil {
		return response{Error: fmt.Sprintf("decode the request: %v", err)}
	}
	switch req.Op {
	case "ports":
		return response{Ports: portNames, FaultKinds: faultKinds}
	case "fault":
		if !slices.Contains(faultKinds, req.Kind) {
			return response{Error: fmt.Sprintf("unknown fault kind %q; the kinds are %s", req.Kind, kindList())}
		}
		if req.Name == "" {
			return response{Error: "the fault request has no name"}
		}
		mu.Lock()
		defer mu.Unlock()
		faults[faultPoint{req.Kind, req.Name}] = req.On
		changed.Broadcast()
		return response{}
	case "defect":
		if req.Name == "" {
			return response{Error: "the defect request has no name"}
		}
		mu.Lock()
		defer mu.Unlock()
		defects[req.Name] = req.On
		return response{}
	case "scene":
		if req.Name == "" {
			return response{Error: "the scene request has no name"}
		}
		mu.Lock()
		defer mu.Unlock()
		n := scenes[req.Name]
		return response{Count: &n}
	case "resume":
		resume()
		return response{}
	default:
		return response{Error: fmt.Sprintf("unknown op %q; the ops are ports, fault, defect, scene, resume", req.Op)}
	}
}

// kindList returns the kinds of faults, separated by commas.
func kindList() string {
	names := make([]string, len(faultKinds))
	for i, k := range faultKinds {
		names[i] = string(k)
	}
	return strings.Join(names, ", ")
}
