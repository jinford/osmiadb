package conformance

import (
	"encoding/json/jsontext"
	"errors"
	"net/http"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/connect/v2/connectproto"
	osmiav1 "github.com/jinford/osmiadb/api/go/osmia/v1"
	"github.com/jinford/osmiadb/api/go/osmia/v1/osmiav1connect"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// client is a client of one entry point of a server.
type client struct {
	db   osmiav1connect.DatabaseServiceClient
	test osmiav1connect.TestServiceClient
}

// newClient returns a client that sends requests to s through the entry
// point e. gRPC uses HTTP/2 without TLS. HTTP/JSON uses the Connect protocol
// with JSON over HTTP/1.1.
func newClient(t *testing.T, s *osmiaServer, e entryPoint) *client {
	t.Helper()
	var protocols http.Protocols
	var opts []connecthttp.Option
	switch e {
	case entryGRPC:
		protocols.SetUnencryptedHTTP2(true)
		opts = append(opts, connecthttp.WithGRPC())
	case entryHTTPJSON:
		protocols.SetHTTP1(true)
		opts = append(opts, connecthttp.WithProtoJSON())
	default:
		t.Fatalf("no client for the entry point %q", e)
	}
	tr := &http.Transport{Protocols: &protocols}
	t.Cleanup(tr.CloseIdleConnections)
	cc := connect.NewClient(connecthttp.NewTransport(&http.Client{Transport: tr}, s.baseURL(), opts...))
	return &client{db: osmiav1connect.NewDatabaseServiceClient(cc), test: osmiav1connect.NewTestServiceClient(cc)}
}

// outcome is the result of one call, in a form that does not depend on the
// entry point. Two entry points that behave the same give equal outcomes.
type outcome struct {
	// method is the name of the RPC.
	method string
	// response is the response in the canonical form: compact Protobuf JSON.
	// It is "" when the call failed.
	response string
	// code is the code of the error, or 0 when the call succeeded.
	code connect.Code
	// reason and metadata are from the google.rpc.ErrorInfo of the error.
	// They are empty when the error has none.
	reason   string
	metadata map[string]string
}

// record returns the outcome of a call of method that returned res and err.
// It fails the test when err is not an error of the RPC protocol.
func record(t *testing.T, method string, res proto.Message, err error) outcome {
	t.Helper()
	o := outcome{method: method}
	if err == nil {
		b, err := protojson.Marshal(res)
		if err != nil {
			t.Fatalf("encode the response of %s: %v", method, err)
		}
		v := jsontext.Value(b)
		if err := v.Compact(); err != nil {
			t.Fatalf("compact the response of %s: %v", method, err)
		}
		o.response = string(v)
		return o
	}
	ce, ok := errors.AsType[*connect.Error](err)
	if !ok {
		t.Fatalf("%s failed outside the RPC protocol: %v", method, err)
	}
	o.code = ce.Code()
	for _, d := range ce.Details() {
		m, err := connectproto.UnmarshalErrorDetail(d)
		if err != nil {
			t.Fatalf("decode a detail of the error of %s: %v", method, err)
		}
		if info, ok := m.(*errdetails.ErrorInfo); ok {
			o.reason = info.GetReason()
			o.metadata = info.GetMetadata()
		}
	}
	return o
}

// getServerInfo calls GetServerInfo.
func (c *client) getServerInfo(t *testing.T) outcome {
	t.Helper()
	res, err := c.db.GetServerInfo(t.Context(), &osmiav1.GetServerInfoRequest{})
	return record(t, "GetServerInfo", res, err)
}
