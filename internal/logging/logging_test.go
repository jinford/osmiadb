package logging

import (
	"bytes"
	"encoding/json/v2"
	"errors"
	"log/slog"
	"strings"
	"testing"
	"time"

	"github.com/jinford/osmiadb/internal/gen/defs/events"
)

func TestLogWritesOneJSONLine(t *testing.T) {
	var b bytes.Buffer
	l := New(&b, slog.LevelInfo)
	l.now = func() time.Time { return time.Date(2026, 11, 30, 10, 0, 0, 5000, time.FixedZone("x", 9*3600)) }
	l.Log(t.Context(), events.ServerStopping())
	l.Debug(t.Context(), "not written")
	if strings.Count(b.String(), "\n") != 1 {
		t.Fatalf("wrote %q, want one line", b.String())
	}
	var got map[string]any
	if err := json.Unmarshal(b.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"time": "2026-11-30T01:00:00.000005Z", "level": "info", "event": "server_stopping", "message": "server stopping"}
	if len(got) != len(want) {
		t.Errorf("line = %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Errorf("line has %s = %v, want %v", k, got[k], v)
		}
	}
}

func TestDebugWritesAtTheLevelDebug(t *testing.T) {
	var b bytes.Buffer
	New(&b, slog.LevelDebug).Debug(t.Context(), "detail", slog.Int("n", 1))
	if !strings.Contains(b.String(), `"level":"debug"`) || !strings.Contains(b.String(), `"message":"detail"`) {
		t.Errorf("wrote %q, want a debug line with the message", b.String())
	}
}

type failingWriter struct{}

func (failingWriter) Write([]byte) (int, error) { return 0, errors.New("disk gone") }

func TestLogRecordsAFailedWrite(t *testing.T) {
	l := New(failingWriter{}, slog.LevelInfo)
	l.Log(t.Context(), events.ServerStopping())
	if l.Err() == nil {
		t.Error("Err = nil after a write failed")
	}
}

func TestTraceID(t *testing.T) {
	if _, ok := TraceID(t.Context()); ok {
		t.Error("a new context has a trace ID")
	}
	if id, ok := TraceID(WithTraceID(t.Context(), "abc")); !ok || id != "abc" {
		t.Errorf("TraceID = %q, %v, want abc", id, ok)
	}
}
