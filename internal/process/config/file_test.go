package config

import (
	"strings"
	"testing"
)

// marker is a secret value. No character of it may appear in an error.
const marker = "QZXJ"

func TestFileErrorsShowOnlyThePosition(t *testing.T) {
	cases := map[string]struct {
		file string
		want string
	}{
		"bare value of a known key":   {"in-memory = true\nadmin-token = " + marker + "\n", "line 2, column 15, in the key admin-token"},
		"bare value of unknown key":   {"admin_token = " + marker + "\n", "line 1, column 15"},
		"unterminated string":         {"admin-token = \"" + marker + "\n", "line 1"},
		"unknown key":                 {"in-memory = true\n\n" + marker + " = \"x\"\n", "the key at line 3 "},
		"unknown table":               {"in-memory = true\n[" + marker + "]\nx = 1\n", "the key at line 2 "},
		"key with dashes":             {"\"--" + marker + "\" = true\n", "the key at line 1 "},
		"invalid value of known key":  {"admin-token = 1" + marker + "\n", "line 1"},
		"multi-line value at the end": {"admin-token = '''" + marker, "line 1"},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := readConfigFile("f", func(string) ([]byte, error) { return []byte(tc.file), nil })
			if err == nil {
				t.Fatal("readConfigFile returned no error")
			}
			if strings.ContainsAny(err.Error(), marker) {
				t.Errorf("the error shows a character of the value: %v", err)
			}
			if !strings.Contains(err.Error(), tc.want) {
				t.Errorf("the error is %q, want it to contain %q", err, tc.want)
			}
		})
	}
}

func TestUnknownFlagShowsOnlyThePosition(t *testing.T) {
	_, err := Load([]string{"--in-memory", "--" + marker}, noEnv, nil)
	if err == nil || strings.ContainsAny(err.Error(), marker) || !strings.Contains(err.Error(), "position 2") {
		t.Errorf("Load = %v, want an error with the position and no character of the argument", err)
	}
}
