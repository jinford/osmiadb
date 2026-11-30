package txn

import (
	"errors"
	"strconv"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
)

// AtStep returns err, the error of the statement at index step of its batch,
// with the number of the statement in the metadata. AtStep returns err as
// it is when err is not an error of the list itself: a defect, or an error
// that wraps another one, whose chain the caller can still need.
func AtStep(step int, err error) error {
	e, ok := errors.AsType[*dberr.Error](err)
	if !ok || error(e) != err || e.Reason() == reasons.Internal {
		return err
	}
	//msgcheck:allow the value is the decimal digits of the position of the statement in its batch
	return e.With(dberr.Field(reasons.MetadataStepIndex, strconv.Itoa(step)))
}
