package server

import (
	"context"

	osmiav1 "github.com/osmiadb/osmia/api/go/osmia/v1"
	"github.com/osmiadb/osmia/api/go/osmia/v1/osmiav1connect"
	"google.golang.org/protobuf/proto"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/exec"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// queryPartBytes is the size of the rows after which Query sends a part of
// its result.
const queryPartBytes = 1 << 20

// Query runs the query of the request on the last committed state, and
// sends its rows in parts, as it reads them. The first part has the columns.
// A result with no row has one part. The response has no limit of size.
//
// A send waits while the client does not read, by the flow control of the
// protocol, and the query reads no more meanwhile. When the query fails
// after some parts, the client has those parts, and then gets the error.
func (s *databaseService) Query(ctx context.Context, req *osmiav1.QueryRequest, stream osmiav1connect.DatabaseServiceQueryServerStream) error {
	switch {
	case req.GetTenant() != "":
		return dberr.New(reasons.Unimplemented, "this server does not build the field tenant of QueryRequest")
	case req.GetTag() != "":
		return dberr.New(reasons.Unimplemented, "this server does not build the field tag of QueryRequest")
	}
	ps, err := params(req.GetParams(), "the query")
	if err != nil {
		return err
	}
	l, err := s.running()
	if err != nil {
		return err
	}
	out := &queryParts{stream: stream}
	if err := l.Query(ctx, req.GetSql(), ps, out); err != nil {
		return s.failed(ctx, err)
	}
	return out.flush()
}

// queryParts is the exec.Rows of Query. It gathers the rows into parts, and
// sends each part on the stream when its rows reach queryPartBytes.
type queryParts struct {
	stream osmiav1connect.DatabaseServiceQueryServerStream
	// part is the part that is not sent yet, and size is the size of its
	// rows. part is nil before the columns.
	part *osmiav1.QueryResponse
	size int
	// sent is true after the first send.
	sent bool
}

var _ exec.Rows = (*queryParts)(nil)

// Columns starts the first part with the columns.
func (p *queryParts) Columns(cols []exec.Column) error {
	p.part = &osmiav1.QueryResponse{Columns: resultColumns(cols)}
	return nil
}

// Row adds the row to the part, and sends the part when its rows reach
// queryPartBytes.
func (p *queryParts) Row(values []types.Value) error {
	r := row(values)
	p.part.Rows = append(p.part.Rows, r)
	if p.size += proto.Size(r); p.size < queryPartBytes {
		return nil
	}
	return p.send()
}

// flush sends the part that has rows, or the first part when nothing was
// sent.
func (p *queryParts) flush() error {
	if p.part != nil && (len(p.part.Rows) > 0 || !p.sent) {
		return p.send()
	}
	return nil
}

// send sends the part, and starts the next one.
func (p *queryParts) send() error {
	if err := p.stream.Send(p.part); err != nil {
		return err
	}
	p.part, p.size, p.sent = &osmiav1.QueryResponse{}, 0, true
	return nil
}
