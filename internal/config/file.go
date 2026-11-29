package config

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"github.com/pelletier/go-toml/v2"
	"github.com/pelletier/go-toml/v2/unstable"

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
		return nil, syntaxError(b, err)
	}
	lines := keyLines(b)
	keys := make([]string, 0, len(doc))
	for k := range doc {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	var out []assignment
	for _, k := range keys {
		it, ok := setting(k)
		if !ok {
			// The key can be any text, such as a value written in the wrong
			// place, so only its line goes out.
			return nil, fmt.Errorf("the key at line %d of the configuration file is not a setting; a key is the name of a flag without --", lines[k])
		}
		where := "the key " + k + " of the configuration file"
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

// setting returns the flag whose key in the configuration file is k.
func setting(k string) (serverflags.Item, bool) {
	if strings.HasPrefix(k, "-") {
		return serverflags.Item{}, false
	}
	return item("--" + k)
}

// syntaxError returns the error for the configuration file b, which is not
// valid TOML. The error of the parser quotes characters of the file, which
// can be a secret, so only the position, and the key of the line when it is
// a setting, go out.
func syntaxError(b []byte, err error) error {
	de, ok := errors.AsType[*toml.DecodeError](err)
	if !ok {
		return errors.New("the configuration file is not valid TOML")
	}
	line, col := de.Position()
	if k, ok := lineKey(b, line); ok {
		return fmt.Errorf("the configuration file is not valid TOML at line %d, column %d, in the key %s", line, col, k)
	}
	return fmt.Errorf("the configuration file is not valid TOML at line %d, column %d", line, col)
}

// lineKey returns the key before "=" on the line n of b, counted from 1, and
// whether it is the key of a setting.
func lineKey(b []byte, n int) (string, bool) {
	lines := strings.Split(string(b), "\n")
	if n < 1 || n > len(lines) {
		return "", false
	}
	k, _, ok := strings.Cut(lines[n-1], "=")
	if !ok {
		return "", false
	}
	k = strings.TrimSpace(k)
	if _, ok := setting(k); !ok {
		return "", false
	}
	return k, true
}

// keyLines returns the line of the first appearance of each top-level key
// of the configuration file b, which must be valid TOML. For a table, the
// key is the first part of the name of the table.
func keyLines(b []byte) map[string]int {
	lines := map[string]int{}
	var p unstable.Parser
	p.Reset(b)
	for p.NextExpression() {
		e := p.Expression()
		if e.Kind != unstable.KeyValue && e.Kind != unstable.Table && e.Kind != unstable.ArrayTable {
			continue
		}
		it := e.Key()
		if !it.Next() {
			continue
		}
		k := it.Node()
		if _, ok := lines[string(k.Data)]; !ok {
			lines[string(k.Data)] = p.Shape(k.Raw).Start.Line
		}
	}
	return lines
}
