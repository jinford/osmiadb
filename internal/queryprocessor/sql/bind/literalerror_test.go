package bind

import (
	"maps"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/dberr/dberrtest"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
)

// The error of the value of a literal puts the literal and its offset in
// front of the message, and keeps the reason and the metadata of the error.
func TestTheErrorOfALiteralKeepsTheMetadata(t *testing.T) {
	inner := dberr.New(reasons.SizeLimitExceeded, "the value is too large", dberr.Field(reasons.MetadataLimit, "computed_value"))
	for _, c := range []struct {
		err    error
		prefix string
	}{
		{literalError(inner, 5), "the literal at the offset 5: "},
		{inLiteral(inner, "CAST", 5), "the CAST at the offset 5: "},
	} {
		if reasonOf(c.err) != reasons.SizeLimitExceeded || !strings.HasPrefix(c.err.Error(), c.prefix) {
			t.Errorf("the error = %q, want SIZE_LIMIT_EXCEEDED that begins with %q", c.err, c.prefix)
		}
		if got := dberrtest.Metadata(t, c.err); !maps.Equal(got, map[string]string{"limit": "computed_value"}) {
			t.Errorf("the error %q has the metadata %v, want limit=computed_value", c.err, got)
		}
	}
}
