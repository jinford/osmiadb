// Package server runs the server. It serves gRPC, Connect, /metrics,
// /healthz, /readyz, and /leaderz on one listener.
package server

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"github.com/osmiadb/osmia/api/go/osmia/v1/osmiav1connect"

	"github.com/osmiadb/osmia/internal/clock"
	"github.com/osmiadb/osmia/internal/config"
	"github.com/osmiadb/osmia/internal/halt"
	"github.com/osmiadb/osmia/internal/logging"
	"github.com/osmiadb/osmia/internal/metrics"
	"github.com/osmiadb/osmia/internal/testport"
	"github.com/osmiadb/osmia/internal/vfs"
)

// Deps is what the server needs from the process.
type Deps struct {
	Config config.Config
	Logger *logging.Logger
	Clock  clock.Clock
	// Halt stops the process when the server finds a case where it stops
	// itself.
	Halt *halt.Halter
	// Disk is the disk that holds the data directory. nil is the disk of
	// the operating system.
	Disk vfs.FS
}

// StartupError reports that the server did not start.
type StartupError struct {
	err error
}

func (e *StartupError) Error() string { return e.err.Error() }

func (e *StartupError) Unwrap() error { return e.err }

// Run starts the server, and serves until ctx ends. Then it stops the server
// and returns nil. It returns a *StartupError when the server does not start.
// When the server finds a case where it stops itself, it stops the process
// through d.Halt. Run returns the error of that stop only when the exit
// function of d.Halt returns.
func Run(ctx context.Context, d Deps) error {
	d, err := withInMemory(d)
	if err != nil {
		return &StartupError{err}
	}
	if err := checkLoopback(ctx, d.Config.Listen); err != nil {
		return &StartupError{err}
	}
	reg, err := metrics.NewRegistry(d.Logger.WriteFailures)
	if err != nil {
		return d.Halt.Stop(ctx, fmt.Errorf("make the registry of the metrics: %w", err))
	}
	st := newState(d)
	// The port opens before the storage, so a probe can tell a server that
	// starts from one that does not run, also while the server replays a
	// long WAL.
	ln, err := net.Listen("tcp", d.Config.Listen)
	if err != nil {
		return &StartupError{fmt.Errorf("listen on %s: %w", d.Config.Listen, err)}
	}
	db := newDatabaseService(d)
	hs := newHTTPServer(d, reg, st, db)
	served := make(chan error, 1)
	go func() { served <- hs.Serve(ln) }()
	stallStartup()
	fsys := disk(d.Disk, d.Halt)
	// The storage writes nothing after Run returns.
	defer fsys.Close()
	store, err := openStorage(ctx, fsys, d.Config, d.Halt)
	if err != nil {
		if cerr := closeHTTP(hs, served, d.Config.Listen); cerr != nil {
			err = errors.Join(err, cerr)
		}
		return err
	}
	lead, err := startLeader(ctx, d, store, reg)
	if err == nil {
		db.leader.Store(lead)
		err = serve(ctx, d, st, hs, served, ln.Addr().String(), store.failed)
		// Close of the HTTP server ends the requests in progress, and does not
		// wait for their handlers. A handler that still runs ends when its
		// request ends. The storage must not close while a transaction or a
		// query reads it.
		if derr := lead.Drain(context.WithoutCancel(ctx)); derr != nil {
			err = errors.Join(err, derr)
		}
	} else {
		err = stopStarting(ctx, d, st, hs, served, err)
	}
	// The server writes out the WAL after it stopped serving, also when it
	// stops itself. After a stop that SIGTERM began, it also makes a
	// checkpoint of the State Machine. A server that stops itself makes
	// none, because its state can be wrong.
	if cerr := store.close(err == nil); cerr != nil {
		if err != nil {
			return errors.Join(err, cerr)
		}
		return d.Halt.Stop(ctx, cerr)
	}
	if err != nil {
		return err
	}
	st.stopped(context.WithoutCancel(ctx))
	return nil
}

// faultStartupStall is the disk fault that makes the server wait before it
// opens the storage, as a long replay of the WAL would.
const faultStartupStall = "startup_stall"

// stallStartup waits while the fault faultStartupStall is on.
func stallStartup() {
	if testport.Enabled {
		testport.Stall(testport.Disk, faultStartupStall)
	}
}

// newHTTPServer returns the server of gRPC, Connect, /metrics, /healthz,
// /readyz, and /leaderz. db serves DatabaseService.
func newHTTPServer(d Deps, reg *metrics.Registry, st *state, db *databaseService) *http.Server {
	// The first interceptor is the outermost one.
	rpc := connect.NewServer(traceInterceptor(d), metricsInterceptor(d, reg), errorsInterceptor(d), startingInterceptor(st), sizeInterceptor())
	osmiav1connect.RegisterDatabaseServiceHandler(rpc, db)
	osmiav1connect.RegisterTestServiceHandler(rpc, newTestService(d))
	mux := http.NewServeMux()
	connecthttp.Mount(mux, rpc, connecthttp.WithReadMaxBytes(readMaxBytes))
	mux.Handle("GET /metrics", reg.Handler())
	mux.HandleFunc("GET /healthz", st.healthz)
	mux.HandleFunc("GET /readyz", st.readyz)
	mux.HandleFunc("GET /leaderz", st.leaderz)

	var protocols http.Protocols
	protocols.SetHTTP1(true)
	protocols.SetUnencryptedHTTP2(true)
	return &http.Server{Handler: mux, Protocols: &protocols}
}

