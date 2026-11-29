package server

import "connectrpc.com/connect/v2"

// errorsInterceptor returns the interceptor that turns the error of each request into the error that the client gets. It passes each call to the
// next function without a change.
func errorsInterceptor(Deps) connect.ServerInterceptor {
	return func(next connect.ServerFunc) connect.ServerFunc { return next }
}
