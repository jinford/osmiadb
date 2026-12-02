package server

import (
	"fmt"

	osmiav1 "github.com/osmiadb/osmia/api/go/osmia/v1"
	"google.golang.org/protobuf/types/known/structpb"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/exec"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// params returns the values of the parameters of a statement. where names
// the statement in the messages, such as "the statement 2". It returns
// UNIMPLEMENTED for a value of a kind that the server does not build, and
// INVALID_REQUEST for a value with no kind.
func params(vs []*osmiav1.Value, where string) ([]types.Value, error) {
	out := make([]types.Value, len(vs))
	for i, v := range vs {
		switch k := v.GetKind().(type) {
		case *osmiav1.Value_Null:
			out[i] = types.Null()
		case *osmiav1.Value_BoolValue:
			out[i] = types.BoolValue(k.BoolValue)
		case *osmiav1.Value_Int64Value:
			out[i] = types.Int64Value(k.Int64Value)
		case *osmiav1.Value_StringValue:
			out[i] = types.StringValue(k.StringValue)
		case nil:
			//msgcheck:allow where names the statement by its position
			return nil, dberr.New(reasons.InvalidRequest, fmt.Sprintf("the parameter %d of %s has no value", i+1, where))
		default:
			field := v.ProtoReflect().WhichOneof(v.ProtoReflect().Descriptor().Oneofs().ByName("kind")).Name()
			//msgcheck:allow where names the statement by its position, and the field is a name of the schema of osmia.v1
			return nil, dberr.New(reasons.Unimplemented, fmt.Sprintf("the parameter %d of %s is a %s, which this server does not build", i+1, where, field))
		}
	}
	return out, nil
}

// value returns v as a Value of osmia.v1.
func value(v types.Value) *osmiav1.Value {
	if v.IsNull() {
		return &osmiav1.Value{Kind: &osmiav1.Value_Null{Null: structpb.NullValue_NULL_VALUE}}
	}
	switch v.Kind() {
	case types.Int64:
		return &osmiav1.Value{Kind: &osmiav1.Value_Int64Value{Int64Value: v.AsInt64()}}
	case types.String:
		return &osmiav1.Value{Kind: &osmiav1.Value_StringValue{StringValue: v.AsString()}}
	case types.Bool:
		return &osmiav1.Value{Kind: &osmiav1.Value_BoolValue{BoolValue: v.AsBool()}}
	}
	panic(fmt.Sprintf("server: a value has the kind %s, which has no Value of osmia.v1", v.Kind()))
}

// resultColumns returns the columns of a result as columns of osmia.v1.
func resultColumns(cols []exec.Column) []*osmiav1.Column {
	if cols == nil {
		return nil
	}
	out := make([]*osmiav1.Column, len(cols))
	for i, c := range cols {
		out[i] = &osmiav1.Column{Name: c.Name, Type: c.Type.String()}
	}
	return out
}

// row returns the values of one row as a row of osmia.v1.
func row(values []types.Value) *osmiav1.Row {
	r := &osmiav1.Row{Values: make([]*osmiav1.Value, len(values))}
	for i, v := range values {
		r.Values[i] = value(v)
	}
	return r
}

// stepResult returns the result of one statement of a batch as a StepResult
// of osmia.v1.
func stepResult(res exec.Result) *osmiav1.StepResult {
	out := &osmiav1.StepResult{Count: res.Count}
	if res.Columns != nil {
		out.Rows = &osmiav1.ResultSet{Columns: resultColumns(res.Columns), Rows: make([]*osmiav1.Row, len(res.Rows))}
		for i, r := range res.Rows {
			out.Rows.Rows[i] = row(r)
		}
	}
	return out
}
