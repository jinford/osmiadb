package cli

import (
	"bytes"
	"math"
	"strings"
	"testing"
	"time"

	"google.golang.org/genproto/googleapis/type/date"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"
	"google.golang.org/protobuf/types/known/timestamppb"

	osmiav1 "github.com/osmiadb/osmia/api/go/osmia/v1"
)

func TestValuesInTextAndInJSON(t *testing.T) {
	ts := time.Date(2026, 12, 3, 1, 2, 3, 400000000, time.UTC)
	tests := []struct {
		v          *osmiav1.Value
		text, json string
	}{
		{nil, "NULL", "null"},
		{&osmiav1.Value{Kind: &osmiav1.Value_Null{Null: structpb.NullValue_NULL_VALUE}}, "NULL", "null"},
		{&osmiav1.Value{Kind: &osmiav1.Value_BoolValue{BoolValue: true}}, "true", "true"},
		{&osmiav1.Value{Kind: &osmiav1.Value_Int64Value{Int64Value: math.MinInt64}}, "-9223372036854775808", "-9223372036854775808"},
		{&osmiav1.Value{Kind: &osmiav1.Value_Uint64Value{Uint64Value: math.MaxUint64}}, "18446744073709551615", "18446744073709551615"},
		{&osmiav1.Value{Kind: &osmiav1.Value_Float64Value{Float64Value: 1.5}}, "1.5", "1.5"},
		{&osmiav1.Value{Kind: &osmiav1.Value_Float64Value{Float64Value: math.Inf(-1)}}, "-Inf", `"-Inf"`},
		{&osmiav1.Value{Kind: &osmiav1.Value_Float64Value{Float64Value: math.NaN()}}, "NaN", `"NaN"`},
		{&osmiav1.Value{Kind: &osmiav1.Value_DecimalValue{DecimalValue: "12345678901234567890.01"}}, "12345678901234567890.01", `"12345678901234567890.01"`},
		{&osmiav1.Value{Kind: &osmiav1.Value_StringValue{StringValue: "a\"b\n"}}, "a\"b\n", `"a\"b\n"`},
		{&osmiav1.Value{Kind: &osmiav1.Value_BytesValue{BytesValue: []byte{0xde, 0xad}}}, "x'dead'", `"3q0="`},
		{&osmiav1.Value{Kind: &osmiav1.Value_UuidValue{UuidValue: "0190f3c4-0000-7000-8000-000000000001"}}, "0190f3c4-0000-7000-8000-000000000001", `"0190f3c4-0000-7000-8000-000000000001"`},
		{&osmiav1.Value{Kind: &osmiav1.Value_TimestampValue{TimestampValue: timestamppb.New(ts)}}, "2026-12-03T01:02:03.4Z", `"2026-12-03T01:02:03.4Z"`},
		{&osmiav1.Value{Kind: &osmiav1.Value_DateValue{DateValue: &date.Date{Year: 2026, Month: 2, Day: 9}}}, "2026-02-09", `"2026-02-09"`},
		{&osmiav1.Value{Kind: &osmiav1.Value_IntervalValue{IntervalValue: durationpb.New(90 * time.Minute)}}, "1h30m0s", `"1h30m0s"`},
		{&osmiav1.Value{Kind: &osmiav1.Value_JsonValue{JsonValue: `{"a": [1, 2]}`}}, `{"a": [1, 2]}`, `{"a":[1,2]}`},
		{&osmiav1.Value{Kind: &osmiav1.Value_JsonValue{JsonValue: `{bad`}}, `{bad`, `"{bad"`},
		{&osmiav1.Value{Kind: &osmiav1.Value_ArrayValue{ArrayValue: &osmiav1.ArrayValue{Values: []*osmiav1.Value{
			{Kind: &osmiav1.Value_Int64Value{Int64Value: 1}},
			{Kind: &osmiav1.Value_Null{}},
		}}}}, "[1, NULL]", "[1,null]"},
	}
	for _, tt := range tests {
		if got := text(tt.v); got != tt.text {
			t.Errorf("text(%v) = %q, want %q", tt.v, got, tt.text)
		}
		var b bytes.Buffer
		writeJSONValue(&b, tt.v)
		if got := b.String(); got != tt.json {
			t.Errorf("the JSON of %v is %s, want %s", tt.v, got, tt.json)
		}
	}
}

func TestTableKeepsEachRowOnOneLine(t *testing.T) {
	var b strings.Builder
	w := newResultWriter(formatTable, &b)
	cols := []*osmiav1.Column{{Name: "id"}, {Name: "note"}}
	if err := w.columns(cols); err != nil {
		t.Fatal(err)
	}
	if err := w.row([]*osmiav1.Value{{Kind: &osmiav1.Value_Int64Value{Int64Value: 10}}, {Kind: &osmiav1.Value_StringValue{StringValue: "a\nb\tc"}}}); err != nil {
		t.Fatal(err)
	}
	if err := w.end(); err != nil {
		t.Fatal(err)
	}
	want := "id | note\n---+--------\n10 | a\\nb\\tc\n(1 row)\n"
	if b.String() != want {
		t.Errorf("the table is\n%s\nwant\n%s", b.String(), want)
	}
}
