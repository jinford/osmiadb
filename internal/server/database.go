package server

import "github.com/jinford/osmiadb/api/go/osmia/v1/osmiav1connect"

// databaseService serves DatabaseService. A method that it does not define
// returns UNIMPLEMENTED.
type databaseService struct {
	osmiav1connect.UnimplementedDatabaseServiceHandler
	d Deps
}

func newDatabaseService(d Deps) *databaseService { return &databaseService{d: d} }
