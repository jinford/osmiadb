package cli

import (
	"bytes"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"math"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	osmiav1 "github.com/osmiadb/osmia/api/go/osmia/v1"
)

// resultWriter writes the results of the statements to the standard output,
// in one of the output formats.
type resultWriter interface {
	// columns starts a result with rows.
	columns(cols []*osmiav1.Column) error
	// row writes one row of the result that columns started.
	row(values []*osmiav1.Value) error
	// end ends the result that columns started.
	end() error
	// count writes the count of a statement that returns no rows.
	count(n uint64) error
	// done writes that a statement of the CLI, such as COMMIT, ran.
	done(word string) error
}

func newResultWriter(format string, w io.Writer) resultWriter {
	if format == formatJSON {
		return &jsonWriter{w: w}
	}
	return &tableWriter{w: w}
}

// jsonWriter writes JSON Lines: one JSON object for each row, with a member
// for each column, in the order of the columns. A statement that returns no
// rows writes one object with the member "count". It writes nothing for a
// statement of the CLI.
type jsonWriter struct {
	w    io.Writer
	cols []*osmiav1.Column
}

func (j *jsonWriter) columns(cols []*osmiav1.Column) error {
	j.cols = cols
	return nil
}

func (j *jsonWriter) row(values []*osmiav1.Value) error {
	var b bytes.Buffer
	b.WriteByte('{')
	for i, c := range j.cols {
		if i > 0 {
			b.WriteByte(',')
		}
		writeJSONString(&b, c.GetName())
		b.WriteByte(':')
		var v *osmiav1.Value
		if i < len(values) {
			v = values[i]
		}
		writeJSONValue(&b, v)
	}
	b.WriteString("}\n")
	_, err := j.w.Write(b.Bytes())
	return err
}

func (j *jsonWriter) end() error { return nil }

func (j *jsonWriter) count(n uint64) error {
	_, err := fmt.Fprintf(j.w, "{\"count\":%d}\n", n)
	return err
}

func (j *jsonWriter) done(string) error { return nil }

// writeJSONString writes s as a JSON string.
func writeJSONString(b *bytes.Buffer, s string) {
	out, _ := json.Marshal(s) // a string always encodes
	b.Write(out)
}

// writeJSONValue writes a value as JSON. A number of a type that JSON
// numbers cannot hold without a loss, such as DECIMAL, is a string.
func writeJSONValue(b *bytes.Buffer, v *osmiav1.Value) {
	switch k := v.GetKind().(type) {
	case nil, *osmiav1.Value_Null:
		b.WriteString("null")
	case *osmiav1.Value_BoolValue:
		b.WriteString(strconv.FormatBool(k.BoolValue))
	case *osmiav1.Value_Int64Value:
		b.WriteString(strconv.FormatInt(k.Int64Value, 10))
	case *osmiav1.Value_Uint64Value:
		b.WriteString(strconv.FormatUint(k.Uint64Value, 10))
	case *osmiav1.Value_Float64Value:
		if math.IsNaN(k.Float64Value) || math.IsInf(k.Float64Value, 0) {
			writeJSONString(b, formatFloat(k.Float64Value))
			return
		}
		b.WriteString(formatFloat(k.Float64Value))
	case *osmiav1.Value_BytesValue:
		writeJSONString(b, base64.StdEncoding.EncodeToString(k.BytesValue))
	case *osmiav1.Value_JsonValue:
		if json.Valid([]byte(k.JsonValue)) {
			var c bytes.Buffer
			if json.Compact(&c, []byte(k.JsonValue)) == nil {
				b.Write(c.Bytes())
				return
			}
		}
		writeJSONString(b, k.JsonValue)
	case *osmiav1.Value_ArrayValue:
		b.WriteByte('[')
		for i, e := range k.ArrayValue.GetValues() {
			if i > 0 {
				b.WriteByte(',')
			}
			writeJSONValue(b, e)
		}
		b.WriteByte(']')
	default:
		writeJSONString(b, text(v))
	}
}

