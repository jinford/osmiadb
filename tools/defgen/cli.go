package main

import (
	"bytes"
	"fmt"
	"io/fs"
	"path"
	"regexp"
	"strconv"
	"strings"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// The tables of the list of the CLI. A source names one of them after "#".
const (
	cliRemoteCommandsTable = "remote_commands"
	cliLocalCommandsTable  = "local_commands"
	cliFileCommandsTable   = "file_commands"
	cliBinaryCommandsTable = "binary_commands"
	cliRemoteOptionsTable  = "remote_options"
	cliLocalOptionsTable   = "local_options"
	cliExitCodesTable      = "exit_codes"
)

// cliCommandKind is a kind of a command of the CLI.
type cliCommandKind struct {
	value string // the name of the value of the enum, such as "KIND_REMOTE"
	ident string // the Go constant, such as "CommandKindRemote"
	cell  string // the name in the String method of the Go type
	table string // the table of the commands of the kind
	scope string // the scope of the options that the commands take, or ""
}

// cliCommandKinds holds the kinds of the commands, in the order of the enum.
var cliCommandKinds = []cliCommandKind{
	{"KIND_REMOTE", "CommandKindRemote", "remote", cliRemoteCommandsTable, "SCOPE_REMOTE"},
	{"KIND_LOCAL", "CommandKindLocal", "local", cliLocalCommandsTable, "SCOPE_LOCAL"},
	{"KIND_FILES", "CommandKindFiles", "files", cliFileCommandsTable, ""},
	{"KIND_BINARY", "CommandKindBinary", "binary", cliBinaryCommandsTable, ""},
}

// cliOptionScope is a scope of a common option of the CLI.
type cliOptionScope struct {
	value string
	ident string
	cell  string
	table string
}

// cliOptionScopes holds the scopes of the options, in the order of the enum.
var cliOptionScopes = []cliOptionScope{
	{"SCOPE_REMOTE", "OptionScopeRemote", "remote", cliRemoteOptionsTable},
	{"SCOPE_LOCAL", "OptionScopeLocal", "local", cliLocalOptionsTable},
}

// cliOptionKind is a kind of the value of a common option of the CLI.
type cliOptionKind struct {
	value    string
	ident    string
	cell     string
	flagKind string // the kind of a server flag that reads a default value
}

// cliOptionKinds holds the kinds of the values of the options, in the order
// of the enum.
var cliOptionKinds = []cliOptionKind{
	{"KIND_STRING", "OptionKindString", "string", "KIND_STRING"},
	{"KIND_PATH", "OptionKindPath", "path", "KIND_PATH"},
	{"KIND_ADDRESS", "OptionKindAddress", "address", "KIND_ADDRESS"},
	{"KIND_BOOL", "OptionKindBool", "bool", "KIND_BOOL"},
}

var (
	// cliCommandRE matches the name of a command: words of lowercase letters
	// and digits joined by "-", separated by one space.
	cliCommandRE = regexp.MustCompile(`^[a-z][a-z0-9]*(-[a-z0-9]+)*( [a-z][a-z0-9]*(-[a-z0-9]+)*)*$`)
	// cliArgumentRE matches an argument of a command, such as "<node-id>".
	// "..." at the end means that the argument can repeat.
	cliArgumentRE = regexp.MustCompile(`^<[a-z][a-z0-9]*(-[a-z0-9]+)*>(\.\.\.)?$`)
	// cliEnvRE matches the name of an environment variable of an option.
	cliEnvRE = regexp.MustCompile(`^OSMIA_[A-Z][A-Z0-9]*(_[A-Z0-9]+)*$`)
)

// cliCommand is one command of the CLI.
type cliCommand struct {
	name        string
	arguments   []string
	kind        string
	serverState string
	description string
}

// cliOption is one common option of the CLI.
type cliOption struct {
	name        string
	env         string
	scope       string
	kind        string
	def         string
	defText     string
	description string
}

// cliList is the list of the commands, the common options, and the exit
// codes of the CLI.
type cliList struct {
	path      string
	commands  []cliCommand
	options   []cliOption
	exitCodes []cliExitCode
}

// cliExitCode is one exit code of the CLI.
type cliExitCode struct {
	code      uint64
	meaning   string
	goRuntime bool
}

// readCLI reads the list of the CLI.
func readCLI(root fs.FS, p string, files *protoregistry.Files) (source, error) {
	data, md, err := readSource(root, p, files)
	if err != nil {
		return nil, err
	}
	lf, err := checkFields(md,
		fieldSpec{"repeated CliCommand commands", "commands", protoreflect.MessageKind, true},
		fieldSpec{"repeated CliOption options", "options", protoreflect.MessageKind, true},
		fieldSpec{"repeated CliExitCode exit_codes", "exit_codes", protoreflect.MessageKind, true},
		retiredSpec,
	)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	cf, err := checkFields(lf[0].Message(),
		fieldSpec{"string name", "name", protoreflect.StringKind, false},
		fieldSpec{"repeated string arguments", "arguments", protoreflect.StringKind, true},
		fieldSpec{"Kind kind", "kind", protoreflect.EnumKind, false},
		fieldSpec{"string server_state", "server_state", protoreflect.StringKind, false},
		fieldSpec{"string description", "description", protoreflect.StringKind, false},
	)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	of, err := checkFields(lf[1].Message(),
		fieldSpec{"string name", "name", protoreflect.StringKind, false},
		fieldSpec{"string env", "env", protoreflect.StringKind, false},
		fieldSpec{"Scope scope", "scope", protoreflect.EnumKind, false},
		fieldSpec{"Kind kind", "kind", protoreflect.EnumKind, false},
		fieldSpec{"string default_value", "default_value", protoreflect.StringKind, false},
		fieldSpec{"string default_text", "default_text", protoreflect.StringKind, false},
		fieldSpec{"string description", "description", protoreflect.StringKind, false},
	)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	ef, err := checkFields(lf[2].Message(),
		fieldSpec{"uint32 code", "code", protoreflect.Uint32Kind, false},
		fieldSpec{"string meaning", "meaning", protoreflect.StringKind, false},
		fieldSpec{"bool go_runtime", "go_runtime", protoreflect.BoolKind, false},
	)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", p, err)
	}
	msg, err := unmarshal(p, md, data)
	if err != nil {
		return nil, err
	}
	l := &cliList{path: p}
	commands := msg.Get(lf[0]).List()
	for i := range commands.Len() {
		m := commands.Get(i).Message()
		l.commands = append(l.commands, cliCommand{
			name:        m.Get(cf[0]).String(),
			arguments:   stringValues(m.Get(cf[1]).List()),
			kind:        enumName(cf[2], m),
			serverState: m.Get(cf[3]).String(),
			description: m.Get(cf[4]).String(),
		})
	}
	options := msg.Get(lf[1]).List()
	for i := range options.Len() {
		m := options.Get(i).Message()
		l.options = append(l.options, cliOption{
			name:        m.Get(of[0]).String(),
			env:         m.Get(of[1]).String(),
			scope:       enumName(of[2], m),
			kind:        enumName(of[3], m),
			def:         m.Get(of[4]).String(),
			defText:     m.Get(of[5]).String(),
			description: m.Get(of[6]).String(),
		})
	}
	codes := msg.Get(lf[2]).List()
	for i := range codes.Len() {
		m := codes.Get(i).Message()
		l.exitCodes = append(l.exitCodes, cliExitCode{
			code:      m.Get(ef[0]).Uint(),
			meaning:   m.Get(ef[1]).String(),
			goRuntime: m.Get(ef[2]).Bool(),
		})
	}
	if err := l.check(); err != nil {
		return nil, err
	}
	return l, nil
}

