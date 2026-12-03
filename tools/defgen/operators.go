package main

import (
	"bytes"
	"fmt"
	"io/fs"
	"path"
	"slices"
	"strconv"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// The tables of the list of the operators. A source names one of them after
// "#". The table of the operators shows the groups of operators that have no
// table of their own; groupTables names the groups that have one.
const (
	operatorsTable  = "operators"
	precedenceTable = "precedence"
)

// groupTables maps the name of a group of operators, without the prefix of
// the enum, to the table that shows its operators, or to "" when only the
// table of the precedence shows them. Every other group is a row of the table
// of the operators.
var groupTables = map[string]string{"string": "string", "json": "json", "access": ""}

// The fixities of the operators, as the values of the enum Fixity give them
// without the prefix.
const (
	fixityPrefix = "prefix"
	fixityInfix  = "infix"
)

// operatorIdents are the identifiers that the Go code of the list of the
// operators declares for itself, other than the constants of its enums. No
// operator and no level can give one of them.
var operatorIdents = []string{"Fixity", "Associativity", "Operator", "Level", "All", "Levels"}

// operatorList is the list of the operators that defgen has read and
// checked.
type operatorList struct {
	path      string
	types     *sqlTypeList
	fixities  []*enumText
	groups    []*enumText
	assocs    []*enumText
	operators []*operatorDef
	levels    []*levelDef
}

// operatorDef is one operator.
type operatorDef struct {
	name, ident string
	syntax      []string
	fixity      *enumText
	level       *levelDef
	group       *enumText
	operands    []argRef
	result      *resultRef
	description string
	usage       string
}

// levelDef is one level of precedence.
type levelDef struct {
	name, ident string
	assoc       *enumText
	operators   []*operatorDef
}

// readOperators reads and checks the list of the operators in the .txtpb file
// at p of root. The operands name the types of the list of the types, so it
// reads that list too.
func readOperators(root fs.FS, p string, files *protoregistry.Files) (source, error) {
	types, err := readSQLTypes(root, sqlTypesPath, files)
	if err != nil {
		return nil, err
	}
	data, md, err := readSource(root, p, files)
	if err != nil {
		return nil, err
	}
	lf, err := checkFields(md,
		fieldSpec{"repeated Operator operators", "operators", protoreflect.MessageKind, true},
		fieldSpec{"repeated Level levels", "levels", protoreflect.MessageKind, true},
		retiredSpec,
	)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	of, err := checkFields(lf[0].Message(),
		fieldSpec{"string name", "name", protoreflect.StringKind, false},
		fieldSpec{"repeated string syntax", "syntax", protoreflect.StringKind, true},
		fieldSpec{"Fixity fixity", "fixity", protoreflect.EnumKind, false},
		fieldSpec{"string level", "level", protoreflect.StringKind, false},
		fieldSpec{"OperatorGroup group", "group", protoreflect.EnumKind, false},
		fieldSpec{"repeated ArgType operands", "operands", protoreflect.MessageKind, true},
		fieldSpec{"ResultType result", "result", protoreflect.MessageKind, false},
		fieldSpec{"string description", "description", protoreflect.StringKind, false},
		fieldSpec{"string usage", "usage", protoreflect.StringKind, false},
	)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	vf, err := checkFields(lf[1].Message(),
		fieldSpec{"string name", "name", protoreflect.StringKind, false},
		fieldSpec{"Associativity associativity", "associativity", protoreflect.EnumKind, false},
	)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	if err := checkPatternMessage(of[5], types.patterns.arg); err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	if err := checkPatternMessage(of[6], types.patterns.result); err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	l := &operatorList{path: p, types: types}
	for _, e := range []struct {
		out *[]*enumText
		ed  protoreflect.EnumDescriptor
	}{{&l.fixities, of[2].Enum()}, {&l.groups, of[4].Enum()}, {&l.assocs, vf[1].Enum()}} {
		if *e.out, err = readEnumTexts(e.ed); err != nil {
			return nil, fmt.Errorf("%s: %w", p, err)
		}
	}
	msg, err := unmarshal(p, md, data)
	if err != nil {
		return nil, err
	}
	levels := msg.Get(lf[1]).List()
	for i := range levels.Len() {
		m := levels.Get(i).Message()
		v := &levelDef{name: m.Get(vf[0]).String(), assoc: byNumber(l.assocs, m.Get(vf[1]).Enum())}
		switch {
		case !functionNameRE.MatchString(v.name):
			return nil, fmt.Errorf("%s: level %d: the name %q must be lower case letters and digits, with one \"_\" between the words", p, i+1, v.name)
		case l.level(v.name) != nil:
			return nil, fmt.Errorf("%s: level %d: the name %q is not unique", p, i+1, v.name)
		case v.assoc == nil:
			return nil, fmt.Errorf("%s: level %d: %s has no associativity; set the field associativity", p, i+1, v.name)
		}
		v.ident = "Level" + goName(v.name)
		l.levels = append(l.levels, v)
	}
	ops := msg.Get(lf[0]).List()
	for i := range ops.Len() {
		o, err := l.readOperator(ops.Get(i).Message(), of)
		if err != nil {
			return nil, fmt.Errorf("%s: operator %d: %w", p, i+1, err)
		}
		l.operators = append(l.operators, o)
		o.level.operators = append(o.level.operators, o)
	}
	if err := l.checkGroups(); err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	return l, nil
}

// level returns the level with the name, or nil.
func (l *operatorList) level(name string) *levelDef {
	for _, v := range l.levels {
		if v.name == name {
			return v
		}
	}
	return nil
}

// readOperator reads and checks one operator.
func (l *operatorList) readOperator(m protoreflect.Message, f []protoreflect.FieldDescriptor) (*operatorDef, error) {
	o := &operatorDef{
		name:        m.Get(f[0]).String(),
		syntax:      stringValues(m.Get(f[1]).List()),
		fixity:      byNumber(l.fixities, m.Get(f[2]).Enum()),
		level:       l.level(m.Get(f[3]).String()),
		group:       byNumber(l.groups, m.Get(f[4]).Enum()),
		description: m.Get(f[7]).String(),
		usage:       m.Get(f[8]).String(),
	}
	if !functionNameRE.MatchString(o.name) {
		return nil, fmt.Errorf("the name %q must be lower case letters and digits, with one \"_\" between the words", o.name)
	}
	o.ident = goName(o.name)
	if slices.ContainsFunc(l.operators, func(x *operatorDef) bool { return x.name == o.name }) {
		return nil, fmt.Errorf("the name %q is not unique", o.name)
	}
	switch {
	case len(o.syntax) == 0:
		return nil, fmt.Errorf("%s has no syntax; give how SQL writes it", o.name)
	case o.fixity == nil:
		return nil, fmt.Errorf("%s has no fixity; set the field fixity", o.name)
	case o.level == nil:
		return nil, fmt.Errorf("the level %q of %s is not a level of the list", m.Get(f[3]).String(), o.name)
	case o.group == nil:
		return nil, fmt.Errorf("%s has no group; set the field group, the row of the documents that shows it", o.name)
	}
	for i, s := range o.syntax {
		if s == "" || strings.Contains(s, "`") || slices.Contains(o.syntax[:i], s) {
			return nil, fmt.Errorf("the syntax %q of %s must not be empty, must have no \"`\", and must be unique", s, o.name)
		}
	}
	if strings.Contains(o.usage, "`") {
		return nil, fmt.Errorf("the usage %q of %s has \"`\", but the table shows it in a code span", o.usage, o.name)
	}
	if err := checkTexts(o.name, append([]string{o.description, o.usage}, o.syntax...)...); err != nil {
		return nil, err
	}
	operands := m.Get(f[5]).List()
	for i := range operands.Len() {
		a, err := l.types.readArg(operands.Get(i).Message())
		if err != nil {
			return nil, fmt.Errorf("%s: operand type %d: %w", o.name, i+1, err)
		}
		o.operands = append(o.operands, a)
	}
	if m.Has(f[6]) {
		r, err := l.types.readResult(m.Get(f[6]).Message())
		if err != nil {
			return nil, fmt.Errorf("%s: the result: %w", o.name, err)
		}
		o.result = &r
	}
	return o, nil
}

// checkGroups checks that each table can show its operators: a row of the
// table of the operators has the types of the operands, and a row of the
// table of the operators of JSON has a usage and the type of the result. It
// also checks that each level and each group has an operator, and that the
// operators and the levels give distinct Go identifiers.
func (l *operatorList) checkGroups() error {
	for _, g := range l.groups {
		table, own := groupTables[g.short]
		if !slices.ContainsFunc(l.operators, func(o *operatorDef) bool { return o.group == g }) {
			return fmt.Errorf("the group %s has no operator", g.name)
		}
		for _, o := range l.operators {
			switch {
			case o.group != g:
			case (!own || table == "string") && len(o.operands) == 0:
				return fmt.Errorf("the operator %s has no operand type, but the table of its group shows them", o.name)
			case table == "json" && (o.usage == "" || o.result == nil):
				return fmt.Errorf("the operator %s has no usage or no result, but the table of its group shows them", o.name)
			}
		}
	}
	for _, v := range l.levels {
		if len(v.operators) == 0 {
			return fmt.Errorf("the level %s has no operator", v.name)
		}
	}
	idents := map[string]string{}
	for _, id := range operatorIdents {
		idents[id] = "the Go code of the list"
	}
	for _, values := range [][]*enumText{l.fixities, l.assocs} {
		for _, v := range values {
			idents[v.ident] = "the value " + v.name
		}
	}
	for _, o := range l.operators {
		if other, ok := idents[o.ident]; ok {
			return fmt.Errorf("the operator %s gives the Go identifier %s, which %s also gives", o.name, o.ident, other)
		}
		idents[o.ident] = "the operator " + o.name
	}
	for _, v := range l.levels {
		if other, ok := idents[v.ident]; ok {
			return fmt.Errorf("the level %s gives the Go identifier %s, which %s also gives", v.name, v.ident, other)
		}
		idents[v.ident] = "the level " + v.name
	}
	return nil
}

// display returns how a table writes the operator: its spellings in code
// spans, the other spellings in parentheses. A prefix operator with the
// spelling of an infix operator is "unary".
func (l *operatorList) display(o *operatorDef) string {
	s := codeSpan(o.syntax[0])
	for _, other := range o.syntax[1:] {
		s += " (" + codeSpan(other) + ")"
	}
	if o.fixity.short == fixityPrefix && slices.ContainsFunc(l.operators, func(x *operatorDef) bool {
		return x.fixity.short == fixityInfix && x.syntax[0] == o.syntax[0]
	}) {
		s = "unary " + s
	}
	return s
}

// operandsText returns the types of the operands of the operator, separated
// by ", ".
func (o *operatorDef) operandsText() string {
	texts := make([]string, len(o.operands))
	for i, a := range o.operands {
		texts[i] = a.text()
	}
	return strings.Join(texts, ", ")
}

// rows returns the lines of one table range of the list of the operators.
func (l *operatorList) rows(table string, body []string) ([]string, error) {
	src := l.path + "#" + table
	var cells [][]string
	switch table {
	case operatorsTable:
		for _, g := range l.groups {
			if _, own := groupTables[g.short]; !own {
				cells = append(cells, l.groupRow(g))
			}
		}
		return tableRows(src, 3, body, cells)
	case "string":
		for _, o := range l.operators {
			if o.group.short == "string" {
				cells = append(cells, []string{l.display(o), capital(o.operandsText()), o.description})
			}
		}
		return tableRows(src, 3, body, cells)
	case "json":
		for _, o := range l.operators {
			if o.group.short == "json" {
				cells = append(cells, []string{codeSpan(o.usage), capital(o.result.text()), o.description})
			}
		}
		return tableRows(src, 3, body, cells)
	case precedenceTable:
		for _, v := range l.levels {
			ops := make([]string, len(v.operators))
			for i, o := range v.operators {
				ops[i] = l.display(o)
			}
			cells = append(cells, []string{capital(strings.Join(ops, ", ")), v.assoc.text})
		}
		return tableRows(src, 2, body, cells)
	}
	return nil, fmt.Errorf("the source %s must name a table of the list after \"#\", one of %s, string, json, %s", src, operatorsTable, precedenceTable)
}

// groupRow returns the cells of the row of the group g in the table of the
// operators: the name of the group, its operators, and the types of their
// operands with the rules that they add. When the operators take different
// types, the cell gives the types of each operator.
func (l *operatorList) groupRow(g *enumText) []string {
	var ops []*operatorDef
	for _, o := range l.operators {
		if o.group == g {
			ops = append(ops, o)
		}
	}
	displays := make([]string, len(ops))
	same := true
	for i, o := range ops {
		displays[i] = l.display(o)
		same = same && o.operandsText() == ops[0].operandsText()
	}
	cell := ops[0].operandsText()
	if !same {
		var parts []string
		for i, o := range ops {
			parts = append(parts, displays[i]+": "+o.operandsText())
		}
		cell = strings.Join(parts, "; ")
	}
	var notes []string
	for _, o := range ops {
		if o.description != "" && !slices.Contains(notes, o.description) {
			notes = append(notes, o.description)
		}
	}
	for _, n := range notes {
		cell += ". " + n
	}
	return []string{g.text, capital(strings.Join(displays, ", ")), capital(cell)}
}

// goFiles returns the Go package of the list.
func (l *operatorList) goFiles() (outputs, error) {
	var b bytes.Buffer
	p := func(format string, args ...any) { fmt.Fprintf(&b, format, args...) }
	p("// Code generated by tools/defgen from %s. DO NOT EDIT.\n\n", l.path)
	p(`// Package operators holds the operators of SQL, the types of their operands,
// and the levels of their precedence.
package operators

import (
	"slices"

	"github.com/osmiadb/osmia/internal/gen/defs/sqltypes"
)

`)
	writeGoEnum(&b, "Fixity", "Fixity is where an operator stands among its operands.", l.fixities)
	writeGoEnum(&b, "Associativity", "Associativity is how a level applies a chain of its operators.", l.assocs)
	p(`// Operator is one operator of SQL. Code outside this package can make only
// the zero value, which is not an operator of the list.
type Operator struct {
	i int
}

// Name returns the name of the operator, in lower case.
func (o Operator) Name() string { return operatorTable[o.i].name }

// Syntax returns how SQL writes the operator. The spellings after the first
// one mean the same. "[NOT]" marks a NOT that the operator can have.
func (o Operator) Syntax() []string { return slices.Clone(operatorTable[o.i].syntax) }

// Fixity returns where the operator stands among its operands.
func (o Operator) Fixity() Fixity { return operatorTable[o.i].fixity }

// Level returns the level of the precedence of the operator.
func (o Operator) Level() Level { return operatorTable[o.i].level }

// Operands returns the types that the operands take. The operands of one use
// have the same one of these types, unless a rule says another thing. It
// returns nil for an operator whose types are rules of its own.
func (o Operator) Operands() []sqltypes.Arg { return slices.Clone(operatorTable[o.i].operands) }

// Result returns the type of the result. The second result is false when the
// list does not give it.
func (o Operator) Result() (sqltypes.Result, bool) {
	return operatorTable[o.i].result, operatorTable[o.i].hasResult
}

// Level is one level of precedence. Code outside this package can make only
// the zero value, which is not a level of the list.
type Level struct {
	i int
}

// Name returns the name of the level, in lower case.
func (v Level) Name() string { return levelTable[v.i].name }

// Associativity returns how the level applies a chain of its operators.
func (v Level) Associativity() Associativity { return levelTable[v.i].associativity }

// Precedence returns the place of the level: 1 for the level that binds least
// tightly, and a larger number for a level that binds more tightly.
func (v Level) Precedence() int { return len(levelTable) - v.i }

// Operators returns the operators of the level, in the order of the list.
func (v Level) Operators() []Operator { return slices.Clone(levelTable[v.i].operators) }

`)
	p("// All returns every operator, in the order of the list.\nfunc All() []Operator {\n\treturn []Operator{")
	for i, o := range l.operators {
		if i > 0 {
			p(", ")
		}
		p("%s", o.ident)
	}
	p("}\n}\n\n")
	p("// Levels returns every level, from the level that binds most tightly.\nfunc Levels() []Level {\n\treturn []Level{")
	for i, v := range l.levels {
		if i > 0 {
			p(", ")
		}
		p("%s", v.ident)
	}
	p("}\n}\n\n")
	p("// The operators of the list, in the order of the list.\nvar (\n")
	for i, o := range l.operators {
		p("\t%s = Operator{%d} // %s\n", o.ident, i+1, strings.Join(o.syntax, " "))
	}
	p(")\n\n// The levels of the list, from the level that binds most tightly.\nvar (\n")
	for i, v := range l.levels {
		p("\t%s = Level{%d}\n", v.ident, i+1)
	}
	p(")\n\n")
	p("type operatorEntry struct {\n\tname string\n\tsyntax []string\n\tfixity Fixity\n\tlevel Level\n\toperands []sqltypes.Arg\n\tresult sqltypes.Result\n\thasResult bool\n}\n\n")
	p("type levelEntry struct {\n\tname string\n\tassociativity Associativity\n\toperators []Operator\n}\n\n")
	p("// operatorTable holds the operators. Its first entry is the zero value of\n// Operator.\nvar operatorTable = [...]operatorEntry{\n\t{},\n")
	for _, o := range l.operators {
		syntax := make([]string, len(o.syntax))
		for i, s := range o.syntax {
			syntax[i] = strconv.Quote(s)
		}
		p("\t{name: %s, syntax: []string{%s}, fixity: %s, level: %s", strconv.Quote(o.name), strings.Join(syntax, ", "), o.fixity.ident, o.level.ident)
		if len(o.operands) > 0 {
			args := make([]string, len(o.operands))
			for i, a := range o.operands {
				args[i] = a.goValue()
			}
			p(", operands: []sqltypes.Arg{%s}", strings.Join(args, ", "))
		}
		if o.result != nil {
			p(", result: %s, hasResult: true", o.result.goValue())
		}
		p("},\n")
	}
	p("}\n\n// levelTable holds the levels. Its first entry is the zero value of Level.\nvar levelTable = [...]levelEntry{\n\t{},\n")
	for _, v := range l.levels {
		ops := make([]string, len(v.operators))
		for i, o := range v.operators {
			ops[i] = o.ident
		}
		p("\t{name: %s, associativity: %s, operators: []Operator{%s}},\n", strconv.Quote(v.name), v.assoc.ident, strings.Join(ops, ", "))
	}
	p("}\n")
	src, err := formatGo(l.path, b.Bytes())
	if err != nil {
		return nil, err
	}
	return outputs{path.Join(listGoDir, "operators", "zz_generated.go"): src}, nil
}
