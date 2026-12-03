package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/genproto/googleapis/rpc/errdetails"

	osmiav1 "github.com/osmiadb/osmia/api/go/osmia/v1"
	"github.com/osmiadb/osmia/api/go/osmia/v1/osmiav1connect"
	"github.com/osmiadb/osmia/internal/gen/defs/statements"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
)

// newDatabaseClient returns a client of the server at addr. It speaks gRPC
// over HTTP/2 without TLS, and closes its idle connections when close runs.
func newDatabaseClient(addr string) (db osmiav1connect.DatabaseServiceClient, closeIdle func()) {
	var protocols http.Protocols
	protocols.SetUnencryptedHTTP2(true)
	tr := &http.Transport{Protocols: &protocols}
	cc := connect.NewClient(connecthttp.NewTransport(&http.Client{Transport: tr}, "http://"+addr, connecthttp.WithGRPC()))
	return osmiav1connect.NewDatabaseServiceClient(cc), tr.CloseIdleConnections
}

// session runs the statements of one run of osmia sql. Outside a
// transaction, it sends a query with Query and every other statement with
// ExecuteTx, each as its own transaction. BEGIN opens a Transaction stream,
// and the statements up to COMMIT or ROLLBACK go through it.
type session struct {
	db   osmiav1connect.DatabaseServiceClient
	opts remoteOptions
	out  resultWriter
	tx   *osmiav1connect.DatabaseServiceTransactionClientStream
}

// statementError is the failure of a statement. aborted says that the
// failure ended an open transaction.
type statementError struct {
	err     error
	aborted bool
}

func (e *statementError) Error() string { return e.err.Error() }
func (e *statementError) Unwrap() error { return e.err }

// inTx says whether a transaction is open.
func (s *session) inTx() bool { return s.tx != nil }

// run runs one statement.
func (s *session) run(ctx context.Context, sql string) error {
	tc, ok, perr := syntax.ParseTxControl(sql)
	switch {
	case ok && perr != nil:
		return &statementError{err: fmt.Errorf("%s: %w", strings.ToUpper(strings.Fields(sql)[0]), perr)}
	case ok && tc.Kind == statements.Begin:
		return s.begin(ctx, tc)
	case ok && tc.Kind == statements.Commit:
		return s.commit()
	case ok:
		return s.rollback()
	case s.inTx():
		return s.step(sql)
	}
	if parsed, err := syntax.Parse(sql); err == nil && parsed.Statement.Kind().Class().Sends(statements.RpcQuery) {
		return s.query(ctx, sql)
	}
	return s.execute(ctx, sql)
}

func (s *session) begin(ctx context.Context, tc syntax.TxControl) error {
	if s.inTx() {
		return &statementError{err: errors.New("BEGIN: a transaction is already open; end it with COMMIT or ROLLBACK first")}
	}
	tenant := s.opts.tenant
	if tc.HasTenant {
		if tenant != "" && tenant != tc.Tenant {
			return &statementError{err: errors.New("BEGIN: the tenant ID of FOR TENANT is not the tenant ID of --tenant; give one of them")}
		}
		tenant = tc.Tenant
	}
	stream, err := s.db.Transaction(ctx)
	if err != nil {
		return &statementError{err: rpcError("BEGIN", err)}
	}
	begin := &osmiav1.TransactionRequest{Action: &osmiav1.TransactionRequest_Begin{Begin: &osmiav1.BeginTx{Tenant: tenant, Tag: s.opts.tag}}}
	if err := stream.Send(begin); err != nil && !errors.Is(err, io.EOF) {
		return &statementError{err: rpcError("BEGIN", closeStream(stream, err))}
	}
	resp, err := stream.Receive()
	if err != nil {
		return &statementError{err: rpcError("BEGIN", closeStream(stream, err))}
	}
	if resp.GetBegun() == nil {
		return &statementError{err: rpcError("BEGIN", closeStream(stream, errors.New("the server answered BEGIN with another response than begun")))}
	}
	s.tx = &stream
	return s.out.done("BEGIN")
}

func (s *session) commit() error {
	if !s.inTx() {
		return &statementError{err: errors.New("COMMIT: no transaction is open")}
	}
	stream := s.end()
	commit := &osmiav1.TransactionRequest{Action: &osmiav1.TransactionRequest_Commit{Commit: &osmiav1.CommitTx{}}}
	if err := stream.Send(commit); err != nil && !errors.Is(err, io.EOF) {
		return &statementError{err: rpcError("COMMIT", closeStream(stream, err)), aborted: true}
	}
	resp, err := stream.Receive()
	if err == nil && resp.GetCommitted() == nil {
		err = errors.New("the server answered COMMIT with another response than committed")
	}
	if err != nil {
		return &statementError{err: rpcError("COMMIT", closeStream(stream, err)), aborted: true}
	}
	if err := closeStream(stream, nil); err != nil {
		return &statementError{err: rpcError("COMMIT", err)}
	}
	return s.out.done("COMMIT")
}