// check checks the rules of the list.
func (l *cliList) check() error {
	idents := map[string]string{
		"Command": "the type Command", "Commands": "the function Commands", "CommandKind": "the type CommandKind",
		"Option": "the type Option", "Options": "the function Options", "OptionScope": "the type OptionScope",
		"OptionKind": "the type OptionKind", "ExitCode": "the type ExitCode",
	}
	for _, k := range cliCommandKinds {
		idents[k.ident] = "the kind " + k.value
	}
	for _, s := range cliOptionScopes {
		idents[s.ident] = "the scope " + s.value
	}
	for _, k := range cliOptionKinds {
		idents[k.ident] = "the kind " + k.value
	}
	addIdent := func(id, what string) error {
		if other, ok := idents[id]; ok {
			return fmt.Errorf("%s: %s gives the Go identifier %s, which %s also gives", l.path, what, id, other)
		}
		idents[id] = what
		return nil
	}
	if err := l.checkCommands(addIdent); err != nil {
		return err
	}
	if err := l.checkOptions(addIdent); err != nil {
		return err
	}
	return l.checkExitCodes()
}

// checkCommands checks the commands of the list.
func (l *cliList) checkCommands(addIdent func(id, what string) error) error {
	p := l.path
	byName := map[string]cliCommand{}
	for i, c := range l.commands {
		item := fmt.Sprintf("item %d of commands", i+1)
		if !cliCommandRE.MatchString(c.name) {
			return fmt.Errorf("%s: %s: the command %q must be words of lowercase letters and digits joined by \"-\", separated by one space", p, item, c.name)
		}
		if _, ok := byName[c.name]; ok {
			return fmt.Errorf("%s: %s: the command %q is not unique", p, item, c.name)
		}
		byName[c.name] = c
		if err := addIdent(cliCommandIdent(c.name), fmt.Sprintf("the command %q", c.name)); err != nil {
			return err
		}
		for j, a := range c.arguments {
			if !cliArgumentRE.MatchString(a) {
				return fmt.Errorf("%s: %s: the argument %q of the command %q must be \"<\", lowercase words joined by \"-\", and \">\", with \"...\" at the end when it can repeat", p, item, a, c.name)
			}
			if strings.HasSuffix(a, "...") && j != len(c.arguments)-1 {
				return fmt.Errorf("%s: %s: the argument %q of the command %q repeats, but it is not the last argument", p, item, a, c.name)
			}
		}
		if cliKindOf(c.kind) == nil {
			return fmt.Errorf("%s: %s: the command %q has the kind %q, but a command must have one of the kinds of the enum other than KIND_UNSPECIFIED", p, item, c.name, c.kind)
		}
		switch {
		case c.kind == "KIND_LOCAL" && c.serverState == "":
			return fmt.Errorf("%s: %s: the command %q of KIND_LOCAL has no server_state", p, item, c.name)
		case c.kind != "KIND_LOCAL" && c.serverState != "":
			return fmt.Errorf("%s: %s: the command %q has a server_state, but only a command of KIND_LOCAL has one", p, item, c.name)
		case c.description == "":
			return fmt.Errorf("%s: %s: the command %q has no description", p, item, c.name)
		}
		for field, text := range map[string]string{"server_state": c.serverState, "description": c.description} {
			if err := checkText(p, i, field, text); err != nil {
				return err
			}
		}
	}
	// A command whose words begin another command takes no argument, so that
	// the words alone choose the command.
	for _, c := range l.commands {
		words := strings.Fields(c.name)
		for n := 1; n < len(words); n++ {
			if prefix, ok := byName[strings.Join(words[:n], " ")]; ok && len(prefix.arguments) > 0 {
				return fmt.Errorf("%s: the command %q takes arguments, but its words begin the command %q, so an argument could be a word of the other command", p, prefix.name, c.name)
			}
		}
	}
	return nil
}

