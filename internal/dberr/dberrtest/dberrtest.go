// Package dberrtest helps tests read the errors of package dberr as a
// client reads them.
package dberrtest

import (
	"errors"
	"testing"

	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/genproto/googleapis/rpc/errdetails"

	"github.com/osmiadb/osmia/internal/dberr"
)

// Metadata returns the metadata that a client reads from err, which is a
// *dberr.Error or wraps one. It fails the test when err is no such error.
func Metadata(t testing.TB, err error) map[string]string {
	t.Helper()
	e, ok := errors.AsType[*dberr.Error](err)
	if !ok {
		t.Fatalf("%v is no error of the DB", err)
	}
	for _, d := range e.Wire("t").Details() {
		m, err := connectproto.UnmarshalErrorDetail(d)
		if err != nil {
			t.Fatal(err)
		}
		if info, ok := m.(*errdetails.ErrorInfo); ok {
			return info.GetMetadata()
		}
	}
	t.Fatalf("%v has no ErrorInfo", err)
	return nil
}