func (s *session) rollback() error {
	if !s.inTx() {
		return &statementError{err: errors.New("ROLLBACK: no transaction is open")}
	}
	if err := s.abandon(); err != nil {
		return &statementError{err: rpcError("ROLLBACK", err)}
	}
	return s.out.done("ROLLBACK")
}

// abandon rolls back the open transaction.
func (s *session) abandon() error {
	stream := s.end()
	rollback := &osmiav1.TransactionRequest{Action: &osmiav1.TransactionRequest_Rollback{Rollback: &osmiav1.RollbackTx{}}}
	if err := stream.Send(rollback); err != nil && !errors.Is(err, io.EOF) {
		return closeStream(stream, err)
	}
	return closeStream(stream, nil)
}

// end forgets the open transaction, and returns its stream.
func (s *session) end() osmiav1connect.DatabaseServiceTransactionClientStream {
	stream := *s.tx
	s.tx = nil
	return stream
}

// closeStream ends a Transaction stream. It closes the requests, reads the
// responses until the server ends the stream, and returns err, or the error
// with which the server ended the stream.
func closeStream(stream osmiav1connect.DatabaseServiceTransactionClientStream, err error) error {
	cerr := stream.CloseSend()
	for err == nil {
		_, rerr := stream.Receive()
		if errors.Is(rerr, io.EOF) {
			break
		}
		err = rerr
	}
	if err == nil {
		err = cerr
	}
	if closeErr := stream.Close(); err == nil {
		err = closeErr
	}
	return err
}

func (s *session) step(sql string) error {
	stream := *s.tx
	req := &osmiav1.TransactionRequest{Action: &osmiav1.TransactionRequest_Execute{Execute: &osmiav1.SqlStep{Sql: sql}}}
	err := stream.Send(req)
	var resp *osmiav1.TransactionResponse
	if err == nil || errors.Is(err, io.EOF) {
		resp, err = stream.Receive()
	}
	if err == nil && resp.GetStep() == nil {
		err = errors.New("the server answered a statement with another response than step")
	}
	if err != nil {
		s.tx = nil
		return &statementError{err: rpcError("", closeStream(stream, err)), aborted: true}
	}
	return s.writeStep(resp.GetStep())
}

func (s *session) query(ctx context.Context, sql string) error {
	stream, err := s.db.Query(ctx, &osmiav1.QueryRequest{Sql: sql, Tenant: s.opts.tenant, Tag: s.opts.tag})
	if err != nil {
		return &statementError{err: rpcError("", err)}
	}
	started := false
	for {
		resp, err := stream.Receive()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			_ = stream.Close() // the error of the stream is the failure
			return &statementError{err: rpcError("", err)}
		}
		if !started {
			started = true
			if err := s.out.columns(resp.GetColumns()); err != nil {
				return errors.Join(err, stream.Close())
			}
		}
		for _, r := range resp.GetRows() {
			if err := s.out.row(r.GetValues()); err != nil {
				return errors.Join(err, stream.Close())
			}
		}
	}
	if err := stream.Close(); err != nil {
		return &statementError{err: rpcError("", err)}
	}
	if !started {
		if err := s.out.columns(nil); err != nil {
			return err
		}
	}
	return s.out.end()
}

func (s *session) execute(ctx context.Context, sql string) error {
	resp, err := s.db.ExecuteTx(ctx, &osmiav1.ExecuteTxRequest{
		Statements: []*osmiav1.SqlStep{{Sql: sql}},
		Tenant:     s.opts.tenant,
		Tag:        s.opts.tag,
	})
	if err != nil {
		return &statementError{err: rpcError("", err)}
	}
	if len(resp.GetResults()) != 1 {
		return &statementError{err: fmt.Errorf("the server returned %d results for one statement", len(resp.GetResults()))}
	}
	return s.writeStep(resp.GetResults()[0])
}

// writeStep writes the result of one statement: its rows, or its count when
// it returns no rows.
func (s *session) writeStep(r *osmiav1.StepResult) error {
	cols := r.GetRows().GetColumns()
	if len(cols) == 0 {
		return s.out.count(r.GetCount())
	}
	if err := s.out.columns(cols); err != nil {
		return err
	}
	for _, row := range r.GetRows().GetRows() {
		if err := s.out.row(row.GetValues()); err != nil {
			return err
		}
	}
	return s.out.end()
}

// rpcError returns the error of a call for a person: the reason, the code,
// and the message of the error. word names the statement of the CLI, or is
// "".
func rpcError(word string, err error) error {
	prefix := ""
	if word != "" {
		prefix = word + ": "
	}
	ce, ok := errors.AsType[*connect.Error](err)
	if !ok {
		return fmt.Errorf("%s%w", prefix, err)
	}
	reason := ""
	for _, d := range ce.Details() {
		if m, derr := connectproto.UnmarshalErrorDetail(d); derr == nil {
			if info, ok := m.(*errdetails.ErrorInfo); ok {
				reason = info.GetReason()
			}
		}
	}
	if reason == "" {
		return fmt.Errorf("%s%s: %s", prefix, ce.Code(), ce.Message())
	}
	return fmt.Errorf("%s%s (%s): %s", prefix, reason, ce.Code(), ce.Message())
}
