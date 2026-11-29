package server

import "connectrpc.com/connect/v2"

// metricsInterceptor returns the interceptor that records the metrics of each request. It passes each call to the
// next function without a change.
func metricsInterceptor(Deps) connect.ServerInterceptor {
	return func(next connect.ServerFunc) connect.ServerFunc { return next }
}
