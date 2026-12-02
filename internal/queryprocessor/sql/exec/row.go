package exec

import (
	"fmt"
	"slices"
	"strconv"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
	"github.com/osmiadb/osmia/internal/testport"
)

// rowMaxBytes is the limit of the size of a row, counted in the bytes of the
// encoded value of the row. A statement that writes a larger row fails with
// SIZE_LIMIT_EXCEEDED.
const rowMaxBytes = 32 << 20

// defectNullInNotNull is the defect of the test-only build that makes a
// statement write a row with NULL in a column that does not allow NULL,
// instead of failing with NOT_NULL_VIOLATION.
const defectNullInNotNull = "null_in_not_null_column"

// keyMaxBytes is the limit of the size of the primary key of a row, counted
// in the bytes of the encoded key of the row: the tag of its kind, the ID of
// the table, and the values of the primary key. A statement that writes a
// row with a larger key fails with INVALID_VALUE.
const keyMaxBytes = 4 << 10

// encodeRow returns the key and the value of the row row of the table t,
// whose name with its namespace is name. It returns NOT_NULL_VIOLATION when
// the row has NULL in a column that does not allow NULL, INVALID_VALUE when
// the key of the row is larger than keyMaxBytes, and SIZE_LIMIT_EXCEEDED
// when the value of the row is larger than rowMaxBytes.
func encodeRow(t *catalog.Table, name string, row []types.Value) (key, value []byte, err error) {
	if testport.Enabled && testport.Defect(defectNullInNotNull) {
		t = nullable(t)
	}
	for j, c := range t.Columns {
		if row[j].IsNull() && !c.Type.Nullable {
			//msgcheck:allow the message and the metadata hold the names of a table and a column, which the rule allows
			return nil, nil, dberr.New(reasons.NotNullViolation, fmt.Sprintf("the column %s of the table %s does not allow NULL", c.Name, name),
				//msgcheck:allow the name of a table is allowed in an error
				dberr.Field(reasons.MetadataTable, name),
				//msgcheck:allow the name of a column is allowed in an error
				dberr.Field(reasons.MetadataColumn, c.Name))
		}
	}
	key, value, err = t.EncodeRow(row)
	if err != nil {
		return nil, nil, err
	}
	if len(key) > keyMaxBytes {
		//msgcheck:allow the message holds the names of a table and a constraint and sizes, which the rule allows
		return nil, nil, dberr.New(reasons.InvalidValue, fmt.Sprintf("the primary key %s of a row of the table %s has %d bytes, more than the limit of %d bytes of a key", t.PrimaryKey.Name, name, len(key), keyMaxBytes))
	}
	if len(value) > rowMaxBytes {
		//msgcheck:allow the message holds the name of a table and sizes, which the rule allows
		return nil, nil, dberr.New(reasons.SizeLimitExceeded, fmt.Sprintf("a row of the table %s has %d bytes, more than the limit of %d bytes of a row", name, len(value), rowMaxBytes),
			dberr.Field(reasons.MetadataLimit, "row"))
	}
	return key, value, nil
}

// nullable returns a copy of t whose columns all allow NULL.
func nullable(t *catalog.Table) *catalog.Table {
	c := *t
	c.Columns = slices.Clone(t.Columns)
	for i := range c.Columns {
		c.Columns[i].Type.Nullable = true
	}
	return &c
}

// duplicateKey returns the UNIQUE_VIOLATION error of a row of the table t,
// whose name with its namespace is name, whose primary key another row has.
// which says which row it is, such as "the row 2 of VALUES".
func duplicateKey(t *catalog.Table, name, which string) error {
	//msgcheck:allow the message and the metadata hold the names of a table and a constraint, which the rule allows; which is built from constants and numbers
	return dberr.New(reasons.UniqueViolation, fmt.Sprintf("%s has the primary key of another row of the table %s; the constraint %s keeps the primary key unique", which, name, t.PrimaryKey.Name),
		//msgcheck:allow the name of a table is allowed in an error
		dberr.Field(reasons.MetadataTable, name),
		//msgcheck:allow the name of a constraint is allowed in an error
		dberr.Field(reasons.MetadataConstraint, t.PrimaryKey.Name))
}

// rowNumber returns the words that name the row i of a statement, counted
// from 0, such as "the row 3 of VALUES".
func rowNumber(i int, of string) string {
	return "the row " + strconv.Itoa(i+1) + " of " + of
}
