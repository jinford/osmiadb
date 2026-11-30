package server

import (
	"context"
	"fmt"

	"connectrpc.com/connect/v2"
	"google.golang.org/protobuf/proto"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
)

// requestMaxBytes is the limit of the size of one request message, counted
// in the bytes of its Protobuf encoding on every entry point. A larger
// request fails with SIZE_LIMIT_EXCEEDED.
const requestMaxBytes = 64 << 20

// readMaxBytes is the limit of the bytes of one request message that the
// server reads before it decodes the message: the Protobuf encoding on gRPC,
// and the JSON text on HTTP/JSON. JSON takes more bytes than Protobuf for
// the same message, so this limit is larger than requestMaxBytes. A message
// over it fails with SIZE_LIMIT_EXCEEDED before it is decoded.
const readMaxBytes = 4 * requestMaxBytes

// sizeInterceptor returns the interceptor that refuses each request message
// whose Protobuf encoding is larger than requestMaxBytes.
func sizeInterceptor() connect.ServerInterceptor {
	return func(next connect.ServerFunc) connect.ServerFunc {
		return func(ctx context.Context, spec connect.Spec, stream connect.ServerStream) error {
			return next(ctx, spec, &sizedStream{ServerStream: stream})
		}
	}
}

// sizedStream is a ServerStream that measures each request message that it
// receives.
type sizedStream struct {
	connect.ServerStream
}

// Receive reads the next request message, and fails with
// SIZE_LIMIT_EXCEEDED when its Protobuf encoding is larger than
// requestMaxBytes.
func (s *sizedStream) Receive(msg any) error {
	if err := s.ServerStream.Receive(msg); err != nil {
		return err
	}
	m, ok := msg.(proto.Message)
	if !ok {
		return fmt.Errorf("the request message has the type %T, which is not a Protobuf message", msg)
	}
	if n := proto.Size(m); n > requestMaxBytes {
		return dberr.New(reasons.SizeLimitExceeded, fmt.Sprintf("the request message has %d bytes in Protobuf, more than the limit of %d bytes", n, requestMaxBytes),
			dberr.Field(reasons.MetadataLimit, "request"))
	}
	return nil
}

// requestTooLarge returns the error of a request message that is larger
// than readMaxBytes, which the server did not decode.
func requestTooLarge() *dberr.Error {
	return dberr.New(reasons.SizeLimitExceeded, fmt.Sprintf("the request message is larger than %d bytes before it is decoded, so its Protobuf encoding is larger than the limit of %d bytes", readMaxBytes, requestMaxBytes),
		dberr.Field(reasons.MetadataLimit, "request"))
}
