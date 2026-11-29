// Package logging writes the log of the server. The log has one JSON object
// on each line. A line at the level info or higher has an event, and Log is
// the only way to write it.
package logging

import (
	"context"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/jinford/osmiadb/internal/clock"
	"github.com/jinford/osmiadb/internal/gen/defs/events"
)

// Logger writes log lines to one writer.
type Logger struct {
	h   slog.Handler
	now func() time.Time

	mu  sync.Mutex
	err error

	failures atomic.Uint64
}

// New returns a Logger that writes the lines at the level min or higher to w.
func New(w io.Writer, min slog.Level) *Logger {
	h := slog.NewJSONHandler(w, &slog.HandlerOptions{Level: min, ReplaceAttr: replace})
	return &Logger{h: h, now: clock.Real{}.Now}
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

// Log writes the line of the record r.
func (l *Logger) Log(ctx context.Context, r events.Record) {
	l.write(ctx, r.Level(), r.Message(), append([]slog.Attr{slog.String("event", r.Event())}, r.Fields()...))
}

// Debug writes a line at the level debug. A line at this level has no event.
func (l *Logger) Debug(ctx context.Context, msg string, attrs ...slog.Attr) {
	l.write(ctx, slog.LevelDebug, msg, attrs)
}

// write writes one line, when its level is enabled.
func (l *Logger) write(ctx context.Context, level slog.Level, msg string, attrs []slog.Attr) {
	if !l.h.Enabled(ctx, level) {
		return
	}
	rec := slog.NewRecord(l.now(), level, msg, 0)
	rec.AddAttrs(attrs...)
	if err := l.h.Handle(ctx, rec); err != nil {
		l.failed(err)
	}
}

// failed counts a failure to write a line, and records the first one.
func (l *Logger) failed(err error) {
	l.failures.Add(1)
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.err == nil {
		l.err = err
	}
}

// Err returns the first failure to write a line, or nil.
func (l *Logger) Err() error {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.err
}

// WriteFailures returns the number of lines that the Logger could not write.
func (l *Logger) WriteFailures() uint64 { return l.failures.Load() }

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
