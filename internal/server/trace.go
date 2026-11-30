package server

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"log/slog"
	"strings"

	"connectrpc.com/connect/v2"

	"github.com/osmiadb/osmia/internal/logging"
)

// traceparentHeader is the header of W3C Trace Context that carries the trace
// ID. gRPC sends it as metadata, and HTTP/JSON as a header.
const traceparentHeader = "traceparent"

// traceInterceptor returns the interceptor that gives each request its trace
// ID. The trace ID is the one in the traceparent header. When the request has
// no header, or a header that is not valid, the server makes a new trace ID.
// A header that is not valid does not make the request fail. Every log line
// about the request has the trace ID. At the level debug, the interceptor
// writes one line when the request ends.
func traceInterceptor(d Deps) connect.ServerInterceptor {
	return func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			var header []string
			if info, ok := connect.CallInfoForServerContext(ctx); ok {
				header = info.RequestHeader().Values(traceparentHeader)
			}
			ctx = logging.WithTraceID(ctx, requestTraceID(header))
			err := next(ctx, spec, stream)
			//msgcheck:allow the name of the method of the service and the name of the gRPC code are names that the server defines
			d.Logger.Debug(ctx, "request ended", slog.String("method", rpcName(spec.Procedure)), slog.String("grpc_code", grpcCode(err)))
			return err
		}
	}
}

// requestTraceID returns the trace ID of a request whose traceparent header
// has the values values. It is the trace ID in the header when the request has
// exactly one valid header. Otherwise it is a new trace ID.
func requestTraceID(values []string) string {
	if len(values) == 1 {
		if id, ok := parseTraceparent(values[0]); ok {
			return id
		}
	}
	return newTraceID()
}

// parseTraceparent returns the trace ID in the value v of a traceparent
// header, and whether v is valid. v has the form
// version "-" trace-id "-" parent-id "-" trace-flags, in lowercase hex digits.
// The version ff is not valid. A trace ID or a parent ID of all zeros is not
// valid. The version 00 has exactly these four parts. A later version can
// have more parts after the trace flags, each after a "-".
func parseTraceparent(v string) (string, bool) {
	parts := strings.Split(v, "-")
	if len(parts) < 4 {
		return "", false
	}
	version, traceID, parentID, flags := parts[0], parts[1], parts[2], parts[3]
	if !isHex(version, 2) || version == "ff" || !isHex(traceID, 32) || !isHex(parentID, 16) || !isHex(flags, 2) {
		return "", false
	}
	if isZero(traceID) || isZero(parentID) {
		return "", false
	}
	if version == "00" && len(parts) != 4 {
		return "", false
	}
	return traceID, true
}

// isHex reports whether s has exactly n lowercase hex digits.
func isHex(s string, n int) bool {
	if len(s) != n {
		return false
	}
	for _, c := range []byte(s) {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}

// isZero reports whether s has only the digit 0.
func isZero(s string) bool {
	return strings.Trim(s, "0") == ""
}

// newTraceID returns a random trace ID of 32 lowercase hex digits that are
// not all zeros.
func newTraceID() string {
	var b [16]byte
	for {
		// rand.Read never returns an error, and never returns less than len(b).
		_, _ = rand.Read(b[:])
		id := hex.EncodeToString(b[:])
		if !isZero(id) {
			return id
		}
	}
}

// rpcName returns the name of the RPC of the procedure, such as
// GetServerInfo for "/osmia.v1.DatabaseService/GetServerInfo".
func rpcName(procedure string) string {
	return procedure[strings.LastIndex(procedure, "/")+1:]
}

// grpcCode returns the name of the gRPC code of the result err of a request,
// such as "ok" or "unimplemented".
func grpcCode(err error) string {
	if err == nil {
		return "ok"
	}
	if ce, ok := errors.AsType[*connect.Error](err); ok {
		return ce.Code().String()
	}
	return connect.CodeUnknown.String()
}
