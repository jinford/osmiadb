// Package logging writes the log of the server. The log has one JSON object
// on each line. A line at the level info or higher has an event, and Log is
// the only way to write it.
package logging

import (
	"context"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/osmiadb/osmia/internal/environment/clock"
	"github.com/osmiadb/osmia/internal/gen/defs/events"
	"github.com/osmiadb/osmia/internal/gen/defs/serverexitcodes"
)

// The keys that the logger adds to a line.
const (
	keyEvent    = "event"
	keyCategory = "category"
	keyTraceID  = "trace_id"
)

// auditEvent is the event of an audit line. An audit line has the key
// category with the value auditCategory, and the logger writes it at any
// minimum level.
const (
	auditEvent    = "audit"
	auditCategory = "audit"
)

// Logger writes log lines to one writer.
type Logger struct {
	h   slog.Handler
	now func() time.Time
	// exit ends the process with the code. The logger calls it when it cannot
	// write an audit line.
	exit func(code int)

	writeFailures atomic.Uint64
}

// New returns a Logger that writes the lines at the level min or higher to w.
// An audit line is written at any level min.
//
// New makes the process ignore SIGPIPE. Then a write to a closed stdout
// fails and is counted, and does not end the process.
func New(w io.Writer, min slog.Level) *Logger {
	signal.Ignore(syscall.SIGPIPE)
	h := slog.NewJSONHandler(w, &slog.HandlerOptions{Level: min, ReplaceAttr: replace})
	return &Logger{h: h, now: clock.Real{}.Now, exit: os.Exit}
}

// replace gives the keys time, level, and message the form of a log line.
func replace(groups []string, a slog.Attr) slog.Attr {
	if len(groups) > 0 {
		return a
	}
	switch a.Key {
	case slog.TimeKey:
		return slog.String(slog.TimeKey, a.Value.Time().UTC().Format(time.RFC3339Nano))
	case slog.LevelKey:
		return slog.String(slog.LevelKey, strings.ToLower(a.Value.String()))
	case slog.MessageKey:
		if a.Value.String() == "" {
			return slog.Attr{}
		}
		return slog.String("message", a.Value.String())
	}
	return a
}

// Log writes the line of the record r. When ctx has a trace ID and r has no
// field trace_id, the line gets the trace ID.
//
// An audit line is written at any minimum level. When the logger cannot write
// it, the logger writes the line of audit_write_failed and ends the process
// with the exit code 1, because an audit line must not be lost.
func (l *Logger) Log(ctx context.Context, r events.Record) {
	attrs := []slog.Attr{slog.String(keyEvent, r.Event())}
	if r.Event() == auditEvent {
		attrs = append(attrs, slog.String(keyCategory, auditCategory))
	}
	attrs = append(attrs, r.Fields()...)
	if r.Event() != auditEvent {
		l.write(ctx, r.Level(), r.Message(), attrs)
		return
	}
	if l.handle(ctx, r.Level(), r.Message(), attrs) {
		return
	}
	l.Log(context.WithoutCancel(ctx), events.AuditWriteFailed())
	l.exit(serverexitcodes.Code1.Code())
}

// TryLog writes the line of the record r, which must not be an audit line,
// and reports whether the line was written. It reports false for a line
// below the minimum level.
func (l *Logger) TryLog(ctx context.Context, r events.Record) bool {
	attrs := append([]slog.Attr{slog.String(keyEvent, r.Event())}, r.Fields()...)
	return l.write(ctx, r.Level(), r.Message(), attrs)
}

// Debug writes a line at the level debug. A line at this level has no event.
// When ctx has a trace ID, the line gets it.
func (l *Logger) Debug(ctx context.Context, msg string, attrs ...slog.Attr) {
	l.write(ctx, slog.LevelDebug, msg, attrs)
}

// write writes one line, when its level is enabled. It reports whether it
// wrote the line.
func (l *Logger) write(ctx context.Context, level slog.Level, msg string, attrs []slog.Attr) bool {
	if !l.h.Enabled(ctx, level) {
		return false
	}
	return l.handle(ctx, level, msg, attrs)
}

// handle writes one line at any level. It adds the trace ID of ctx when attrs
// has no trace_id. It counts the line when the write fails, and reports
// whether the write succeeded.
func (l *Logger) handle(ctx context.Context, level slog.Level, msg string, attrs []slog.Attr) bool {
	if id, ok := TraceID(ctx); ok && !hasKey(attrs, keyTraceID) {
		attrs = append(attrs, slog.String(keyTraceID, id))
	}
	rec := slog.NewRecord(l.now(), level, msg, 0)
	rec.AddAttrs(attrs...)
	if err := l.h.Handle(ctx, rec); err != nil {
		l.writeFailures.Add(1)
		return false
	}
	return true
}

// hasKey reports whether attrs has an attribute with the key.
func hasKey(attrs []slog.Attr, key string) bool {
	for _, a := range attrs {
		if a.Key == key {
			return true
		}
	}
	return false
}

// WriteFailures returns the number of lines that the logger could not write.
func (l *Logger) WriteFailures() uint64 {
	return l.writeFailures.Load()
}

type traceIDKey struct{}

// WithTraceID returns a copy of ctx that has the trace ID id.
func WithTraceID(ctx context.Context, id string) context.Context {
	return context.WithValue(ctx, traceIDKey{}, id)
}

// TraceID returns the trace ID of ctx, and whether ctx has one.
func TraceID(ctx context.Context) (string, bool) {
	id, ok := ctx.Value(traceIDKey{}).(string)
	return id, ok
}
