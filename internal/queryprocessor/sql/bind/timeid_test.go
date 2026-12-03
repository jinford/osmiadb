package bind

import (
	"testing"
	"time"

	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
)

// NOW() is the transaction time of the Env, in UTC and to the microsecond.
// A transaction time outside the range of TIMESTAMP fails with
// VALUE_OUT_OF_RANGE.
func TestNowIsTheTransactionTimeOfTheEnv(t *testing.T) {
	var n int
	cat := oneTable{t: items(t), reads: &n}
	s, err := bindIn(t, "SELECT NOW() AS a", cat, cat)
	if err != nil {
		t.Fatal(err)
	}
	x := s.(*Select).Items[0]
	for _, c := range []struct {
		now  time.Time
		want outcome
	}{
		{time.Date(2026, time.March, 4, 5, 6, 7, 123456000, time.FixedZone("", 9*3600)), outcome{typ: "TIMESTAMP", value: "2026-03-03T20:06:07.123456Z"}},
		{time.Date(9999, time.December, 31, 23, 59, 59, 999999000, time.UTC), outcome{typ: "TIMESTAMP", value: "9999-12-31T23:59:59.999999Z"}},
		{time.Date(10000, time.January, 1, 0, 0, 0, 0, time.UTC), outcome{typ: "TIMESTAMP", reason: reasons.ValueOutOfRange}},
	} {
		got := outcome{typ: x.typ.String()}
		v, err := x.Eval(nil, &Env{Now: c.now, Work: unlimited{}})
		if err != nil {
			got.reason = reasonOf(err)
		} else {
			got.value = textOf(t, v, x.typ)
		}
		if got != c.want {
			t.Errorf("NOW() at the transaction time %s = %+v, want %+v", c.now, got, c.want)
		}
	}
}
