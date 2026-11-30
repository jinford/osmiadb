package conformance

import (
	"bufio"
	"bytes"
	"encoding/json/v2"
	"errors"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"syscall"
	"testing"
)

// logsMetricValue returns the value of the metric name without labels in the
// text format of Prometheus at /metrics of the server at addr, and whether
// the output has it.
func logsMetricValue(t *testing.T, addr, name string) (float64, bool) {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+"/metrics", nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("get /metrics: %v", err)
	}
	body, err := io.ReadAll(res.Body)
	if cerr := res.Body.Close(); cerr != nil {
		t.Fatalf("close the body of /metrics: %v", cerr)
	}
	if err != nil {
		t.Fatalf("read /metrics: %v", err)
	}
	for line := range strings.Lines(string(body)) {
		value, ok := strings.CutPrefix(strings.TrimSpace(line), name+" ")
		if !ok {
			continue
		}
		v, err := strconv.ParseFloat(value, 64)
		if err != nil {
			t.Fatalf("the value of %s in /metrics is not a number: %q", name, line)
		}
		return v, true
	}
	return 0, false
}

// logsGetStatus returns the status code of GET path on the server at addr.
func logsGetStatus(t *testing.T, addr, path string) int {
	t.Helper()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://"+addr+path, nil)
	if err != nil {
		t.Fatal(err)
	}
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("get %s: %v", path, err)
	}
	if err := res.Body.Close(); err != nil {
		t.Fatalf("close the body of %s: %v", path, err)
	}
	return res.StatusCode
}

func TestLogWriteFailureIsCountedAndTheServerKeepsRunning(t *testing.T) {
	// The test closes the read end of the pipe of stdout after the server has
	// started. Then every write of a log line fails.
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(osmiaPath(t), "--in-memory", "--listen", listenAnyPort, "--log-level", "debug")
	cmd.Dir = t.TempDir()
	cmd.Env = []string{}
	cmd.Stdout = w
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	if err := cmd.Start(); err != nil {
		t.Fatalf("start osmia: %v", err)
	}
	t.Cleanup(func() {
		if err := cmd.Process.Kill(); err != nil && !errors.Is(err, os.ErrProcessDone) {
			t.Errorf("kill osmia: %v", err)
		}
	})
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	// The test reads the log up to the line of server_started, which has the
	// address of the server.
	br := bufio.NewReader(r)
	var addr string
	for addr == "" {
		line, err := br.ReadBytes('\n')
		if err != nil {
			t.Fatalf("osmia did not write server_started: %v", err)
		}
		var fields map[string]any
		if json.Unmarshal(line, &fields) == nil && fields["event"] == "server_started" {
			if addr, _ = fields["address"].(string); addr == "" {
				t.Fatalf("the line of server_started has no address: %s", line)
			}
		}
	}
	if err := r.Close(); err != nil {
		t.Fatal(err)
	}

	before, ok := logsMetricValue(t, addr, "osmia_log_write_failures_total")
	if !ok {
		t.Fatal("/metrics has no osmia_log_write_failures_total")
	}
	s := &osmiaServer{addr: addr}
	for _, e := range entryPoints {
		newClient(t, s, e).getServerInfo(t)
	}
	after, _ := logsMetricValue(t, addr, "osmia_log_write_failures_total")
	if after < before+2 {
		t.Errorf("osmia_log_write_failures_total went from %v to %v after 2 requests whose debug lines failed, want an increase of at least 2", before, after)
	}
	t.Logf("covers metric osmia_log_write_failures_total")
	if code := logsGetStatus(t, addr, "/healthz"); code != http.StatusOK {
		t.Errorf("/healthz = %d after failed log writes, want 200", code)
	}

	if err := cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("send SIGTERM to osmia: %v", err)
	}
	err = cmd.Wait()
	if code := cmd.ProcessState.ExitCode(); code != 0 {
		t.Errorf("osmia exited with %d (%v) after SIGTERM with failed log writes, want 0; stderr: %s", code, err, stderr.String())
	}
}
