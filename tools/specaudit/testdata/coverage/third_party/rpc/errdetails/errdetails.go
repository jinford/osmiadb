// Package errdetails stands in for the package of google.rpc.ErrorInfo in a
// test.
package errdetails

// ErrorInfo is google.rpc.ErrorInfo.
type ErrorInfo struct {
	Reason string
	Domain string
}
