package server

import (
	"context"

	osmiav1 "github.com/osmiadb/osmia/api/go/osmia/v1"
	"github.com/osmiadb/osmia/api/go/osmia/v1/osmiav1connect"
	"google.golang.org/protobuf/proto"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
)

// queryPartBytes is the size of the rows after which Query sends a part of
// its result.
const queryPartBytes = 1 << 20

// Query runs the query of the request on the last committed state, and
// sends its rows in parts. The first part has the columns. A result with no
// row has one part.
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
	res, err := l.Query(ctx, req.GetSql(), ps)
	if err != nil {
		return s.failed(ctx, err)
	}
	part := &osmiav1.QueryResponse{Columns: resultColumns(res.Columns)}
	size := 0
	for _, values := range res.Rows {
		r := row(values)
		part.Rows = append(part.Rows, r)
		if size += proto.Size(r); size < queryPartBytes {
			continue
		}
		if err := stream.Send(part); err != nil {
			return err
		}
		part, size = &osmiav1.QueryResponse{}, 0
	}
	if len(part.Rows) > 0 || part.Columns != nil {
		return stream.Send(part)
	}
	return nil
}
