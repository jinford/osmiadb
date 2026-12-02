package main

import "testing"

func TestTheCellOfAFixedValueShowsItsAmountAndUnit(t *testing.T) {
	cases := []struct {
		v    fixedValue
		want string
	}{
		{fixedValue{amount: 7, unit: "UNIT_BYTES"}, "7 bytes"},
		{fixedValue{amount: 4, unit: "UNIT_KIB"}, "4 KiB"},
		{fixedValue{amount: 16, unit: "UNIT_MIB"}, "16 MiB"},
		{fixedValue{amount: 2, unit: "UNIT_GIB"}, "2 GiB"},
		{fixedValue{amount: 100000, unit: "UNIT_COUNT"}, "100,000"},
		{fixedValue{amount: 1024, unit: "UNIT_COUNT"}, "1,024"},
		{fixedValue{amount: 999, unit: "UNIT_COUNT"}, "999"},
		{fixedValue{amount: 1234567, unit: "UNIT_COUNT"}, "1,234,567"},
		{fixedValue{amount: 10, unit: "UNIT_BITS_PER_KEY"}, "10 bits per key"},
		{fixedValue{amount: 1, unit: "UNIT_HOURS"}, "1 hour"},
		{fixedValue{amount: 12, unit: "UNIT_HOURS"}, "12 hours"},
		{fixedValue{amount: 32, unit: "UNIT_MIB_PER_SECOND"}, "32 MiB/s"},
		{fixedValue{amount: 1, unit: "UNIT_SECONDS"}, "1 second"},
		{fixedValue{amount: 30, unit: "UNIT_SECONDS"}, "30 seconds"},
		{fixedValue{amount: 256, unit: "UNIT_MIB", divisor: 4}, "1/4 of the memory limit, or 256 MiB when there is no memory limit"},
	}
	for _, c := range cases {
		if got := c.v.cell(); got != c.want {
			t.Errorf("the cell of %d of %s with the divisor %d is %q, want %q", c.v.amount, c.v.unit, c.v.divisor, got, c.want)
		}
	}
}

func TestTheGoExpressionOfAFixedValueIsInTheBaseUnit(t *testing.T) {
	cases := []struct {
		v    fixedValue
		want string
	}{
		{fixedValue{amount: 7, unit: "UNIT_BYTES"}, "7"},
		{fixedValue{amount: 16, unit: "UNIT_MIB"}, "16 << 20"},
		{fixedValue{amount: 12, unit: "UNIT_HOURS"}, "12 * time.Hour"},
		{fixedValue{amount: 32, unit: "UNIT_MIB_PER_SECOND"}, "32 << 20"},
		{fixedValue{amount: 30, unit: "UNIT_SECONDS"}, "30 * time.Second"},
	}
	for _, c := range cases {
		if got := c.v.goExpr(); got != c.want {
			t.Errorf("the Go expression of %d of %s is %q, want %q", c.v.amount, c.v.unit, got, c.want)
		}
	}
}
