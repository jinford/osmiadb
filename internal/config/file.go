package config

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"

	"github.com/jinford/osmiadb/internal/gen/defs/serverflags"
)

// readConfigFile reads the TOML configuration file at path. The key of a
// setting is the name of its flag without "--". A setting of the kind bool
// is a TOML boolean, and every other setting is a TOML string. An unknown
// key, the key config, and a value of another type are errors.
func readConfigFile(path string, readFile func(string) ([]byte, error)) ([]assignment, error) {
	b, err := readFile(path)
	if err != nil {
		return nil, fmt.Errorf("read the configuration file: %w", err)
	}
	var doc map[string]any
	if err := toml.Unmarshal(b, &doc); err != nil {
		// The context of a DecodeError quotes the file, which can hold a
		// secret. Only the position and the short message go out.
		if de, ok := errors.AsType[*toml.DecodeError](err); ok {
			line, col := de.Position()
			return nil, fmt.Errorf("the configuration file is not valid TOML at line %d, column %d: %s", line, col, de.Error())
		}
		return nil, errors.New("the configuration file is not valid TOML")
	}
	keys := make([]string, 0, len(doc))
	for k := range doc {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var out []assignment
	for _, k := range keys {
		where := "the key " + strconv.Quote(k) + " of the configuration file"
		it, ok := item("--" + k)
		if !ok || strings.HasPrefix(k, "-") {
			return nil, fmt.Errorf("%s is not a setting", where)
		}
		if it == serverflags.Config {
			return nil, fmt.Errorf("%s is not allowed; set --config with the flag or with %s", where, envName(it))
		}
		var value string
		switch v := doc[k].(type) {
		case bool:
			if it.Kind() != serverflags.KindBool {
				return nil, fmt.Errorf("%s is a TOML boolean, and %s takes a TOML string", where, it.Name())
			}
			value = strconv.FormatBool(v)
		case string:
			if it.Kind() == serverflags.KindBool {
				return nil, fmt.Errorf("%s is a TOML string, and %s takes a TOML boolean", where, it.Name())
			}
			value = v
		default:
			want := "a TOML string"
			if it.Kind() == serverflags.KindBool {
				want = "a TOML boolean"
			}
			return nil, fmt.Errorf("%s has a value of the type %T, and %s takes %s", where, v, it.Name(), want)
		}
		out = append(out, assignment{item: it, where: where, value: value})
	}
	return out, nil
}
