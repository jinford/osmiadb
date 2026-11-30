package server

import (
	"context"
	"fmt"
	"sync/atomic"

	osmiav1 "github.com/osmiadb/osmia/api/go/osmia/v1"
	"github.com/osmiadb/osmia/api/go/osmia/v1/osmiav1connect"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/engine/txn"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/halt"
	"github.com/osmiadb/osmia/internal/version"
)

// databaseService serves DatabaseService. A method that it does not define
// returns UNIMPLEMENTED.
type databaseService struct {
	osmiav1connect.UnimplementedDatabaseServiceHandler
	d Deps
	// leader runs the transactions and the queries. It is nil until the
	// storage is open.
	leader atomic.Pointer[txn.Leader]
}

func newDatabaseService(d Deps) *databaseService { return &databaseService{d: d} }

// GetServerInfo returns the version of this build and the level of the
// finalized features.
func (*databaseService) GetServerInfo(context.Context, *osmiav1.GetServerInfoRequest) (*osmiav1.GetServerInfoResponse, error) {
	return &osmiav1.GetServerInfoResponse{Version: version.String(), FeatureLevel: version.FeatureLevel()}, nil
}

// ExecuteTx runs the statements of the request as one batch transaction.
func (s *databaseService) ExecuteTx(ctx context.Context, req *osmiav1.ExecuteTxRequest) (*osmiav1.ExecuteTxResponse, error) {
	if err := refuseUnbuiltTxFields(req); err != nil {
		return nil, err
	}
	if len(req.GetStatements()) == 0 {
		return nil, dberr.New(reasons.InvalidRequest, "the batch has no statement, no emit, and no settlement; a batch has at least one")
	}
	steps := make([]txn.Step, len(req.GetStatements()))
	for i, st := range req.GetStatements() {
		if st.GetAssert() != nil {
			return nil, dberr.New(reasons.Unimplemented, fmt.Sprintf("the statement %d has assert, which this server does not build", i+1))
		}
		ps, err := params(st.GetParams(), fmt.Sprintf("the statement %d", i+1))
		if err != nil {
			return nil, err
		}
		steps[i] = txn.Step{SQL: st.GetSql(), Params: ps}
	}
	l, err := s.running()
	if err != nil {
		return nil, err
	}
	results, err := l.ExecuteTx(ctx, steps)
	if err != nil {
		return nil, s.failed(ctx, err)
	}
	res := &osmiav1.ExecuteTxResponse{Results: make([]*osmiav1.StepResult, len(results))}
	for i, r := range results {
		res.Results[i] = stepResult(r)
	}
	return res, nil
}

// refuseUnbuiltTxFields returns UNIMPLEMENTED when the request sets a field
// whose feature the server does not build.
func refuseUnbuiltTxFields(req *osmiav1.ExecuteTxRequest) error {
	var field string
	switch {
	case req.GetIdempotencyKey() != "" || req.GetIdempotencyTtl() != nil:
		field = "idempotency_key and idempotency_ttl"
	case len(req.GetEmits()) > 0:
		field = "emits"
	case len(req.GetSettlements()) > 0:
		field = "settlements"
	case req.GetTenant() != "":
		field = "tenant"
	case req.GetTag() != "":
		field = "tag"
	default:
		return nil
	}
	//msgcheck:allow the message holds the names of fields of the schema of osmia.v1
	return dberr.New(reasons.Unimplemented, "this server does not build the field "+field+" of ExecuteTxRequest")
}

// running returns the leader. It fails with LEADER_UNAVAILABLE before the
// storage is open.
func (s *databaseService) running() (*txn.Leader, error) {
	l := s.leader.Load()
	if l == nil {
		return nil, dberr.New(reasons.LeaderUnavailable, "the server is starting, and serves no request until it opened its data")
	}
	return l, nil
}

// failed returns err, the failure of a transaction or a query. When err is
// a write that could not be made durable, or committed data that could not
// be read correctly, it stops the process first.
func (s *databaseService) failed(ctx context.Context, err error) error {
	if halt.Fatal(err) {
		return s.d.Halt.Stop(ctx, err)
	}
	return err
}
