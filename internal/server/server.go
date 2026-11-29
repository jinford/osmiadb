// Package server runs the server. It serves gRPC, Connect, /metrics,
// /healthz, and /readyz on one listener.
package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/jinford/osmiadb/api/go/osmia/v1/osmiav1connect"

	"github.com/jinford/osmiadb/internal/clock"
	"github.com/jinford/osmiadb/internal/config"
	"github.com/jinford/osmiadb/internal/logging"
	"github.com/jinford/osmiadb/internal/metrics"
)

// Deps is what the server needs from the process.
type Deps struct {
	Config config.Config
	Logger *logging.Logger
	Clock  clock.Clock
}

// StartupError reports that the server did not start.
type StartupError struct {
	err error
}

func (e *StartupError) Error() string { return e.err.Error() }

func (e *StartupError) Unwrap() error { return e.err }

// Run starts the server, and serves until ctx ends. Then it stops the server
// and returns nil. It returns a *StartupError when the server does not start.
// It returns another error when the server stops itself.
func Run(ctx context.Context, d Deps) error {
	if !d.Config.InMemory {
		return &StartupError{errors.New("the server stores data only in memory, and needs --in-memory")}
	}
	st := newState(d)
	ln, err := net.Listen("tcp", d.Config.Listen)
	if err != nil {
		return &StartupError{fmt.Errorf("listen on %s: %w", d.Config.Listen, err)}
	}
	// The first interceptor is the outermost one.
	rpc := connect.NewServer(traceInterceptor(d), metricsInterceptor(d), errorsInterceptor(d))
	osmiav1connect.RegisterDatabaseServiceHandler(rpc, newDatabaseService(d))
	osmiav1connect.RegisterTestServiceHandler(rpc, newTestService(d))
	reg := metrics.NewRegistry()
	if err := reg.RegisterLogWriteFailures(d.Logger.WriteFailures); err != nil {
		return &StartupError{fmt.Errorf("register the metrics: %w", err)}
	}
	mux := http.NewServeMux()
	connecthttp.Mount(mux, rpc)
	mux.Handle("GET /metrics", reg.Handler())
	mux.HandleFunc("GET /healthz", st.healthz)
	mux.HandleFunc("GET /readyz", st.readyz)

	var protocols http.Protocols
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)
	hs := &http.Server{Handler: mux, Protocols: &protocols}
	served := make(chan error, 1)
	go func() { served <- hs.Serve(ln) }()
	st.serving(ctx, ln.Addr().String())

	select {
	case err := <-served:
		return fmt.Errorf("serve on %s: %w", d.Config.Listen, err)
	case <-ctx.Done():
	}
	stopCtx := context.WithoutCancel(ctx)
	st.stopping(stopCtx)
	if err := hs.Shutdown(stopCtx); err != nil {
		return fmt.Errorf("stop serving on %s: %w", d.Config.Listen, err)
	}
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		return fmt.Errorf("serve on %s: %w", d.Config.Listen, err)
	}
	st.stopped(stopCtx)
	return nil
}
