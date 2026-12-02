package main

import (
	"bytes"
	"fmt"
	"io/fs"
	"math"
	"path"
	"regexp"
	"strconv"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// fixedUnit is a unit of the amount of a fixed value of the storage engine.
type fixedUnit struct {
	scale  int64  // the number of base units in one unit
	goType string // the Go type of the constant
	goUnit string // the Go expression of one unit, or "" for scale
	cell   string // the format of the cell of the table, with %s for the amount
	plural string // the format of the cell for an amount other than 1, or "" for cell
}

// fixedUnits maps the name of each value of the enum Unit to its unit. A
// size is in bytes, a speed is in bytes for each second, and a time is a
// time.Duration.
var fixedUnits = map[string]fixedUnit{
	"UNIT_BYTES":          {scale: 1, goType: "int64", cell: "%s bytes"},
	"UNIT_KIB":            {scale: 1 << 10, goType: "int64", goUnit: "<< 10", cell: "%s KiB"},
	"UNIT_MIB":            {scale: 1 << 20, goType: "int64", goUnit: "<< 20", cell: "%s MiB"},
	"UNIT_GIB":            {scale: 1 << 30, goType: "int64", goUnit: "<< 30", cell: "%s GiB"},
	"UNIT_COUNT":          {scale: 1, goType: "int64", cell: "%s"},
	"UNIT_BITS_PER_KEY":   {scale: 1, goType: "int64", cell: "%s bits per key", plural: ""},
	"UNIT_HOURS":          {scale: 3600e9, goType: "time.Duration", goUnit: "* time.Hour", cell: "%s hour", plural: "%s hours"},
	"UNIT_MIB_PER_SECOND": {scale: 1 << 20, goType: "int64", goUnit: "<< 20", cell: "%s MiB/s"},
	"UNIT_SECONDS":        {scale: 1e9, goType: "time.Duration", goUnit: "* time.Second", cell: "%s second", plural: "%s seconds"},
}

// byteUnits are the units of a size, which a share of the memory limit can
// have.
var byteUnits = map[string]bool{"UNIT_BYTES": true, "UNIT_KIB": true, "UNIT_MIB": true, "UNIT_GIB": true}

// fixedNameRE matches the name of a fixed value.
var fixedNameRE = regexp.MustCompile(`^[a-z][a-z0-9]*(_[a-z0-9]+)*$`)

// fixedValue is one item of the list of the fixed values of the storage
// engine.
type fixedValue struct {
	name        string
	description string
	amount      uint64
	unit        string // the name of the value of the enum Unit
	divisor     uint32 // the divisor of the memory limit, or 0
}

// fixedValueList is the list of the fixed values of the storage engine.
type fixedValueList struct {
	path   string
	values []fixedValue
}

// readStorageFixed reads the list of the fixed values of the storage engine.
func readStorageFixed(root fs.FS, p string, files *protoregistry.Files) (source, error) {
	data, md, err := readSource(root, p, files)
	if err != nil {
		return nil, err
	}
	listFields, err := checkFields(md, fieldSpec{"repeated StorageFixedValue values", "values", protoreflect.MessageKind, true}, retiredSpec)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	vf, err := checkFields(listFields[0].Message(),
		fieldSpec{"string name", "name", protoreflect.StringKind, false},
		fieldSpec{"string description", "description", protoreflect.StringKind, false},
		fieldSpec{"uint64 amount", "amount", protoreflect.Uint64Kind, false},
		fieldSpec{"Unit unit", "unit", protoreflect.EnumKind, false},
		fieldSpec{"uint32 memory_limit_divisor", "memory_limit_divisor", protoreflect.Uint32Kind, false},
	)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	for name := range fixedUnits {
		if vf[3].Enum().Values().ByName(protoreflect.Name(name)) == nil {
			return nil, fmt.Errorf("%s: the enum %s has no value %s", p, vf[3].Enum().FullName(), name)
		}
	}
	msg, err := unmarshal(p, md, data)
	if err != nil {
		return nil, err
	}
	l := &fixedValueList{path: p}
	var names []string
	values := msg.Get(listFields[0]).List()
	for i := range values.Len() {
		m := values.Get(i).Message()
		v := fixedValue{
			name:        m.Get(vf[0]).String(),
			description: m.Get(vf[1]).String(),
			amount:      m.Get(vf[2]).Uint(),
			unit:        enumName(vf[3], m),
			divisor:     uint32(m.Get(vf[4]).Uint()),
		}
		if err := v.check(p, i); err != nil {
			return nil, err
		}
		names = append(names, v.name)
		l.values = append(l.values, v)
	}
	idents := map[string]string{}
	for _, v := range l.values {
		if v.divisor != 0 {
			for _, id := range []string{goName(v.name) + "WithoutMemoryLimit", goName(v.name) + "MemoryLimitDivisor"} {
				idents[id] = fmt.Sprintf("the item %q", v.name)
			}
		}
	}
	if err := checkItemNames(p, names, idents); err != nil {
		return nil, err
	}
	return l, nil
}

// check checks the item i of the list at p.
func (v fixedValue) check(p string, i int) error {
	u, ok := fixedUnits[v.unit]
	switch {
	case !fixedNameRE.MatchString(v.name):
		return fmt.Errorf("%s: item %d: the name %q must be lowercase words joined by \"_\"", p, i+1, v.name)
	case v.description == "":
		return fmt.Errorf("%s: item %d: the value %s has no description", p, i+1, v.name)
	case !ok:
		return fmt.Errorf("%s: item %d: the value %s has no unit; set the field unit", p, i+1, v.name)
	case v.amount == 0:
		return fmt.Errorf("%s: item %d: the value %s has the amount 0; a fixed value is larger than 0", p, i+1, v.name)
	case v.amount > uint64(math.MaxInt64/u.scale):
		return fmt.Errorf("%s: item %d: the value %s is %d of %s, which is more than a Go int64 holds", p, i+1, v.name, v.amount, v.unit)
	case v.divisor == 1:
		return fmt.Errorf("%s: item %d: the value %s divides the memory limit by 1; a share of the memory limit divides it by 2 or more", p, i+1, v.name)
	case v.divisor != 0 && !byteUnits[v.unit]:
		return fmt.Errorf("%s: item %d: the value %s is a share of the memory limit, but its unit %s is not a unit of bytes", p, i+1, v.name, v.unit)
	}
	return checkText(p, i, "description", v.description)
}

// cell returns the cell of the table for the amount of the value.
func (v fixedValue) cell() string {
	u := fixedUnits[v.unit]
	format := u.cell
	if u.plural != "" && v.amount != 1 {
		format = u.plural
	}
	amount := fmt.Sprintf(format, thousands(v.amount))
	if v.divisor == 0 {
		return amount
	}
	return fmt.Sprintf("1/%d of the memory limit, or %s when there is no memory limit", v.divisor, amount)
}

// thousands returns n in decimal, with "," between each group of three
// digits.
func thousands(n uint64) string {
	s := strconv.FormatUint(n, 10)
	var b strings.Builder
	for i, c := range s {
		if i > 0 && (len(s)-i)%3 == 0 {
			b.WriteByte(',')
		}
		b.WriteRune(c)
	}
	return b.String()
}

func (l *fixedValueList) rows(table string, body []string) ([]string, error) {
	if table != "" {
		return nil, fmt.Errorf("the source %s#%s names a table, but the list %s has one table; remove \"#%s\"", l.path, table, l.path, table)
	}
	cells := make([][]string, len(l.values))
	for i, v := range l.values {
		cells[i] = []string{codeSpan(v.name), v.description, v.cell()}
	}
	return tableRows(l.path, 3, body, cells)
}

// goExpr returns the Go expression of the amount of the value.
func (v fixedValue) goExpr() string {
	u := fixedUnits[v.unit]
	if u.goUnit == "" {
		return strconv.FormatUint(v.amount, 10)
	}
	return strconv.FormatUint(v.amount, 10) + " " + u.goUnit
}

// goFiles returns the Go package of the list: one typed constant for each
// value, and two for a share of the memory limit.
func (l *fixedValueList) goFiles() (outputs, error) {
	pkg := strings.TrimSuffix(path.Base(l.path), ".txtpb")
	var b bytes.Buffer
	fmt.Fprintf(&b, "// Code generated by tools/defgen from %s. DO NOT EDIT.\n\n", l.path)
	fmt.Fprintf(&b, "// Package %s holds the fixed values of the storage engine. A size is in\n// bytes, and a speed is in bytes for each second.\npackage %s\n\n", pkg, pkg)
	for _, v := range l.values {
		if fixedUnits[v.unit].goType == "time.Duration" {
			b.WriteString("import \"time\"\n\n")
			break
		}
	}
	b.WriteString("// The fixed values, in the order of the list.\nconst (\n")
	for _, v := range l.values {
		u := fixedUnits[v.unit]
		id := goName(v.name)
		if v.divisor == 0 {
			fmt.Fprintf(&b, "\t// %s is the value %s, %s. %s.\n\t%s %s = %s\n", id, v.name, v.cell(), v.description, id, u.goType, v.goExpr())
			continue
		}
		fmt.Fprintf(&b, "\t// %sMemoryLimitDivisor is the number by which the value %s divides the memory limit. %s.\n\t%sMemoryLimitDivisor int64 = %d\n", id, v.name, v.description, id, v.divisor)
		fmt.Fprintf(&b, "\t// %sWithoutMemoryLimit is %s when there is no memory limit: %s.\n\t%sWithoutMemoryLimit %s = %s\n", id, v.name, fmt.Sprintf(u.cell, thousands(v.amount)), id, u.goType, v.goExpr())
	}
	b.WriteString(")\n")
	src, err := formatGo(l.path, b.Bytes())
	if err != nil {
		return nil, err
	}
	return outputs{path.Join(listGoDir, pkg, "zz_generated.go"): src}, nil
}
