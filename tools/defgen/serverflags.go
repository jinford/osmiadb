package main

import (
	"bytes"
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"path"
	"regexp"
	"strconv"
	"strings"
	"time"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// serverFlag is one item of the list of server flags.
type serverFlag struct {
	name        string
	kind        string // the name of the value of the enum, such as "KIND_BOOL"
	def         string // the default value, or "" when the flag has none
	sameAs      string // the flag whose value is the default value, or ""
	description string
	boolValue   bool          // the default value of a flag of KIND_BOOL
	duration    time.Duration // the default value of a flag of KIND_INTERVAL
}

// flagKind is a kind of the value of a flag.
type flagKind struct {
	cell  string             // the text of the kind in the table
	parse func(string) error // checks a value of the kind
}

// flagKinds holds the kinds that a flag can have.
var flagKinds = map[string]flagKind{
	"KIND_STRING":    {cell: "string", parse: func(string) error { return nil }},
	"KIND_PATH":      {cell: "path", parse: func(string) error { return nil }},
	"KIND_ADDRESS":   {cell: "address", parse: parseAddress},
	"KIND_BOOL":      {cell: "bool", parse: func(v string) error { _, err := parseBool(v); return err }},
	"KIND_LOG_LEVEL": {cell: "log level", parse: parseLogLevel},
	"KIND_URL":       {cell: "URL", parse: parseURL},
	"KIND_INTERVAL":  {cell: "interval", parse: func(v string) error { _, err := parseInterval(v); return err }},
	"KIND_PEERS":     {cell: "peers", parse: parsePeers},
}

// serverFlagRE matches the name of a server flag: "--" and then lowercase
// words joined by "-". The configuration file and the environment variables
// take the names of the flags, so a name must give a key of the file and the
// name of a variable.
var serverFlagRE = regexp.MustCompile(`^--[a-z][a-z0-9]*(-[a-z0-9]+)*$`)

// serverFlagList is the list of server flags.
type serverFlagList struct {
	path  string
	flags []serverFlag
}

// readServerFlags reads the list of server flags.
func readServerFlags(root fs.FS, p string, files *protoregistry.Files) (source, error) {
	data, md, err := readSource(root, p, files)
	if err != nil {
		return nil, err
	}
	listFields, err := checkFields(md, fieldSpec{"repeated ServerFlag flags", "flags", protoreflect.MessageKind, true}, retiredSpec)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	ff, err := checkFields(listFields[0].Message(),
		fieldSpec{"string name", "name", protoreflect.StringKind, false},
		fieldSpec{"Kind kind", "kind", protoreflect.EnumKind, false},
		fieldSpec{"string default_value", "default_value", protoreflect.StringKind, false},
		fieldSpec{"string default_same_as", "default_same_as", protoreflect.StringKind, false},
		fieldSpec{"string description", "description", protoreflect.StringKind, false},
	)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	msg, err := unmarshal(p, md, data)
	if err != nil {
		return nil, err
	}
	l := &serverFlagList{path: p}
	values := msg.Get(listFields[0]).List()
	for i := range values.Len() {
		m := values.Get(i).Message()
		l.flags = append(l.flags, serverFlag{
			name:        m.Get(ff[0]).String(),
			kind:        enumName(ff[1], m),
			def:         m.Get(ff[2]).String(),
			sameAs:      m.Get(ff[3]).String(),
			description: m.Get(ff[4]).String(),
		})
	}
	if err := l.check(); err != nil {
		return nil, err
	}
	return l, nil
}

// check checks the rules of the list, and reads each default value as the
// kind of its flag.
func (l *serverFlagList) check() error {
	p := l.path
	names := make([]string, len(l.flags))
	byName := map[string]serverFlag{}
	for i, f := range l.flags {
		names[i] = strings.TrimPrefix(f.name, "--")
		byName[f.name] = f
	}
	for i := range l.flags {
		f := &l.flags[i]
		if !serverFlagRE.MatchString(f.name) {
			return fmt.Errorf("%s: item %d: the flag %q must be \"--\" and then lowercase words joined by \"-\"", p, i+1, f.name)
		}
		kind, ok := flagKinds[f.kind]
		if !ok {
			return fmt.Errorf("%s: item %d: the flag %q has the kind %q, but a flag must have one of the kinds of the enum other than KIND_UNSPECIFIED", p, i+1, f.name, f.kind)
		}
		if err := checkText(p, i, "description", f.description); err != nil {
			return err
		}
		if err := checkText(p, i, "default_value", f.def); err != nil {
			return err
		}
		if f.description == "" {
			return fmt.Errorf("%s: item %d: the flag %q has no description; --help shows it", p, i+1, f.name)
		}
		if f.sameAs != "" {
			other, ok := byName[f.sameAs]
			switch {
			case f.def != "":
				return fmt.Errorf("%s: item %d: the flag %q has both default_value and default_same_as; give one of them", p, i+1, f.name)
			case !ok || f.sameAs == f.name:
				return fmt.Errorf("%s: item %d: the default of the flag %q is the value of %q, which is not another flag of the list", p, i+1, f.name, f.sameAs)
			case other.kind != f.kind:
				return fmt.Errorf("%s: item %d: the default of the flag %q is the value of %q, which has the kind %s, but the flag has the kind %s", p, i+1, f.name, f.sameAs, other.kind, f.kind)
			case other.sameAs != "":
				return fmt.Errorf("%s: item %d: the default of the flag %q is the value of %q, whose default is the value of another flag; name that flag", p, i+1, f.name, f.sameAs)
			}
		}
		if f.def == "" {
			continue
		}
		if err := kind.parse(f.def); err != nil {
			return fmt.Errorf("%s: item %d: the default value %q of the flag %q is not a value of the kind %s: %w", p, i+1, f.def, f.name, f.kind, err)
		}
		switch f.kind {
		case "KIND_BOOL":
			f.boolValue, _ = parseBool(f.def)
		case "KIND_INTERVAL":
			f.duration, _ = parseInterval(f.def)
		}
	}
	return checkItemNames(p, names, map[string]string{"Item": "the type Item", "All": "the function All"})
}

func parseBool(v string) (bool, error) {
	switch v {
	case "true":
		return true, nil
	case "false":
		return false, nil
	}
	return false, errors.New(`a bool is "true" or "false"`)
}

func parseLogLevel(v string) error {
	switch v {
	case "debug", "info", "warn", "error":
		return nil
	}
	return errors.New(`a log level is "debug", "info", "warn", or "error"`)
}

func parseAddress(v string) error {
	host, port, err := net.SplitHostPort(v)
	if err != nil {
		return err
	}
	if n, err := strconv.ParseUint(port, 10, 16); host == "" || err != nil || n == 0 {
		return errors.New("an address is a host and a port from 1 to 65535")
	}
	return nil
}

func parseURL(v string) error {
	u, err := url.Parse(v)
	if err != nil {
		return err
	}
	if u.Scheme == "" {
		return errors.New("a URL must have a scheme")
	}
	return nil
}

func parsePeers(v string) error {
	for peer := range strings.SplitSeq(v, ",") {
		id, addr, ok := strings.Cut(peer, "=")
		if !ok || id == "" {
			return fmt.Errorf("the peer %q is not \"<node-id>=<address>\"", peer)
		}
		if err := parseAddress(addr); err != nil {
			return fmt.Errorf("the peer %q: %w", peer, err)
		}
	}
	return nil
}

// intervalUnits maps each unit of an INTERVAL literal to its length.
var intervalUnits = map[string]time.Duration{
	"day": 24 * time.Hour, "hour": time.Hour, "minute": time.Minute,
	"second": time.Second, "millisecond": time.Millisecond, "microsecond": time.Microsecond,
}

// intervalNumberRE matches the number of a term of an INTERVAL literal.
var intervalNumberRE = regexp.MustCompile(`^-?[0-9]+(\.[0-9]+)?$`)

// parseInterval reads an INTERVAL literal: one or more terms "<number>
// <unit>", separated by spaces. The value is the sum of the terms, and it
// must be a whole number of microseconds.
func parseInterval(v string) (time.Duration, error) {
	words := strings.Fields(v)
	if len(words) == 0 || len(words)%2 != 0 || strings.Join(words, " ") != v {
		return 0, errors.New("an interval is terms \"<number> <unit>\" separated by one space")
	}
	var total time.Duration
	for i := 0; i < len(words); i += 2 {
		num, unit := words[i], strings.TrimSuffix(words[i+1], "s")
		size, ok := intervalUnits[unit]
		if !ok || !intervalNumberRE.MatchString(num) {
			return 0, fmt.Errorf("the term %q is not a decimal number and one of the units day, hour, minute, second, millisecond, and microsecond", num+" "+words[i+1])
		}
		whole, frac, _ := strings.Cut(strings.TrimPrefix(num, "-"), ".")
		n, err := strconv.ParseInt(whole, 10, 64)
		if err != nil {
			return 0, err
		}
		d := time.Duration(n) * size
		for _, c := range frac {
			size /= 10
			if size == 0 || size%time.Microsecond != 0 {
				return 0, fmt.Errorf("the term %q is finer than a microsecond", num+" "+words[i+1])
			}
			d += time.Duration(c-'0') * size
		}
		if strings.HasPrefix(num, "-") {
			d = -d
		}
		total += d
	}
	return total, nil
}

func (l *serverFlagList) rows(table string, body []string) ([]string, error) {
	if table != "" {
		return nil, fmt.Errorf("the source %s#%s names a table, but the list %s has one table; remove \"#%s\"", l.path, table, l.path, table)
	}
	cells := make([][]string, len(l.flags))
	for i, f := range l.flags {
		def := "none"
		switch {
		case f.sameAs != "":
			def = "the same as " + codeSpan(f.sameAs)
		case f.def != "":
			def = codeSpan(f.def)
		}
		cells[i] = []string{codeSpan(f.name), flagKinds[f.kind].cell, def, f.description}
	}
	return tableRows(l.path, 4, body, cells)
}

// flagIdent returns the Go identifier of a flag.
func flagIdent(name string) string { return goName(strings.TrimPrefix(name, "--")) }

// kindConst returns the Go constant of a kind, such as "KindLogLevel".
func kindConst(kind string) string { return "Kind" + goName(strings.TrimPrefix(kind, "KIND_")) }

// goFiles returns the Go package of the list. Each flag is a variable of the
// type Item, which code outside the package can make only as the zero value.
func (l *serverFlagList) goFiles() (outputs, error) {
	var b bytes.Buffer
	fmt.Fprintf(&b, "// Code generated by tools/defgen from %s. DO NOT EDIT.\n\n", l.path)
	b.WriteString(`// Package serverflags holds the flags of the server, with the kind of the
// value and the default value of each flag.
package serverflags

import "time"

// Kind is the kind of the value of a flag. The zero value is not a kind.
type Kind int32

// The kinds of the values of the flags.
const (
`)
	kinds := []string{"KIND_STRING", "KIND_PATH", "KIND_ADDRESS", "KIND_BOOL", "KIND_LOG_LEVEL", "KIND_URL", "KIND_INTERVAL", "KIND_PEERS"}
	for i, k := range kinds {
		fmt.Fprintf(&b, "\t%s Kind = %d\n", kindConst(k), i+1)
	}
	b.WriteString(")\n\n// String returns the name of the kind in the table, or \"\" for a number that\n// is not a kind.\nfunc (k Kind) String() string {\n\tswitch k {\n")
	for _, k := range kinds {
		fmt.Fprintf(&b, "\tcase %s:\n\t\treturn %s\n", kindConst(k), strconv.Quote(flagKinds[k].cell))
	}
	b.WriteString(`	}
	return ""
}

// Item is one flag of the server. Code outside this package can make only
// the zero value, which is not a flag.
type Item struct {
	f fields
}

type fields struct {
	name        string
	kind        Kind
	description string
	def         string
	hasDef      bool
	sameAs      *Item
	boolValue   bool
	duration    time.Duration
}

// Name returns the name of the flag, with the leading "--".
func (i Item) Name() string { return i.f.name }

// Kind returns the kind of the value of the flag.
func (i Item) Kind() Kind { return i.f.kind }

// Description returns what the flag sets.
func (i Item) Description() string { return i.f.description }

// Default returns the default value as the flag takes it, and whether the
// flag has a default value. A flag whose default is the value of another
// flag has no default value of its own.
func (i Item) Default() (string, bool) { return i.f.def, i.f.hasDef }

// DefaultBool returns the default value of a flag of the kind KindBool. ok is
// false for a flag of another kind.
func (i Item) DefaultBool() (v, ok bool) { return i.f.boolValue, i.f.kind == KindBool && i.f.hasDef }

// DefaultDuration returns the default value of a flag of the kind
// KindInterval. ok is false for a flag of another kind, or with no default.
func (i Item) DefaultDuration() (time.Duration, bool) {
	return i.f.duration, i.f.kind == KindInterval && i.f.hasDef
}

// SameAs returns the flag whose value is the default value of this flag, and
// whether there is one.
func (i Item) SameAs() (Item, bool) {
	if i.f.sameAs == nil {
		return Item{}, false
	}
	return *i.f.sameAs, true
}

// All returns every flag, in the order of the list.
func All() []Item {
	return []Item{`)
	for i, f := range l.flags {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(flagIdent(f.name))
	}
	b.WriteString("}\n}\n\n// The flags, in the order of the list.\nvar (\n")
	for _, f := range l.flags {
		fmt.Fprintf(&b, "\t%s = Item{f: fields{name: %s, kind: %s, description: %s", flagIdent(f.name), strconv.Quote(f.name), kindConst(f.kind), strconv.Quote(f.description))
		if f.def != "" {
			fmt.Fprintf(&b, ", def: %s, hasDef: true", strconv.Quote(f.def))
		}
		if f.sameAs != "" {
			fmt.Fprintf(&b, ", sameAs: &%s", flagIdent(f.sameAs))
		}
		if f.boolValue {
			b.WriteString(", boolValue: true")
		}
		if f.duration != 0 {
			fmt.Fprintf(&b, ", duration: %d", int64(f.duration))
		}
		b.WriteString("}}\n")
	}
	b.WriteString(")\n")
	src, err := formatGo(l.path, b.Bytes())
	if err != nil {
		return nil, err
	}
	return outputs{path.Join(listGoDir, "serverflags", "zz_generated.go"): src}, nil
}
