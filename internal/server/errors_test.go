package server

import (
	"context"
	"errors"
	"testing"
	"time"

	"connectrpc.com/connect/v2"

	"github.com/jinford/osmiadb/internal/dberr"
	"github.com/jinford/osmiadb/internal/gen/defs/reasons"
)

func TestToListed(t *testing.T) {
	canceled, cancel := context.WithCancel(context.Background())
	cancel()
	expired, cancelExpired := context.WithDeadline(context.Background(), time.Unix(0, 0))
	defer cancelExpired()
	listed := dberr.New(reasons.ObjectNotFound, "table app.users does not exist")
	invalid := connect.NewError(connect.CodeInvalidArgument, "unmarshal message")
	for _, tc := range []struct {
		name string
		ctx  context.Context
		err  error
		want reasons.Error
	}{
		{"an error of the list", context.Background(), listed, reasons.ObjectNotFound},
		{"a request that cannot be decoded", context.Background(), &receiveError{invalid}, reasons.InvalidRequest},
		{"INVALID_ARGUMENT outside Receive", context.Background(), invalid, reasons.Internal},
		{"another error", context.Background(), errors.New("defect"), reasons.Internal},
		{"a canceled request", canceled, &receiveError{context.Canceled}, reasons.Cancelled},
		{"a request after its deadline", expired, &receiveError{context.DeadlineExceeded}, reasons.DeadlineExceeded},
	} {
		if got := toListed(tc.ctx, tc.err).Reason(); got != tc.want {
			t.Errorf("%s: toListed gives %v, want %v", tc.name, got.Code(), tc.want.Code())
		}
	}
}

func TestMethodName(t *testing.T) {
	if got := methodName(connect.Spec{Procedure: "/osmia.v1.DatabaseService/GetServerInfo"}); got != "GetServerInfo" {
		t.Errorf("methodName = %q, want GetServerInfo", got)
	}
}
