package harness

import (
	"encoding/json/v2"
	"fmt"
	"slices"
	"time"

	osmiav1 "github.com/osmiadb/osmia/api/go/osmia/v1"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// The methods of the requests that the load of a server sends: a batch, a
// Query, and an interactive transaction, which sends its statements one at a
// time on one stream.
const (
	MethodExecuteTx   = "ExecuteTx"
	MethodQuery       = "Query"
	MethodTransaction = "Transaction"
)

// The entry points of a server. gRPC uses HTTP/2 without TLS. HTTP/JSON
// uses the Connect protocol with JSON over HTTP/1.1.
const (
	EntryGRPC     = "grpc"
	EntryHTTPJSON = "http_json"
)

// Request is a request that an operation sent to a server: a batch of
// ExecuteTx, a Query, or an interactive transaction of Transaction.
type Request struct {
	Method     string `json:"method"`
	EntryPoint string `json:"entry_point"`
	// Life is the life of the server that got the request, from 0.
	Life int `json:"life"`
	// Tenant is the tenant ID of the transaction or of the Query, or ""
	// for none.
	Tenant string `json:"tenant,omitempty"`
	// Key is the idempotency key of a batch or of a Transaction, or "" for
	// none, and TTLSeconds its idempotency_ttl in seconds, or 0 when the
	// request leaves it out.
	Key        string `json:"key,omitempty"`
	TTLSeconds int64  `json:"ttl_seconds,omitzero"`
	// Steps are the statements of a batch, the one statement of a Query, or
	// the statements that a Transaction sent. A Transaction decides each
	// statement after the results of the statements before it, so the start
	// of a Transaction in the history has no statements, and Ops puts them in
	// from their own events.
	Steps []Step `json:"steps,omitempty"`
}

// Step is one statement of a request, with its parameters.
type Step struct {
	SQL    string  `json:"sql"`
	Params []Value `json:"params,omitempty"`
}

// Value is a value of a parameter or of a row. Exactly one of its members is
// set.
type Value struct {
	Null   bool    `json:"null,omitempty"`
	Int64  *int64  `json:"int64,omitempty"`
	String *string `json:"string,omitempty"`
	Bool   *bool   `json:"bool,omitempty"`
}

// Int64Value, StringValue, BoolValue, and NullValue return values of the
// kinds of their names.
func Int64Value(v int64) Value   { return Value{Int64: &v} }
func StringValue(v string) Value { return Value{String: &v} }
func BoolValue(v bool) Value     { return Value{Bool: &v} }
func NullValue() Value           { return Value{Null: true} }

// proto returns v as a value of osmia.v1.
func (v Value) proto() *osmiav1.Value {
	switch {
	case v.Int64 != nil:
		return &osmiav1.Value{Kind: &osmiav1.Value_Int64Value{Int64Value: *v.Int64}}
	case v.String != nil:
		return &osmiav1.Value{Kind: &osmiav1.Value_StringValue{StringValue: *v.String}}
	case v.Bool != nil:
		return &osmiav1.Value{Kind: &osmiav1.Value_BoolValue{BoolValue: *v.Bool}}
	}
	return &osmiav1.Value{Kind: &osmiav1.Value_Null{Null: structpb.NullValue_NULL_VALUE}}
}

// valueOfProto returns the value v of osmia.v1. It fails on a kind that the
// load does not write.
func valueOfProto(v *osmiav1.Value) (Value, error) {
	switch k := v.GetKind().(type) {
	case *osmiav1.Value_Null:
		return NullValue(), nil
	case *osmiav1.Value_Int64Value:
		return Int64Value(k.Int64Value), nil
	case *osmiav1.Value_StringValue:
		return StringValue(k.StringValue), nil
	case *osmiav1.Value_BoolValue:
		return BoolValue(k.BoolValue), nil
	}
	return Value{}, fmt.Errorf("a value of the kind %T, which the load does not write", v.GetKind())
}

// valueOf returns the value v of a row of the Table / State layer.
func valueOf(v types.Value) (Value, error) {
	if v.IsNull() {
		return NullValue(), nil
	}
	// The load writes only INT64, STRING, and BOOL. The other kinds fail after the switch.
	//exhaustive:ignore
	switch v.Kind() {
	case types.Int64:
		return Int64Value(v.AsInt64()), nil
	case types.String:
		return StringValue(v.AsString()), nil
	case types.Bool:
		return BoolValue(v.AsBool()), nil
	}
	return Value{}, fmt.Errorf("a value of the kind %s, which the load does not write", v.Kind())
}

// typed returns v as a value of the Table / State layer. It fails when v
// does not have exactly one member.
func (v Value) typed() (types.Value, error) {
	set := 0
	var out types.Value
	if v.Null {
		set++
		out = types.Null()
	}
	if v.Int64 != nil {
		set++
		out = types.Int64Value(*v.Int64)
	}
	if v.String != nil {
		set++
		out = types.StringValue(*v.String)
	}
	if v.Bool != nil {
		set++
		out = types.BoolValue(*v.Bool)
	}
	if set != 1 {
		return types.Value{}, fmt.Errorf("a value has %d of the members null, int64, string, and bool, and a value has exactly 1", set)
	}
	return out, nil
}

// Response is the answer of a server to a request that succeeded, or the
// results that a Transaction got before its end.
type Response struct {
	// Results holds the result of each statement of a batch, in the order of
	// the statements, the one result of a Query, or the result of each
	// statement of a Transaction that the server answered.
	Results []StepResult `json:"results"`
	// Replayed says that the server returned the first response of the
	// idempotency key of the request, and ran nothing. A replayed
	// Transaction has no results.
	Replayed bool `json:"replayed,omitempty"`
}

// defaultTTL is the TTL of the record of an idempotency key whose request
// leaves out idempotency_ttl.
const defaultTTL = time.Hour

// ttl returns the TTL of the record of the idempotency key of r.
func (r *Request) ttl() time.Duration {
	if r.TTLSeconds == 0 {
		return defaultTTL
	}
	return time.Duration(r.TTLSeconds) * time.Second
}

// StepResult is the result of one statement.
type StepResult struct {
	Count   uint64    `json:"count"`
	Columns []Column  `json:"columns,omitempty"`
	Rows    [][]Value `json:"rows,omitempty"`
}

// Column is a column of a result.
type Column struct {
	Name string `json:"name"`
	Type string `json:"type"`
}

// resultOf returns the result of a statement of osmia.v1.
func resultOf(count uint64, cols []*osmiav1.Column, rows []*osmiav1.Row) (StepResult, error) {
	r := StepResult{Count: count}
	for _, c := range cols {
		r.Columns = append(r.Columns, Column{Name: c.GetName(), Type: c.GetType()})
	}
	for _, row := range rows {
		vs := make([]Value, len(row.GetValues()))
		for i, v := range row.GetValues() {
			var err error
			if vs[i], err = valueOfProto(v); err != nil {
				return StepResult{}, err
			}
		}
		r.Rows = append(r.Rows, vs)
	}
	return r, nil
}

// rowSet returns the rows as a sorted list of their texts, so that two
// results with the same rows in any order give equal lists.
func rowSet(rows [][]Value) []string {
	out := make([]string, len(rows))
	for i, row := range rows {
		b, err := json.Marshal(row)
		if err != nil {
			out[i] = fmt.Sprintf("<%v>", err)
			continue
		}
		out[i] = string(b)
	}
	slices.Sort(out)
	return out
}