// checkOptions checks the common options of the list.
func (l *cliList) checkOptions(addIdent func(id, what string) error) error {
	p := l.path
	names := map[string]bool{}
	envs := map[string]bool{}
	for i, o := range l.options {
		item := fmt.Sprintf("item %d of options", i+1)
		if !serverFlagRE.MatchString(o.name) {
			return fmt.Errorf("%s: %s: the option %q must be \"--\" and then lowercase words joined by \"-\"", p, item, o.name)
		}
		if names[o.name] {
			return fmt.Errorf("%s: %s: the option %q is not unique", p, item, o.name)
		}
		names[o.name] = true
		if err := addIdent(cliOptionIdent(o.name), fmt.Sprintf("the option %q", o.name)); err != nil {
			return err
		}
		if !cliEnvRE.MatchString(o.env) {
			return fmt.Errorf("%s: %s: the environment variable %q of the option %q must be \"OSMIA_\" and then uppercase words joined by \"_\"", p, item, o.env, o.name)
		}
		if envs[o.env] {
			return fmt.Errorf("%s: %s: the environment variable %q of the option %q is not unique", p, item, o.env, o.name)
		}
		envs[o.env] = true
		if cliScopeOf(o.scope) == nil {
			return fmt.Errorf("%s: %s: the option %q has the scope %q, but an option must have one of the scopes of the enum other than SCOPE_UNSPECIFIED", p, item, o.name, o.scope)
		}
		kind := cliOptionKindOf(o.kind)
		if kind == nil {
			return fmt.Errorf("%s: %s: the option %q has the kind %q, but an option must have one of the kinds of the enum other than KIND_UNSPECIFIED", p, item, o.name, o.kind)
		}
		switch {
		case o.description == "":
			return fmt.Errorf("%s: %s: the option %q has no description", p, item, o.name)
		case o.def != "" && o.defText != "":
			return fmt.Errorf("%s: %s: the option %q has both default_value and default_text; give one of them", p, item, o.name)
		}
		for field, text := range map[string]string{"default_value": o.def, "default_text": o.defText, "description": o.description} {
			if err := checkText(p, i, field, text); err != nil {
				return err
			}
		}
		if o.def == "" {
			continue
		}
		if err := flagKinds[kind.flagKind].parse(o.def); err != nil {
			return fmt.Errorf("%s: %s: the default value %q of the option %q is not a value of the kind %s: %w", p, item, o.def, o.name, o.kind, err)
		}
	}
	return nil
}

