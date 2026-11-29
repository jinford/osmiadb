package server

import (
	"context"

	osmiav1 "github.com/jinford/osmiadb/api/go/osmia/v1"
	"github.com/jinford/osmiadb/api/go/osmia/v1/osmiav1connect"
	"github.com/jinford/osmiadb/internal/version"
)

// databaseService serves DatabaseService. A method that it does not define
// returns UNIMPLEMENTED.
type databaseService struct {
	osmiav1connect.UnimplementedDatabaseServiceHandler
	d Deps
}

func newDatabaseService(d Deps) *databaseService { return &databaseService{d: d} }

// GetServerInfo returns the version of this build and the level of the
// finalized features.
func (*databaseService) GetServerInfo(context.Context, *osmiav1.GetServerInfoRequest) (*osmiav1.GetServerInfoResponse, error) {
	return &osmiav1.GetServerInfoResponse{Version: version.String(), FeatureLevel: version.FeatureLevel()}, nil
}
