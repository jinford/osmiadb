package server

import "github.com/jinford/osmiadb/api/go/osmia/v1/osmiav1connect"

// testService serves TestService. A method that it does not define returns
// UNIMPLEMENTED.
type testService struct {
	osmiav1connect.UnimplementedTestServiceHandler
	d Deps
}

func newTestService(d Deps) *testService { return &testService{d: d} }
