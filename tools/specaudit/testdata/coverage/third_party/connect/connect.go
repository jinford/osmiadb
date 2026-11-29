// Package connect stands in for connectrpc.com/connect/v2 in a test.
package connect

// Code is a gRPC code.
type Code uint32

// The gRPC codes that the test uses.
const (
	CodeInvalidArgument Code = 3
	CodeUnimplemented   Code = 12
	CodeInternal        Code = 13
)

// Error is an error of an RPC.
type Error struct{ code Code }

func (e *Error) Error() string { return "error" }

// NewError returns an error with the code c.
func NewError(c Code, msg string) *Error { return &Error{code: c} }
