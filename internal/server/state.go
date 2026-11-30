package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"time"

	"github.com/jinford/osmiadb/internal/gen/defs/events"
	"github.com/jinford/osmiadb/internal/loglayer"
	"github.com/jinford/osmiadb/internal/testport"
	"github.com/jinford/osmiadb/internal/version"
)

// phase is the phase of the life of the server.
type phase int32

const (
	phaseStarting phase = iota
	phaseServing
	phaseStopping
)

func (p phase) String() string {
	switch p {
	case phaseStarting:
		return "starting"
	case phaseServing:
		return "serving"
	case phaseStopping:
		return "stopping"
	}
	return fmt.Sprintf("phase(%d)", int32(p))
}

// defectServeTwice is the defect switch that makes the server begin to serve
// a second time after it began to serve. The check of the phase finds it.
const defectServeTwice = "serve_twice"

// stopWaitLimit is the longest time for which the server waits for the
// requests in progress after SIGTERM. It leaves a margin of 5 seconds within
// the grace period of 30 seconds of common container platforms.
const stopWaitLimit = 25 * time.Second

// faultStopWait is the clock fault that makes the wait for the requests in
// progress after SIGTERM pass its limit at once.
const faultStopWait = "stop_wait"

// stopWait returns how long the server waits for the requests in progress
// after SIGTERM.
func stopWait() time.Duration {
	if testport.Enabled && testport.Fault(testport.Clock, faultStopWait) {
		return 0
	}
	return stopWaitLimit
}

// state is the phase of the server. It writes the log line of each change.
type state struct {
	d     Deps
	phase atomic.Int32
	// bugs receives the first defect that a check found while the server
	// serves. Run stops the server when it receives one.
	bugs chan error
}

func newState(d Deps) *state { return &state{d: d, bugs: make(chan error, 1)} }

// move changes the phase from to the phase to. It fails, and leaves the phase
// as it is, when the phase is not from.
func (s *state) move(from, to phase) error {
	if s.phase.CompareAndSwap(int32(from), int32(to)) {
		return nil
	}
	return fmt.Errorf("the server cannot move to the phase %s from the phase %s; it moves to %s only from %s", to, phase(s.phase.Load()), to, from)
}

// serving records that the server accepts requests on the address addr.
func (s *state) serving(ctx context.Context, addr string) {
	if err := s.move(phaseStarting, phaseServing); err != nil {
		s.found(ctx, err)
		return
	}
	if s.d.Config.InMemory {
		s.d.Logger.Log(ctx, events.InMemoryMode())
	}
	s.d.Logger.Log(ctx, events.ServerStarted(version.String(), addr, s.d.Config.Settings()))
	if testport.Enabled && testport.Defect(defectServeTwice) {
		s.serving(ctx, addr)
	}
}

// found records the defect err that a check found while the server serves,
// and makes Run stop the server. Only the first defect stops the server; the
// line of each later one is written too.
func (s *state) found(ctx context.Context, err error) {
	err = s.bug(ctx, err)
	select {
	case s.bugs <- err:
	default:
	}
}

// bug writes the line of the defect err, and returns the error with which Run
// stops the server.
func (s *state) bug(ctx context.Context, err error) error {
	s.d.Logger.Log(ctx, events.BugDetected(err.Error()))
	return fmt.Errorf("defect in the database detected: %w", err)
}

// storageFailed writes the line of the failure err of the storage, and
// returns the error with which Run stops the server. A failure that is
// neither corrupted data nor a failed write is a defect.
func (s *state) storageFailed(ctx context.Context, err error) error {
	switch {
	case errors.Is(err, loglayer.ErrDataCorrupted):
		s.d.Logger.Log(ctx, events.DataCorrupted())
	case errors.Is(err, loglayer.ErrWriteFailed):
		s.d.Logger.Log(ctx, events.WriteFailed())
	default:
		return s.bug(ctx, err)
	}
	return fmt.Errorf("the storage of the server failed: %w", err)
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
