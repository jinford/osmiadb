package cli

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/genproto/googleapis/rpc/errdetails"

	osmiav1 "github.com/osmiadb/osmia/api/go/osmia/v1"
	"github.com/osmiadb/osmia/api/go/osmia/v1/osmiav1connect"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/gen/defs/statements"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
)

type recordingDB struct {
	osmiav1connect.UnimplementedDatabaseServiceHandler

	mu    sync.Mutex
	calls []string
}

func (d *recordingDB) record(call string) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.calls = append(d.calls, call)
}

func (d *recordingDB) Query(_ context.Context, req *osmiav1.QueryRequest, stream osmiav1connect.DatabaseServiceQueryServerStream) error {
	d.record("Query:" + req.GetSql())
	return stream.Send(&osmiav1.QueryResponse{})
}

func (d *recordingDB) ExecuteTx(_ context.Context, req *osmiav1.ExecuteTxRequest) (*osmiav1.ExecuteTxResponse, error) {
	for _, st := range req.GetStatements() {
		d.record("ExecuteTx:" + st.GetSql())
	}
	return &osmiav1.ExecuteTxResponse{Results: make([]*osmiav1.StepResult, len(req.GetStatements()))}, nil
}

func (d *recordingDB) Transaction(_ context.Context, stream osmiav1connect.DatabaseServiceTransactionServerStream) error {
	for {
		msg, err := stream.Receive()
		if errors.Is(err, io.EOF) {
			return nil
		}
		if err != nil {
			return err
		}
		switch a := msg.GetAction().(type) {
		case *osmiav1.TransactionRequest_Begin:
			d.record("Transaction:BEGIN")
			if err := stream.Send(&osmiav1.TransactionResponse{Result: &osmiav1.TransactionResponse_Begun{Begun: &osmiav1.BeginTxResult{}}}); err != nil {
				return err
			}
		case *osmiav1.TransactionRequest_Execute:
			sql := a.Execute.GetSql()
			d.record("Transaction:" + sql)
			if p, perr := syntax.Parse(sql); perr == nil && !p.Statement.Kind().Class().Sends(statements.RpcTransaction) {
				ce := connect.NewError(connect.CodeInvalidArgument, "Transaction cannot send "+p.Statement.Kind().Name())
				if det, derr := connectproto.NewErrorDetail(&errdetails.ErrorInfo{Reason: reasons.InvalidRequest.Reason()}); derr == nil {
					ce = ce.WithDetail(det)
				}
				return ce
			}
			if err := stream.Send(&osmiav1.TransactionResponse{Result: &osmiav1.TransactionResponse_Step{Step: &osmiav1.StepResult{}}}); err != nil {
				return err
			}
		case *osmiav1.TransactionRequest_Commit:
			d.record("Transaction:COMMIT")
			return stream.Send(&osmiav1.TransactionResponse{Result: &osmiav1.TransactionResponse_Committed{Committed: &osmiav1.CommitTxResult{}}})
		case *osmiav1.TransactionRequest_Rollback:
			d.record("Transaction:ROLLBACK")
			return nil
		}
	}
}

func startRecordingSession(t *testing.T) (*session, *recordingDB) {
	t.Helper()
	rec := &recordingDB{}
	rpc := connect.NewServer()
	osmiav1connect.RegisterDatabaseServiceHandler(rpc, rec)
	mux := http.NewServeMux()
	connecthttp.Mount(mux, rpc)
	srv := httptest.NewUnstartedServer(mux)
	var protocols http.Protocols
	protocols.SetUnencryptedHTTP2(true)
	srv.Config.Protocols = &protocols
	srv.Start()
	t.Cleanup(srv.Close)
	db, closeIdle := newDatabaseClient(srv.Listener.Addr().String())
	t.Cleanup(closeIdle)
	return &session{db: db, out: newResultWriter(formatJSON, io.Discard)}, rec
}

// Standalone DDL and auth statements go through ExecuteTx, standalone queries
// go through Query, and statements inside BEGIN ... COMMIT go through
// Transaction, where a server INVALID_REQUEST aborts the open transaction.
func TestSessionRoutesDDLAndAuthThroughExecuteTxAndAbortsInTransaction(t *testing.T) {
	s, rec := startRecordingSession(t)
	ctx := t.Context()

	for _, sql := range []string{
		"CREATE TABLE t (id INT64, PRIMARY KEY (id))",
		"GRANT SELECT ON t TO reader",
		"SELECT * FROM t",
		"EXPLAIN SELECT * FROM t",
	} {
		if err := s.run(ctx, sql); err != nil {
			t.Fatalf("run %q: %v", sql, err)
		}
	}

	want := []string{
		"ExecuteTx:CREATE TABLE t (id INT64, PRIMARY KEY (id))",
		"ExecuteTx:GRANT SELECT ON t TO reader",
		"Query:SELECT * FROM t",
		"Query:EXPLAIN SELECT * FROM t",
	}
	if !slices.Equal(rec.calls, want) {
		t.Fatalf("standalone calls = %v, want %v", rec.calls, want)
	}

	for _, bad := range []string{
		"CREATE TABLE u (id INT64, PRIMARY KEY (id))",
		"GRANT SELECT ON t TO reader",
	} {
		if err := s.run(ctx, "BEGIN"); err != nil {
			t.Fatalf("BEGIN: %v", err)
		}
		err := s.run(ctx, bad)
		se, ok := errors.AsType[*statementError](err)
		if !ok || !se.aborted {
			t.Fatalf("run %q inside BEGIN = %v (aborted=%v), want aborted statementError", bad, err, ok && se.aborted)
		}
		if s.inTx() {
			t.Fatalf("session still inTx after server rejected %q", bad)
		}
	}
}
