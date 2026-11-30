package conformance

import (
	"encoding/base64"
	"io"
	"net/http"
	"strconv"
	"strings"
	"testing"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	spb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
)

// grpcInvalidArgument is the number of the gRPC code INVALID_ARGUMENT.
const grpcInvalidArgument = 3

// A gRPC unary request whose body has no message breaks the form of a
// request. It fails with INVALID_ARGUMENT and the reason INVALID_REQUEST,
// not with UNIMPLEMENTED, because the RPC is implemented.
func TestUnaryRequestWithNoMessageIsInvalidRequest(t *testing.T) {
	parallel(t)
	s := startServer(t)
	var protocols http.Protocols
	protocols.SetUnencryptedHTTP2(true)
	tr := &http.Transport{Protocols: &protocols}
	t.Cleanup(tr.CloseIdleConnections)
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost,
		s.baseURL()+"/osmia.v1.DatabaseService/GetServerInfo", strings.NewReader(""))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/grpc")
	req.Header.Set("Te", "trailers")
	res, err := (&http.Client{Transport: tr}).Do(req)
	if err != nil {
		t.Fatalf("send the request with no message: %v", err)
	}
	if _, err := io.Copy(io.Discard, res.Body); err != nil {
		t.Fatalf("read the response: %v", err)
	}
	if err := res.Body.Close(); err != nil {
		t.Fatal(err)
	}
	trailer := func(name string) string {
		if v := res.Trailer.Get(name); v != "" {
			return v
		}
		return res.Header.Get(name)
	}
	if code, err := strconv.Atoi(trailer("Grpc-Status")); err != nil || code != grpcInvalidArgument {
		t.Fatalf("grpc-status = %q, want %d (INVALID_ARGUMENT)", trailer("Grpc-Status"), grpcInvalidArgument)
	}
	b, err := base64.RawStdEncoding.DecodeString(strings.TrimRight(trailer("Grpc-Status-Details-Bin"), "="))
	if err != nil {
		t.Fatalf("decode grpc-status-details-bin: %v", err)
	}
	var st spb.Status
	if err := proto.Unmarshal(b, &st); err != nil {
		t.Fatalf("decode the status: %v", err)
	}
	var infos []*errdetails.ErrorInfo
	for _, d := range st.GetDetails() {
		m, err := anypb.UnmarshalNew(d, proto.UnmarshalOptions{})
		if err != nil {
			t.Fatalf("decode a detail: %v", err)
		}
		if info, ok := m.(*errdetails.ErrorInfo); ok {
			infos = append(infos, info)
		}
	}
	if len(infos) != 1 || infos[0].GetReason() != "INVALID_REQUEST" || infos[0].GetDomain() != "osmiadb" {
		t.Errorf("the details are %v, want one ErrorInfo with the reason INVALID_REQUEST", infos)
	}
	t.Logf("covers reason INVALID_REQUEST")
}
