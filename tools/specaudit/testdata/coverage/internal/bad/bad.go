//go:build bad

// Package bad can return a reason and log lines that no list has.
package bad

import (
	"context"
	"log"
	"log/slog"

	"connectrpc.com/connect/v2"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
)

// Fail returns errors and writes log lines outside the lists.
func Fail(ctx context.Context, l *slog.Logger, level slog.Level) error {
	info := &errdetails.ErrorInfo{Reason: "MADE_UP"}
	info.Reason = "ALSO_MADE_UP"
	slog.Info("started")
	l.WarnContext(ctx, "slow")
	l.Log(ctx, slog.LevelError, "broken")
	l.Log(ctx, slog.LevelDebug, "detail")
	l.Log(ctx, level, "from a record")
	log.Printf("plain %s", info.Reason)
	return connect.NewError(connect.CodeInternal, "internal")
}
