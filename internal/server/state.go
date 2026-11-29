package server

import (
	"context"
	"net/http"
	"sync/atomic"

	"github.com/jinford/osmiadb/internal/gen/defs/events"
	"github.com/jinford/osmiadb/internal/version"
)

// phase is the phase of the life of the server.
type phase int32

const (
	phaseStarting phase = iota
	phaseServing
	phaseStopping
)

// state is the phase of the server. It writes the log line of each change.
type state struct {
	d     Deps
	phase atomic.Int32
}

func newState(d Deps) *state { return &state{d: d} }

// serving records that the server accepts requests on the address addr.
func (s *state) serving(ctx context.Context, addr string) {
	s.phase.Store(int32(phaseServing))
	if s.d.Config.InMemory {
		s.d.Logger.Log(ctx, events.InMemoryMode())
	}
	s.d.Logger.Log(ctx, events.ServerStarted(version.String(), addr, s.d.Config.Settings()))
}

// stopping records that the server began to stop.
func (s *state) stopping(ctx context.Context) {
	s.phase.Store(int32(phaseStopping))
	s.d.Logger.Log(ctx, events.ServerStopping())
}

// stopped records that the server finished stopping.
func (s *state) stopped(ctx context.Context) {
	s.d.Logger.Log(ctx, events.ServerStopped())
}

// healthz answers 200 while the process runs.
func (s *state) healthz(w http.ResponseWriter, _ *http.Request) {
	w.WriteHeader(http.StatusOK)
}

// readyz answers 200 while the server accepts requests, and 503 otherwise.
func (s *state) readyz(w http.ResponseWriter, _ *http.Request) {
	if phase(s.phase.Load()) != phaseServing {
		w.WriteHeader(http.StatusServiceUnavailable)
		return
	}
	w.WriteHeader(http.StatusOK)
}
