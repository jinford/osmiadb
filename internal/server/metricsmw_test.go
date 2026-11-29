package server

import (
	"testing"

	"connectrpc.com/connect/v2"
)

func TestGRPCCodeName(t *testing.T) {
	want := map[connect.Code]string{
		connect.CodeCanceled:           "CANCELLED",
		connect.CodeUnknown:            "UNKNOWN",
		connect.CodeInvalidArgument:    "INVALID_ARGUMENT",
		connect.CodeDeadlineExceeded:   "DEADLINE_EXCEEDED",
		connect.CodeNotFound:           "NOT_FOUND",
		connect.CodeAlreadyExists:      "ALREADY_EXISTS",
		connect.CodePermissionDenied:   "PERMISSION_DENIED",
		connect.CodeResourceExhausted:  "RESOURCE_EXHAUSTED",
		connect.CodeFailedPrecondition: "FAILED_PRECONDITION",
		connect.CodeAborted:            "ABORTED",
		connect.CodeOutOfRange:         "OUT_OF_RANGE",
		connect.CodeUnimplemented:      "UNIMPLEMENTED",
		connect.CodeInternal:           "INTERNAL",
		connect.CodeUnavailable:        "UNAVAILABLE",
		connect.CodeDataLoss:           "DATA_LOSS",
		connect.CodeUnauthenticated:    "UNAUTHENTICATED",
	}
	if got := grpcCodeName(nil); got != "OK" {
		t.Errorf("grpcCodeName(nil) = %q, want OK", got)
	}
	for code, name := range want {
		if got := grpcCodeName(connect.NewError(code, "x")); got != name {
			t.Errorf("grpcCodeName of code %d = %q, want %q", code, got, name)
		}
	}
}
