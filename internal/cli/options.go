package cli

import (
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"

	clidefs "github.com/osmiadb/osmia/internal/gen/defs/cli"
)

// usageError is an error in the command line or the settings. The command
// exits with the exit code of such errors.
type usageError struct{ msg string }

func (e *usageError) Error() string { return e.msg }

func usagef(format string, args ...any) error {
	return &usageError{msg: fmt.Sprintf(format, args...)}
}

// builtOptions are the common options that the commands take. A command
// refuses to start when one of the other common options is given, with a
// flag or with its environment variable.
var builtOptions = []clidefs.Option{clidefs.OptionAddr, clidefs.OptionTenant, clidefs.OptionTag, clidefs.OptionFormat}

// Output formats of the option --format.
const (
	formatTable = "table"
	formatJSON  = "json"
)

// remoteOptions are the values of the common options of a remote command.
type remoteOptions struct {
	addr   string
	tenant string
	tag    string
	format string
}

// commandFlag is a flag that one command takes, besides the common options.
// It has no environment variable.
type commandFlag struct {
	name  string // with the leading "-" or "--"
	value *string
	set   *bool
}

// errHelp is returned by parseRemote when the arguments ask for help.
var errHelp = errors.New("help")

// parseRemote reads the arguments of a remote command: its own flags, and
// the common options of the command, from the flags and then from the
// environment. It takes no argument that is not a flag. stdoutTerminal
// decides the default of --format.
func parseRemote(cmd clidefs.Command, args []string, own []commandFlag, lookupEnv func(string) (string, bool), stdoutTerminal bool) (remoteOptions, error) {
	options := cmd.Options()
	given := map[string]string{}
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if arg == "--help" || arg == "-h" {
			return remoteOptions{}, errHelp
		}
		name, value, hasValue := strings.Cut(arg, "=")
		if f := findFlag(own, name); f != nil {
			if *f.set {
				return remoteOptions{}, usagef("the flag %s is given more than once", f.name)
			}
			if !hasValue {
				if i+1 >= len(args) {
					return remoteOptions{}, usagef("the flag %s needs a value", f.name)
				}
				i++
				value = args[i]
			}
			*f.value, *f.set = value, true
			continue
		}
		o, ok := findOption(options, name)
		if !ok {
			if strings.HasPrefix(arg, "-") {
				return remoteOptions{}, usagef("osmia %s has no flag %s", cmd.Name(), name)
			}
			return remoteOptions{}, usagef("osmia %s takes no argument that is not a flag, but got %q", cmd.Name(), arg)
		}
		if _, dup := given[o.Name()]; dup {
			return remoteOptions{}, usagef("the flag %s is given more than once", o.Name())
		}
		switch {
		case o.Kind() == clidefs.OptionKindBool && !hasValue:
			value = "true"
		case !hasValue:
			if i+1 >= len(args) {
				return remoteOptions{}, usagef("the flag %s needs a value", o.Name())
			}
			i++
			value = args[i]
		}
		given[o.Name()] = value
	}
	values := map[string]string{}
	for _, o := range options {
		v, ok := given[o.Name()]
		source := "the flag " + o.Name()
		if !ok {
			v, ok = lookupEnv(o.Env())
			source = "the environment variable " + o.Env()
		}
		if !ok {
			continue
		}
		if !isBuilt(o) {
			if _, flag := given[o.Name()]; flag {
				return remoteOptions{}, usagef("the flag %s is not implemented", o.Name())
			}
			return remoteOptions{}, usagef("%s sets %s, which is not implemented", source, o.Name())
		}
		if err := checkValue(o, v); err != nil {
			return remoteOptions{}, usagef("%s: %v", source, err)
		}
		values[o.Name()] = v
	}
	opts := remoteOptions{
		addr:   valueOr(values, clidefs.OptionAddr),
		tenant: values[clidefs.OptionTenant.Name()],
		tag:    values[clidefs.OptionTag.Name()],
		format: values[clidefs.OptionFormat.Name()],
	}
	if _, ok := values[clidefs.OptionFormat.Name()]; !ok {
		opts.format = formatJSON
		if stdoutTerminal {
			opts.format = formatTable
		}
	}
	return opts, nil
}

// findFlag returns the flag of own with the name, or nil.
func findFlag(own []commandFlag, name string) *commandFlag {
	for i := range own {
		if own[i].name == name {
			return &own[i]
		}
	}
	return nil
}

// findOption returns the option of options with the name.
func findOption(options []clidefs.Option, name string) (clidefs.Option, bool) {
	for _, o := range options {
		if o.Name() == name {
			return o, true
		}
	}
	return clidefs.Option{}, false
}

func isBuilt(o clidefs.Option) bool {
	for _, b := range builtOptions {
		if b == o {
			return true
		}
	}
	return false
}

// valueOr returns the value of the option o, or its default value.
func valueOr(values map[string]string, o clidefs.Option) string {
	if v, ok := values[o.Name()]; ok {
		return v
	}
	v, _ := o.Default()
	return v
}

// checkValue checks a value of the option o.
func checkValue(o clidefs.Option, v string) error {
	switch {
	case o == clidefs.OptionAddr:
		return checkAddr(v)
	case o == clidefs.OptionFormat:
		if v != formatTable && v != formatJSON {
			return fmt.Errorf("the format %q is not %q or %q", v, formatTable, formatJSON)
		}
	case o.Kind() == clidefs.OptionKindBool:
		if _, err := strconv.ParseBool(v); err != nil || (v != "true" && v != "false") {
			return fmt.Errorf("%s takes \"true\" or \"false\"", o.Name())
		}
	}
	return nil
}

// checkAddr checks the address of the server. The CLI connects without TLS,
// so it connects only to localhost or a loopback address.
func checkAddr(v string) error {
	host, port, err := net.SplitHostPort(v)
	if err != nil {
		return fmt.Errorf("the address %q is not a host and a port", v)
	}
	if n, err := strconv.ParseUint(port, 10, 16); err != nil || n == 0 {
		return fmt.Errorf("the port of the address %q is not from 1 to 65535", v)
	}
	if host == "localhost" {
		return nil
	}
	ip, err := netip.ParseAddr(host)
	if err != nil || !ip.IsLoopback() {
		return errors.New("the address " + strconv.Quote(v) + " is not localhost or a loopback address, and a connection to another address needs TLS, which is not implemented")
	}
	return nil
}
