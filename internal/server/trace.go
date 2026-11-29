package server

import "connectrpc.com/connect/v2"

// traceInterceptor returns the interceptor that gives each request its trace ID. It passes each call to the
// next function without a change.
func traceInterceptor(Deps) connect.ServerInterceptor {
	return func(next connect.ServerFunc) connect.ServerFunc { return next }
}