// closeHTTP closes hs, which served on listen, and waits until Serve, which
// sends its result to served, returns.
func closeHTTP(hs *http.Server, served <-chan error, listen string) error {
	err := hs.Close()
	if serr := <-served; !errors.Is(serr, http.ErrServerClosed) {
		err = errors.Join(err, fmt.Errorf("serve on %s: %w", listen, serr))
	}
	if err != nil {
		return fmt.Errorf("close the listener on %s: %w", listen, err)
	}
	return nil
}

// stopStarting stops the server whose leader did not start, because its
// start failed with err, and returns the error of the stop. When err is the
// end of ctx, SIGTERM began the stop: the server closes its port, and
// stopStarting returns nil. Otherwise the start failed, and stopStarting
// stops the process.
func stopStarting(ctx context.Context, d Deps, st *state, hs *http.Server, served <-chan error, err error) error {
	stopCtx := context.WithoutCancel(ctx)
	if ctx.Err() == nil || !errors.Is(err, ctx.Err()) {
		if cerr := closeHTTP(hs, served, d.Config.Listen); cerr != nil {
			err = errors.Join(err, cerr)
		}
		return d.Halt.Stop(stopCtx, err)
	}
	st.stopping(stopCtx)
	if err := closeHTTP(hs, served, d.Config.Listen); err != nil {
		return st.bug(stopCtx, err)
	}
	return nil
}

// serve marks the server as serving on the address addr, and serves with hs
// until ctx ends. Then it stops serving. served receives the result of Serve
// of hs. serve returns nil after a stop that SIGTERM began, and an error when
// the server stops itself. failed receives the error of a stop that the
// storage made.
func serve(ctx context.Context, d Deps, st *state, hs *http.Server, served <-chan error, addr string, failed <-chan error) error {
	// The server writes the line of server_started before it answers 200 on
	// /readyz, and before it runs any RPC. So a client that gets such an
	// answer knows that the server already wrote that line, or counted it as
	// a line that it could not write.
	st.serving(ctx, addr)

	// Serve returns only after Shutdown or Close. Any other return, and any
	// failure to stop, is a defect.
	select {
	case err := <-served:
		return st.bug(ctx, fmt.Errorf("serve on %s: %w", d.Config.Listen, err))
	case err := <-st.bugs:
		// Close ends the requests in progress by closing their connections.
		if cerr := hs.Close(); cerr != nil {
			return errors.Join(err, fmt.Errorf("close the listener on %s: %w", d.Config.Listen, cerr))
		}
		return err
	case err := <-failed:
		if cerr := hs.Close(); cerr != nil {
			return errors.Join(err, fmt.Errorf("close the listener on %s: %w", d.Config.Listen, cerr))
		}
		return err
	case <-ctx.Done():
	}
	stopCtx := context.WithoutCancel(ctx)
	st.stopping(stopCtx)
	// Shutdown first closes the listener, so the server refuses new requests.
	// Then it waits for the requests in progress, up to the limit. After the
	// limit, Close ends the remaining requests by closing their connections.
	waitCtx, cancel := context.WithTimeout(stopCtx, stopWait())
	err := hs.Shutdown(waitCtx)
	cancel()
	if errors.Is(err, context.DeadlineExceeded) {
		err = hs.Close()
	}
	if err != nil {
		return st.bug(stopCtx, fmt.Errorf("stop serving on %s: %w", d.Config.Listen, err))
	}
	if err := <-served; !errors.Is(err, http.ErrServerClosed) {
		return st.bug(stopCtx, fmt.Errorf("serve on %s: %w", d.Config.Listen, err))
	}
	return nil
}

// checkLoopback fails when the address addr is not a loopback address. The
// server has no authentication, so it accepts connections only from the same
// host. A host name must resolve only to loopback addresses.
func checkLoopback(ctx context.Context, addr string) error {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return fmt.Errorf("--listen %s is not a host and a port: %w", addr, err)
	}
	ips := []net.IP{net.ParseIP(host)}
	if ips[0] == nil && host != "" {
		addrs, err := net.DefaultResolver.LookupIPAddr(ctx, host)
		if err != nil {
			return fmt.Errorf("resolve the host of --listen %s: %w", addr, err)
		}
		ips = ips[:0]
		for _, a := range addrs {
			ips = append(ips, a.IP)
		}
	}
	for _, ip := range ips {
		if !ip.IsLoopback() {
			return fmt.Errorf("--listen %s is not a loopback address; the server has no authentication, so it listens only on 127.0.0.0/8 or ::1", addr)
		}
	}
	return nil
}
