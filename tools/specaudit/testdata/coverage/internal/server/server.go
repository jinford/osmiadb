// Package server uses some items of the lists.
package server

import (
	"connectrpc.com/connect/v2"
	"google.golang.org/genproto/googleapis/rpc/errdetails"

	v1 "example.com/fx/api/go/osmia/v1"
	"example.com/fx/api/go/osmia/v1/osmiav1connect"
	"example.com/fx/internal/gen/defs/events"
	"example.com/fx/internal/gen/defs/metrics"
	"example.com/fx/internal/gen/defs/reasons"
	"example.com/fx/internal/gen/defs/serverflags"
)

type service struct {
	osmiav1connect.UnimplementedDatabaseServiceHandler
}

func (*service) GetServerInfo(*v1.GetServerInfoRequest) (*v1.GetServerInfoResponse, error) {
	return &v1.GetServerInfoResponse{Version: "1"}, nil
}

// Patterns holds the patterns of the endpoints.
var Patterns = []string{"GET /metrics"}

// Run uses the items.
func Run(e reasons.Error) (string, error) {
	osmiav1connect.RegisterDatabaseServiceHandler(&service{})
	_ = serverflags.InMemory
	var reg metrics.Registry
	reg.RegisterOsmiaBuildInfo()
	reg.RegisterOsmiaRpcRequestsTotal()
	_ = metrics.Items()
	_ = &v1.Value{}
	_ = events.ServerStarted()
	info := &errdetails.ErrorInfo{Reason: e.Reason(), Domain: "fx"}
	info.Reason = e.Reason()
	if e == reasons.InvalidRequest {
		return info.Reason, connect.NewError(e.Code(), "invalid")
	}
	return "", connect.NewError(connect.CodeUnimplemented, "not implemented")
}
