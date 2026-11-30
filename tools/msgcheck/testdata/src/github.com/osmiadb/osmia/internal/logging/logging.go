// Package logging is a stub of the package of the log of the server.
package logging

import (
	"context"
	"log/slog"
)

type Logger struct{}

func (l *Logger) Debug(ctx context.Context, msg string, attrs ...slog.Attr) {}

// Other has a method Debug that writes no log line.
type Other struct{}

func (Other) Debug(ctx context.Context, msg string) {}
