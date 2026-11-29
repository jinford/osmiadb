package dberr

import (
	"errors"
	"strings"
	"testing"
	"unicode/utf8"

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
	ce := e.Wire("4bf92f3577b34da6a3ce929d0e0e4736")
	if ce.Code() != connect.CodeInternal || errors.Is(ce, cause) || len(ce.Details()) != 0 ||
		strings.Contains(ce.Message(), "secret") {
		t.Errorf("Wire = %v with %d details, want INTERNAL without the cause", ce, len(ce.Details()))
	}
	if !strings.Contains(ce.Message(), "4bf92f3577b34da6a3ce929d0e0e4736") {
		t.Errorf("the message %q does not have the trace ID", ce.Message())
	}
}

// size returns the size of ce as MaxBytes counts it.
func size(t *testing.T, ce *connect.Error) int {
	t.Helper()
	n := len(ce.Message())
	for _, d := range ce.Details() {
		m, err := connectproto.UnmarshalErrorDetail(d)
		if err != nil {
			t.Fatal(err)
		}
		for k, v := range m.(*errdetails.ErrorInfo).GetMetadata() {
			n += len(k) + len(v)
		}
	}
	return n
}

func TestWireCutsALongMessageToTheLimit(t *testing.T) {
	name := strings.Repeat("é", MaxBytes)
	ce := New(reasons.ObjectNotFound, "table "+name+" does not exist",
		Field(reasons.MetadataObjectType, "table"), Field(reasons.MetadataObjectName, "app.users")).Wire("t")
	if got := size(t, ce); got > MaxBytes || got < MaxBytes-len("é")-len(ellipsis) {
		t.Errorf("the error has %d bytes, want at most %d and close to it", got, MaxBytes)
	}
	if !utf8.ValidString(ce.Message()) || !strings.HasSuffix(ce.Message(), ellipsis) {
		t.Errorf("the cut message is not valid UTF-8 that ends with %q", ellipsis)
	}
	m, err := connectproto.UnmarshalErrorDetail(ce.Details()[0])
	if err != nil {
		t.Fatal(err)
	}
	if got := m.(*errdetails.ErrorInfo).GetMetadata()["objectName"]; got != "app.users" {
		t.Errorf("objectName = %q, want the value without a cut", got)
	}
}

func TestWireCutsTheMetadataOnlyWhenItAloneExceedsTheLimit(t *testing.T) {
	long := strings.Repeat("a", MaxBytes)
	ce := New(reasons.ObjectNotFound, "the object does not exist",
		Field(reasons.MetadataObjectType, "table"), Field(reasons.MetadataObjectName, long)).Wire("t")
	if got := size(t, ce); got > MaxBytes {
		t.Errorf("the error has %d bytes, want at most %d", got, MaxBytes)
	}
}

func TestWireKeepsAnErrorWithinTheLimit(t *testing.T) {
	msg := strings.Repeat("m", MaxBytes-len("objectName")-len("x"))
	ce := New(reasons.ObjectNotFound, msg, Field(reasons.MetadataObjectName, "x")).Wire("t")
	if ce.Message() != msg {
		t.Error("Wire cut a message that fits in the limit")
	}
}

func TestWireCutsAnErrorWithoutReason(t *testing.T) {
	ce := New(reasons.Cancelled, strings.Repeat("m", MaxBytes+1)).Wire("t")
	if ce.Code() != connect.CodeCanceled || len(ce.Details()) != 0 || len(ce.Message()) > MaxBytes {
		t.Errorf("Wire = %d bytes with code %v and %d details, want CANCELLED without details within the limit",
			len(ce.Message()), ce.Code(), len(ce.Details()))
	}
}