// text returns a value as text for a person.
func text(v *osmiav1.Value) string {
	switch k := v.GetKind().(type) {
	case nil, *osmiav1.Value_Null:
		return "NULL"
	case *osmiav1.Value_BoolValue:
		return strconv.FormatBool(k.BoolValue)
	case *osmiav1.Value_Int64Value:
		return strconv.FormatInt(k.Int64Value, 10)
	case *osmiav1.Value_Uint64Value:
		return strconv.FormatUint(k.Uint64Value, 10)
	case *osmiav1.Value_Float64Value:
		return formatFloat(k.Float64Value)
	case *osmiav1.Value_DecimalValue:
		return k.DecimalValue
	case *osmiav1.Value_StringValue:
		return k.StringValue
	case *osmiav1.Value_BytesValue:
		return "x'" + hex.EncodeToString(k.BytesValue) + "'"
	case *osmiav1.Value_UuidValue:
		return k.UuidValue
	case *osmiav1.Value_TimestampValue:
		return k.TimestampValue.AsTime().UTC().Format(time.RFC3339Nano)
	case *osmiav1.Value_DateValue:
		d := k.DateValue
		return fmt.Sprintf("%04d-%02d-%02d", d.GetYear(), d.GetMonth(), d.GetDay())
	case *osmiav1.Value_IntervalValue:
		return k.IntervalValue.AsDuration().String()
	case *osmiav1.Value_JsonValue:
		return k.JsonValue
	case *osmiav1.Value_ArrayValue:
		parts := make([]string, len(k.ArrayValue.GetValues()))
		for i, e := range k.ArrayValue.GetValues() {
			parts[i] = text(e)
		}
		return "[" + strings.Join(parts, ", ") + "]"
	}
	return ""
}

func formatFloat(f float64) string { return strconv.FormatFloat(f, 'g', -1, 64) }

// tableWriter writes a table for a person. It holds the rows of a result
// until the end, to know the width of each column.
type tableWriter struct {
	w    io.Writer
	cols []string
	rows [][]string
}

func (t *tableWriter) columns(cols []*osmiav1.Column) error {
	t.cols = make([]string, len(cols))
	for i, c := range cols {
		t.cols[i] = c.GetName()
	}
	t.rows = nil
	return nil
}

func (t *tableWriter) row(values []*osmiav1.Value) error {
	cells := make([]string, len(t.cols))
	for i := range cells {
		var v *osmiav1.Value
		if i < len(values) {
			v = values[i]
		}
		cells[i] = oneLine(text(v))
	}
	t.rows = append(t.rows, cells)
	return nil
}

// oneLine replaces the line breaks and tabs of a cell, so that the cell does
// not break the table.
func oneLine(s string) string {
	return strings.NewReplacer("\r", `\r`, "\n", `\n`, "\t", `\t`).Replace(s)
}

func (t *tableWriter) end() error {
	widths := make([]int, len(t.cols))
	for i, c := range t.cols {
		widths[i] = utf8.RuneCountInString(c)
	}
	for _, r := range t.rows {
		for i, c := range r {
			widths[i] = max(widths[i], utf8.RuneCountInString(c))
		}
	}
	var b strings.Builder
	line := func(cells []string) {
		for i, c := range cells {
			if i > 0 {
				b.WriteString(" | ")
			}
			b.WriteString(c)
			if i < len(cells)-1 {
				b.WriteString(strings.Repeat(" ", widths[i]-utf8.RuneCountInString(c)))
			}
		}
		b.WriteByte('\n')
	}
	line(t.cols)
	for i, w := range widths {
		if i > 0 {
			b.WriteString("-+-")
		}
		b.WriteString(strings.Repeat("-", w))
	}
	b.WriteByte('\n')
	for _, r := range t.rows {
		line(r)
	}
	unit := "rows"
	if len(t.rows) == 1 {
		unit = "row"
	}
	fmt.Fprintf(&b, "(%d %s)\n", len(t.rows), unit)
	t.rows = nil
	_, err := io.WriteString(t.w, b.String())
	return err
}

func (t *tableWriter) count(n uint64) error {
	_, err := fmt.Fprintf(t.w, "count %d\n", n)
	return err
}

func (t *tableWriter) done(word string) error {
	_, err := fmt.Fprintln(t.w, word)
	return err
}
