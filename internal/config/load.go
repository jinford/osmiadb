package config

import (
	"flag"
	"fmt"
	"io"
	"log/slog"
	"reflect"
	"strings"
	"time"

	"github.com/jinford/osmiadb/internal/gen/defs/serverflags"
)

// Load reads the settings from the command-line arguments args, the
// environment, and the configuration file. getenv returns the value of an
// environment variable, and whether it is set. readFile returns the content
// of a file. Load reads only args. It does not call getenv and readFile.
func Load(args []string, getenv func(string) (string, bool), readFile func(string) ([]byte, error)) (Config, error) {
	var c Config
	fs := flag.NewFlagSet("osmia", flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	v := reflect.ValueOf(&c).Elem()
	for i, f := range fields() {
		item, ok := item(f.Tag.Get("flag"))
		if !ok {
			return Config{}, fmt.Errorf("the field %s of the settings has no flag", f.Name)
		}
		if err := define(fs, item, v.Field(i).Addr().Interface()); err != nil {
			return Config{}, err
		}
	}
	if err := fs.Parse(args); err != nil {
		return Config{}, err
	}
	if fs.NArg() > 0 {
		return Config{}, fmt.Errorf("unexpected argument %q; the server takes only flags", fs.Arg(0))
	}
	return c, nil
}

// item returns the flag of the name.
func item(name string) (serverflags.Item, bool) {
	for _, it := range serverflags.All() {
		if it.Name() == name {
			return it, true
		}
	}
	return serverflags.Item{}, false
}

// define defines the flag it in fs. The flag sets the value at p, and p
// starts with the default value of the flag.
func define(fs *flag.FlagSet, it serverflags.Item, p any) error {
	name := strings.TrimPrefix(it.Name(), "--")
	def, _ := it.Default()
	switch p := p.(type) {
	case *string:
		fs.StringVar(p, name, def, it.Description())
	case *bool:
		d, _ := it.DefaultBool()
		fs.BoolVar(p, name, d, it.Description())
	case *time.Duration:
		*p, _ = it.DefaultDuration()
		fs.Var((*durationValue)(p), name, it.Description())
	case *slog.Level:
		if err := p.UnmarshalText([]byte(def)); err != nil {
			return fmt.Errorf("the default value of the flag %s is not a log level: %w", it.Name(), err)
		}
		fs.TextVar(p, name, *p, it.Description())
	case *Secret:
		fs.Var((*secretValue)(p), name, it.Description())
	default:
		return fmt.Errorf("the field of the flag %s has the type %T, which Load cannot set", it.Name(), p)
	}
	return nil
}

// durationValue is a flag value of the kind interval.
type durationValue time.Duration

func (d *durationValue) String() string { return time.Duration(*d).String() }

func (d *durationValue) Set(s string) error {
	v, err := time.ParseDuration(s)
	if err != nil {
		return fmt.Errorf("not an interval: %w", err)
	}
	*d = durationValue(v)
	return nil
}

// secretValue is a flag value of the type Secret. Its String does not show
// the value.
type secretValue Secret

func (s *secretValue) String() string { return redacted }

func (s *secretValue) Set(v string) error {
	*s = secretValue(NewSecret(v))
	return nil
}
