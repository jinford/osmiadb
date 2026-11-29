// Package dberr holds the errors that the server returns to clients.
package dberr

import (
	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/genproto/googleapis/rpc/errdetails"

	"github.com/jinford/osmiadb/internal/gen/defs/reasons"
)

// domain is the domain of every google.rpc.ErrorInfo that the server
// returns.
const domain = "osmiadb"

// Error is an error that the server returns to a client. It has an error of
// the list, a message, and metadata. It can also have a cause, which the
// server never sends to the client.
type Error struct {
	err      reasons.Error
	message  string
	metadata []FieldValue
	cause    error
}

// FieldValue is one field of the metadata, with its value.
type FieldValue struct {
	field reasons.MetadataField
	value string
}

// Field returns the field f of the metadata with the value v.
func Field(f reasons.MetadataField, v string) FieldValue {
	return FieldValue{field: f, value: v}
}

// New returns the error e with the message and the fields of the metadata.
func New(e reasons.Error, message string, fields ...FieldValue) *Error {
	return &Error{err: e, message: message, metadata: fields}
}

// Internal returns an error that reports a defect in the DB. cause says
// what the defect is. The server does not send cause to the client.
func Internal(cause error) *Error {
	return &Error{err: reasons.Internal, message: "internal error", cause: cause}
}

// Reason returns the error of the list.
func (e *Error) Reason() reasons.Error { return e.err }

// Error returns the message.
func (e *Error) Error() string { return e.message }

// Unwrap returns the cause.
func (e *Error) Unwrap() error { return e.cause }

// Wire returns the error as the server sends it to the client. traceID is
// the trace ID of the request. Wire does not send the cause.
func (e *Error) Wire(traceID string) *connect.Error {
	ce := connect.NewError(e.err.Code(), e.message)
	if e.err.Reason() == "" {
		return ce
	}
	info := &errdetails.ErrorInfo{Reason: e.err.Reason(), Domain: domain}
	if len(e.metadata) > 0 {
		info.Metadata = make(map[string]string, len(e.metadata))
		for _, f := range e.metadata {
			info.Metadata[f.field.Name()] = f.value
		}
	}
	d, err := connectproto.NewErrorDetail(info)
	if err != nil {
		// ErrorInfo is a Protobuf message, so NewErrorDetail does not fail.
		return Internal(err).Wire(traceID)
	}
	return ce.WithDetail(d)
}
