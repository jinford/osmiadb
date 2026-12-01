package conformance

import (
	"encoding/json/jsontext"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"testing"

	"connectrpc.com/connect/v2"
	"connectrpc.com/connect/v2/connecthttp"
	"connectrpc.com/connect/v2/connectproto"
	osmiav1 "github.com/osmiadb/osmia/api/go/osmia/v1"
	"github.com/osmiadb/osmia/api/go/osmia/v1/osmiav1connect"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// clientReadMaxBytes is the limit of the size of a response message that a
// client reads. A response of ExecuteTx has up to 64 MiB in Protobuf, and its
// JSON takes more bytes.
const clientReadMaxBytes = 256 << 20

// client is a client of one entry point of a server.
type client struct {
	db   osmiav1connect.DatabaseServiceClient
	test osmiav1connect.TestServiceClient
}

// newClient returns a client that sends requests to s through the entry
// point e. gRPC uses HTTP/2 without TLS. HTTP/JSON uses the Connect protocol
// with JSON over HTTP/1.1. The client reads a response message of up to
// clientReadMaxBytes.
func newClient(t *testing.T, s *osmiaServer, e entryPoint) *client {
	t.Helper()
	return newClientWith(t, s, e, func(*http.Transport) {})
}

// newClientWith returns a client as newClient does, after configure changed
// the transport of the client.
func newClientWith(t *testing.T, s *osmiaServer, e entryPoint, configure func(*http.Transport)) *client {
	t.Helper()
	var protocols http.Protocols
	opts := []connecthttp.Option{connecthttp.WithReadMaxBytes(clientReadMaxBytes)}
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
	configure(tr)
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
// When t runs in a combination of a scenario, record also adds the outcome to
// the outcomes of that combination. It fails the test when err is not an
// error of the RPC protocol.
func record(t *testing.T, method string, res proto.Message, err error) outcome {
	t.Helper()
	o := outcomeOf(t, method, res, err)
	outcomes.add(t, o)
	return o
}

// outcomeOf returns the outcome of a call of method that returned res and
// err.
func outcomeOf(t *testing.T, method string, res proto.Message, err error) outcome {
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
	outputCheck.checkError(t, method, ce)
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

// equal reports whether o and p are the same outcome.
func (o outcome) equal(p outcome) bool {
	return o.method == p.method && o.response == p.response && o.code == p.code &&
		o.reason == p.reason && maps.Equal(o.metadata, p.metadata)
}

// String returns the outcome in a form for the messages of the tests.
func (o outcome) String() string {
	if o.code == 0 {
		return fmt.Sprintf("%s: %s", o.method, o.response)
	}
	return fmt.Sprintf("%s: code %s, reason %q, metadata %v", o.method, o.code, o.reason, o.metadata)
}

// outcomes holds the outcomes that the running combinations of scenarios
// record, by the name of the subtest of each combination.
var outcomes = &outcomeRecords{byTest: map[string]*[]outcome{}}

// outcomeRecords holds the outcomes of each running combination.
type outcomeRecords struct {
	mu     sync.Mutex
	byTest map[string]*[]outcome
}

// collect starts to collect the outcomes that t and its subtests record. It
// returns the slice that the outcomes go to. The collection stops when t
// ends.
func (r *outcomeRecords) collect(t *testing.T) *[]outcome {
	t.Helper()
	got := new([]outcome)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.byTest[t.Name()] = got
	t.Cleanup(func() {
		r.mu.Lock()
		defer r.mu.Unlock()
		delete(r.byTest, t.Name())
	})
	return got
}

// add adds o to the outcomes of the nearest test that collects outcomes: t,
// or the test that t is a subtest of. It does nothing when no such test
// collects outcomes.
func (r *outcomeRecords) add(t *testing.T, o outcome) {
	r.mu.Lock()
	defer r.mu.Unlock()
	name := t.Name()
	for {
		if got, ok := r.byTest[name]; ok {
			*got = append(*got, o)
			return
		}
		i := strings.LastIndex(name, "/")
		if i < 0 {
			return
		}
		name = name[:i]
	}
}

// entryComparison compares the outcomes of the combinations of one scenario
// that differ only in the entry point. It fails the test of the scenario when
// two such combinations give different outcomes.
type entryComparison struct {
	mu      sync.Mutex
	results map[combination]entryResult
}

// entryResult is what one combination of a scenario recorded.
type entryResult struct {
	outcomes []outcome
	skipped  bool
}

// compareEntryPoints returns an entryComparison for the scenario that t
// runs. It compares the outcomes when t ends, after every subtest of t has
// ended.
func compareEntryPoints(t *testing.T) *entryComparison {
	t.Helper()
	ec := &entryComparison{results: map[combination]entryResult{}}
	t.Cleanup(func() { ec.check(t) })
	return ec
}

// track collects the outcomes that t records while it runs the combination
// c. It does nothing when the entry point axis does not apply to c.
func (ec *entryComparison) track(t *testing.T, c combination) {
	t.Helper()
	if c.entryPoint == "" {
		return
	}
	got := outcomes.collect(t)
	t.Cleanup(func() {
		ec.mu.Lock()
		defer ec.mu.Unlock()
		ec.results[c] = entryResult{outcomes: slices.Clone(*got), skipped: t.Skipped()}
	})
}

// check fails t when two combinations that differ only in the entry point
// gave different outcomes. It compares each entry point with the first one,
// in the order of entryPoints. It does not compare a combination that was
// skipped.
func (ec *entryComparison) check(t *testing.T) {
	t.Helper()
	ec.mu.Lock()
	defer ec.mu.Unlock()
	groups := map[combination][]combination{}
	for c, r := range ec.results {
		if r.skipped {
			continue
		}
		key := c
		key.entryPoint = ""
		groups[key] = append(groups[key], c)
	}
	for _, key := range slices.SortedFunc(maps.Keys(groups), byName) {
		g := groups[key]
		slices.SortFunc(g, func(a, b combination) int {
			return slices.Index(entryPoints, a.entryPoint) - slices.Index(entryPoints, b.entryPoint)
		})
		for _, c := range g[1:] {
			if diff := outcomeDiff(ec.results[g[0]].outcomes, ec.results[c].outcomes); diff != "" {
				t.Errorf("%s and %s give different outcomes: %s", g[0].name(), c.name(), diff)
			}
		}
	}
}

// byName orders combinations by their names.
func byName(a, b combination) int { return strings.Compare(a.name(), b.name()) }

// outcomeDiff describes the first difference between the outcomes a and b.
// It returns "" when they are the same.
func outcomeDiff(a, b []outcome) string {
	for i := range min(len(a), len(b)) {
		if !a[i].equal(b[i]) {
			return fmt.Sprintf("call %d is {%v} and {%v}", i+1, a[i], b[i])
		}
	}
	if len(a) != len(b) {
		return fmt.Sprintf("%d calls and %d calls", len(a), len(b))
	}
	return ""
}

// getServerInfo calls GetServerInfo.
func (c *client) getServerInfo(t *testing.T) outcome {
	t.Helper()
	res, err := c.db.GetServerInfo(t.Context(), &osmiav1.GetServerInfoRequest{})
	return record(t, "GetServerInfo", res, err)
}

// executeTx calls ExecuteTx with req.
func (c *client) executeTx(t *testing.T, req *osmiav1.ExecuteTxRequest) outcome {
	t.Helper()
	res, err := c.db.ExecuteTx(t.Context(), req)
	return record(t, "ExecuteTx", res, err)
}

// query calls Query with req, and reads every part of its result. The
// outcome and the response hold the parts as one QueryResponse: the columns
// of the first part, and the rows of every part, in order. When the call
// fails, the outcome has the error, and the response has the parts before
// the error.
func (c *client) query(t *testing.T, req *osmiav1.QueryRequest) (outcome, *osmiav1.QueryResponse) {
	t.Helper()
	all := &osmiav1.QueryResponse{}
	stream, err := c.db.Query(t.Context(), req)
	if err != nil {
		return record(t, "Query", nil, err), all
	}
	for first := true; ; first = false {
		part, err := stream.Receive()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			if cerr := stream.Close(); cerr != nil {
				t.Fatalf("close the stream of Query: %v", cerr)
			}
			return record(t, "Query", nil, err), all
		}
		if first {
			all.Columns = part.GetColumns()
		}
		all.Rows = append(all.Rows, part.GetRows()...)
	}
	if err := stream.Close(); err != nil {
		t.Fatalf("close the stream of Query: %v", err)
	}
	return record(t, "Query", all, nil), all
}

// settle calls Settle with req.
func (c *client) settle(t *testing.T, req *osmiav1.SettleRequest) outcome {
	t.Helper()
	res, err := c.db.Settle(t.Context(), req)
	return record(t, "Settle", res, err)
}

// control calls Control with req.
func (c *client) control(t *testing.T, req *osmiav1.ControlRequest) outcome {
	t.Helper()
	res, err := c.db.Control(t.Context(), req)
	return record(t, "Control", res, err)
}
