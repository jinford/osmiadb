package conformance

import (
	"bufio"
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// wantStopLine fails the test unless the process p exited with 1, and its
// last log line is the only line at the level error, with the event want and
// an error that is not empty. It fails the test when p wrote the line of
// server_stopped, because a process that stops itself does not stop in
// order.
func wantStopLine(t *testing.T, p *process, want string) {
	t.Helper()
	if code := p.wait(t); code != 1 {
		t.Fatalf("osmia exited with %d, want 1: %q", code, p.logLines())
	}
	lines := p.logLines()
	var errs []outputLine
	for _, l := range lines {
		if l.fields["level"] == "error" {
			errs = append(errs, l)
		}
		if l.fields["event"] == "server_stopped" {
			t.Errorf("osmia wrote the line of server_stopped when it stopped itself: %s", l.text)
		}
	}
	if len(errs) != 1 || errs[0].fields["event"] != want {
		t.Fatalf("osmia wrote the error lines %q, want 1 line of %s", errs, want)
	}
	if lines[len(lines)-1].text != errs[0].text {
		t.Errorf("the last log line is %s, want the line of %s", lines[len(lines)-1].text, want)
	}
	if e, ok := errs[0].fields["error"].(string); !ok || e == "" {
		t.Errorf("the line of %s has the error %v, want a string that is not empty", want, errs[0].fields["error"])
	}
}

// flipCommittedByte changes the byte in the middle of the first segment of
// the WAL of the data directory dir. The byte is in a committed frame that
// another frame follows, so a crash cannot explain the change.
func flipCommittedByte(t *testing.T, dir string) {
	t.Helper()
	names, err := filepath.Glob(filepath.Join(dir, walDir, "*.wal"))
	if err != nil {
		t.Fatal(err)
	}
	if len(names) == 0 {
		t.Fatalf("the WAL of %s has no segment", dir)
	}
	slices.Sort(names)
	data, err := os.ReadFile(names[0])
	if err != nil {
		t.Fatal(err)
	}
	data[len(data)/2] ^= 0x01
	if err := os.WriteFile(names[0], data, 0o600); err != nil {
		t.Fatal(err)
	}
}

// A committed frame of the WAL whose checksum does not match stops the
// server with data_corrupted when it starts. The server does not skip or
// repair the frame, so it stops again at the next start.
func TestStopsWithDataCorruptedWhenACommittedFrameDoesNotMatchItsChecksum(t *testing.T) {
	parallel(t)
	dir := t.TempDir()
	writeWAL(t, dir, checkpointEntries(t, 30))
	flipCommittedByte(t, dir)
	for i := range 2 {
		p := startOsmia(t, []string{"--listen", listenAnyPort, "--data-dir", dir}, nil)
		wantStopLine(t, p, "data_corrupted")
		if t.Failed() {
			t.Fatalf("start %d", i+1)
		}
	}
	t.Logf("covers event data_corrupted")
	t.Logf("covers server_exit_code 1")
}

// A checkpoint at the stop that the server cannot write stops the server
// with write_failed, and not with the exit code 0. The next start builds the
// state again from the WAL, and stops in order.
func TestStopsWithWriteFailedWhenTheCheckpointAtTheStopCannotBeWritten(t *testing.T) {
	parallel(t)
	if os.Geteuid() == 0 {
		t.Skip("the permissions of a directory do not stop root from writing in it")
	}
	dir := t.TempDir()
	const n = 10
	entries := checkpointEntries(t, n)
	writeWAL(t, dir, entries)
	state := filepath.Join(dir, stateDir)

	s := startDiskServer(t, []string{"--data-dir", dir}, nil)
	if err := os.Chmod(state, 0o500); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chmod(state, 0o700); err != nil {
			t.Error(err)
		}
	})
	// stop sends SIGTERM. wantStopLine checks the exit code.
	s.stop(t)
	wantStopLine(t, s.p, "write_failed")
	if t.Failed() {
		return
	}
	t.Logf("covers event write_failed")
	t.Logf("covers server_exit_code 1")

	if err := os.Chmod(state, 0o700); err != nil {
		t.Fatal(err)
	}
	stopDiskServer(t, startDiskServer(t, []string{"--data-dir", dir}, nil))
	lsn, got := checkpointState(t, dir)
	if want := wantDigest(t, entries); lsn != n || got != want {
		t.Errorf("after the next stop, the checkpoint is at LSN %d with the state digest %s, want LSN %d and %s", lsn, got, n, want)
	}
}

// A write or a sync on the disk that does not return stops the server with
// write_stalled. The disk fault makes each write and each sync block for
// ever, and the clock fault makes the limit pass at once. The server stalls
// when it makes the WAL in the new data directory.
func TestStopsWithWriteStalledWhenAWriteDoesNotReturn(t *testing.T) {
	parallel(t)
	ln, path := listenControl(t)
	p := startOsmiaTest(t, []string{"--listen", listenAnyPort, "--data-dir", t.TempDir()}, []string{controlEnv + "=" + path})
	conn := acceptFrom(t, ln, p)
	t.Cleanup(func() {
		if err := conn.Close(); err != nil {
			t.Error(err)
		}
	})
	r := bufio.NewScanner(conn)
	for _, req := range []string{
		`{"op":"fault","kind":"disk","name":"stall","on":true}`,
		`{"op":"fault","kind":"clock","name":"disk_stall","on":true}`,
		`{"op":"resume"}`,
	} {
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
	wantStopLine(t, p, "write_stalled")
	if t.Failed() {
		return
	}
	t.Logf("covers event write_stalled")
	t.Logf("covers server_exit_code 1")
}