// checkExitCodes checks the exit codes of the list.
func (l *cliList) checkExitCodes() error {
	p := l.path
	seen := map[uint64]bool{}
	for i, c := range l.exitCodes {
		item := fmt.Sprintf("item %d of exit_codes", i+1)
		switch {
		case c.code > maxExitCode:
			return fmt.Errorf("%s: %s: the exit code %d is larger than %d, the largest exit code that a process can report", p, item, c.code, maxExitCode)
		case seen[c.code]:
			return fmt.Errorf("%s: %s: the exit code %d is not unique", p, item, c.code)
		case c.meaning == "":
			return fmt.Errorf("%s: %s: the exit code %d has no meaning", p, item, c.code)
		}
		if err := checkText(p, i, "meaning", c.meaning); err != nil {
			return err
		}
		seen[c.code] = true
	}
	return nil
}

// cliKindOf returns the kind of a command with the name of its enum value,
// or nil.
func cliKindOf(value string) *cliCommandKind {
	for i := range cliCommandKinds {
		if cliCommandKinds[i].value == value {
			return &cliCommandKinds[i]
		}
	}
	return nil
}

// cliScopeOf returns the scope of an option with the name of its enum value,
// or nil.
func cliScopeOf(value string) *cliOptionScope {
	for i := range cliOptionScopes {
		if cliOptionScopes[i].value == value {
			return &cliOptionScopes[i]
		}
	}
	return nil
}

// cliOptionKindOf returns the kind of an option with the name of its enum
// value, or nil.
func cliOptionKindOf(value string) *cliOptionKind {
	for i := range cliOptionKinds {
		if cliOptionKinds[i].value == value {
			return &cliOptionKinds[i]
		}
	}
	return nil
}

// cliCommandIdent returns the Go identifier of a command, such as
// "CommandMigrateUp".
func cliCommandIdent(name string) string {
	return "Command" + goName(strings.ReplaceAll(name, " ", "-"))
}

// cliOptionIdent returns the Go identifier of an option, such as
// "OptionDataDir".
func cliOptionIdent(name string) string {
	return "Option" + goName(strings.TrimPrefix(name, "--"))
}

// usage returns the command line of a command, such as
// "osmia jobs wait <id>".
func (c cliCommand) usage() string {
	return strings.Join(append([]string{"osmia", c.name}, c.arguments...), " ")
}

func (l *cliList) rows(table string, body []string) ([]string, error) {
	src := l.path + "#" + table
	var cells [][]string
	switch table {
	case cliRemoteCommandsTable, cliFileCommandsTable, cliBinaryCommandsTable:
		for _, c := range l.commands {
			if cliKindOf(c.kind).table == table {
				cells = append(cells, []string{codeSpan(c.usage()), c.description})
			}
		}
		return tableRows(src, 2, body, cells)
	case cliLocalCommandsTable:
		for _, c := range l.commands {
			if cliKindOf(c.kind).table == table {
				cells = append(cells, []string{codeSpan(c.usage()), c.serverState, c.description})
			}
		}
		return tableRows(src, 3, body, cells)
	case cliRemoteOptionsTable, cliLocalOptionsTable:
		for _, o := range l.options {
			if cliScopeOf(o.scope).table != table {
				continue
			}
			def := "none"
			switch {
			case o.def != "":
				def = codeSpan(o.def)
			case o.defText != "":
				def = o.defText
			}
			cells = append(cells, []string{codeSpan(o.name), codeSpan(o.env), def, o.description})
		}
		return tableRows(src, 4, body, cells)
	case cliExitCodesTable:
		for _, c := range l.exitCodes {
			cells = append(cells, []string{codeSpan(strconv.FormatUint(c.code, 10)), c.meaning})
		}
		return tableRows(src, 2, body, cells)
	}
	tables := []string{cliRemoteCommandsTable, cliLocalCommandsTable, cliFileCommandsTable, cliBinaryCommandsTable, cliRemoteOptionsTable, cliLocalOptionsTable, cliExitCodesTable}
	for i, t := range tables {
		tables[i] = l.path + "#" + t
	}
	return nil, fmt.Errorf("the source %s must name a table of the list after \"#\": one of %s", src, strings.Join(tables, ", "))
}

