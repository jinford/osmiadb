package dberr

import (
	"errors"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/genproto/googleapis/rpc/errdetails"

	"github.com/jinford/osmiadb/internal/gen/defs/reasons"
)

func TestWireHasTheCodeTheMessageAndErrorInfo(t *testing.T) {
	ce := New(reasons.ObjectNotFound, "table app.users does not exist",
		Field(reasons.MetadataObjectType, "table"), Field(reasons.MetadataObjectName, "app.users")).Wire("t")
	if ce.Code() != connect.CodeNotFound || ce.Message() != "table app.users does not exist" {
		t.Errorf("Wire = %v, want NOT_FOUND with the message", ce)
	}
	if len(ce.Details()) != 1 {
		t.Fatalf("Wire has %d details, want 1", len(ce.Details()))
	}
	m, err := connectproto.UnmarshalErrorDetail(ce.Details()[0])
	if err != nil {
		t.Fatal(err)
	}
	info, ok := m.(*errdetails.ErrorInfo)
	if !ok || info.GetReason() != "OBJECT_NOT_FOUND" || info.GetDomain() != "osmiadb" ||
		info.GetMetadata()["objectType"] != "table" || info.GetMetadata()["objectName"] != "app.users" {
		t.Errorf("the detail is %v, want ErrorInfo of OBJECT_NOT_FOUND with the metadata", m)
	}
}

func TestInternalDoesNotSendTheCause(t *testing.T) {
	cause := errors.New("the secret cause")
	e := Internal(cause)
	if !errors.Is(e, cause) {
		t.Error("Internal does not wrap its cause")
	}
	ce := e.Wire("t")
	if ce.Code() != connect.CodeInternal || errors.Is(ce, cause) || len(ce.Details()) != 0 {
		t.Errorf("Wire = %v with %d details, want INTERNAL without the cause", ce, len(ce.Details()))
	}
}