// goFiles returns the Go package of the list. Each command, option, and exit
// code is a variable, whose type code outside the package can make only as
// the zero value. An exit code that only the Go runtime uses has no
// variable, so that the CLI cannot exit with it.
func (l *cliList) goFiles() (outputs, error) {
	var b bytes.Buffer
	pf := func(format string, args ...any) { fmt.Fprintf(&b, format, args...) }
	pf("// Code generated by tools/defgen from %s. DO NOT EDIT.\n\n", l.path)
	b.WriteString(`// Package cli holds the commands, the common options, and the exit codes of
// the CLI.
package cli

import "slices"

// CommandKind is what a command touches. The zero value is not a kind.
type CommandKind int32

// The kinds of the commands.
const (
`)
	for i, k := range cliCommandKinds {
		pf("\t%s CommandKind = %d\n", k.ident, i+1)
	}
	b.WriteString(")\n\n// String returns the name of the kind, or \"\" for a number that is not a\n// kind.\nfunc (k CommandKind) String() string {\n\tswitch k {\n")
	for _, k := range cliCommandKinds {
		pf("\tcase %s:\n\t\treturn %q\n", k.ident, k.cell)
	}
	b.WriteString("\t}\n\treturn \"\"\n}\n\n")
	b.WriteString("// OptionScope is the kind of the commands that take an option. The zero value\n// is not a scope.\ntype OptionScope int32\n\n// The scopes of the options.\nconst (\n")
	for i, s := range cliOptionScopes {
		pf("\t%s OptionScope = %d\n", s.ident, i+1)
	}
	b.WriteString(")\n\n// String returns the name of the scope, or \"\" for a number that is not a\n// scope.\nfunc (s OptionScope) String() string {\n\tswitch s {\n")
	for _, s := range cliOptionScopes {
		pf("\tcase %s:\n\t\treturn %q\n", s.ident, s.cell)
	}
	b.WriteString("\t}\n\treturn \"\"\n}\n\n")
	b.WriteString("// OptionKind is the kind of the value of an option. The zero value is not a\n// kind.\ntype OptionKind int32\n\n// The kinds of the values of the options.\nconst (\n")
	for i, k := range cliOptionKinds {
		pf("\t%s OptionKind = %d\n", k.ident, i+1)
	}
	b.WriteString(")\n\n// String returns the name of the kind, or \"\" for a number that is not a\n// kind.\nfunc (k OptionKind) String() string {\n\tswitch k {\n")
	for _, k := range cliOptionKinds {
		pf("\tcase %s:\n\t\treturn %q\n", k.ident, k.cell)
	}
	b.WriteString("\t}\n\treturn \"\"\n}\n\n")
	b.WriteString(`// Command is one command of the CLI. Code outside this package can make only
// the zero value, which is not a command.
type Command struct {
	f commandFields
}

type commandFields struct {
	name        string
	words       []string
	arguments   []string
	kind        CommandKind
	serverState string
	description string
}

// Name returns the words of the command after "osmia", separated by one
// space, such as "migrate up".
func (c Command) Name() string { return c.f.name }

// Words returns a copy of the words of the command after "osmia".
func (c Command) Words() []string { return slices.Clone(c.f.words) }

// Arguments returns a copy of the arguments of the command that are not
// flags, such as "<id>". The last one ends with "..." when it can repeat.
func (c Command) Arguments() []string { return slices.Clone(c.f.arguments) }

// Kind returns what the command touches.
func (c Command) Kind() CommandKind { return c.f.kind }

// ServerState returns the state of the server in which a command of
// CommandKindLocal can run, or "" for a command of another kind.
func (c Command) ServerState() string { return c.f.serverState }

// Description returns what the command does.
func (c Command) Description() string { return c.f.description }

// Options returns the common options that the command takes, in the order of
// the list.
func (c Command) Options() []Option {
	var out []Option
	for _, o := range Options() {
		if (o.f.scope == OptionScopeRemote && c.f.kind == CommandKindRemote) || (o.f.scope == OptionScopeLocal && c.f.kind == CommandKindLocal) {
			out = append(out, o)
		}
	}
	return out
}

// Option is one common option of the CLI. Code outside this package can make
// only the zero value, which is not an option.
type Option struct {
	f optionFields
}

type optionFields struct {
	name        string
	env         string
	scope       OptionScope
	kind        OptionKind
	def         string
	hasDef      bool
	defText     string
	description string
}

// Name returns the name of the flag, with the leading "--".
func (o Option) Name() string { return o.f.name }

// Env returns the environment variable that gives the value when the flag is
// not given.
func (o Option) Env() string { return o.f.env }

// Scope returns the kind of the commands that take the option.
func (o Option) Scope() OptionScope { return o.f.scope }

// Kind returns the kind of the value.
func (o Option) Kind() OptionKind { return o.f.kind }

// Default returns the default value as the flag takes it, and whether the
// option has one fixed default value.
func (o Option) Default() (string, bool) { return o.f.def, o.f.hasDef }

// DefaultText returns the default value in words, when it is not one fixed
// value, or "".
func (o Option) DefaultText() string { return o.f.defText }

// Description returns what the option sets.
func (o Option) Description() string { return o.f.description }

// ExitCode is one exit code of the CLI. Code outside this package can make
// only the zero value, which is not an exit code of the list.
type ExitCode struct {
	f exitCodeFields
}

type exitCodeFields struct {
	code    int
	meaning string
}

// Code returns the exit code.
func (e ExitCode) Code() int { return e.f.code }

// Meaning returns when the CLI exits with this code.
func (e ExitCode) Meaning() string { return e.f.meaning }

`)
	b.WriteString("// Commands returns every command, in the order of the list.\nfunc Commands() []Command {\n\treturn []Command{")
	for i, c := range l.commands {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(cliCommandIdent(c.name))
	}
	b.WriteString("}\n}\n\n// Options returns every common option, in the order of the list.\nfunc Options() []Option {\n\treturn []Option{")
	for i, o := range l.options {
		if i > 0 {
			b.WriteString(", ")
		}
		b.WriteString(cliOptionIdent(o.name))
	}
	b.WriteString("}\n}\n\n// The commands, in the order of the list.\nvar (\n")
	for _, c := range l.commands {
		pf("\t%s = Command{f: commandFields{name: %q, words: %s, arguments: %s, kind: %s, serverState: %q, description: %q}}\n",
			cliCommandIdent(c.name), c.name, goStrings(strings.Fields(c.name)), goStrings(c.arguments), cliKindOf(c.kind).ident, c.serverState, c.description)
	}
	b.WriteString(")\n\n// The common options, in the order of the list.\nvar (\n")
	for _, o := range l.options {
		pf("\t%s = Option{f: optionFields{name: %q, env: %q, scope: %s, kind: %s, def: %q, hasDef: %t, defText: %q, description: %q}}\n",
			cliOptionIdent(o.name), o.name, o.env, cliScopeOf(o.scope).ident, cliOptionKindOf(o.kind).ident, o.def, o.def != "", o.defText, o.description)
	}
	b.WriteString(")\n\n// The exit codes that the CLI uses, in the order of the list.\nvar (\n")
	for _, c := range l.exitCodes {
		if c.goRuntime {
			continue
		}
		pf("\tExitCode%d = ExitCode{f: exitCodeFields{code: %d, meaning: %q}}\n", c.code, c.code, c.meaning)
	}
	b.WriteString(")\n")
	src, err := formatGo(l.path, b.Bytes())
	if err != nil {
		return nil, err
	}
	return outputs{path.Join(listGoDir, "cli", "zz_generated.go"): src}, nil
}

// goStrings returns the Go expression of a slice of strings, or "nil".
func goStrings(ss []string) string {
	if len(ss) == 0 {
		return "nil"
	}
	quoted := make([]string, len(ss))
	for i, s := range ss {
		quoted[i] = strconv.Quote(s)
	}
	return "[]string{" + strings.Join(quoted, ", ") + "}"
}
