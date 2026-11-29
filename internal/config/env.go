package config

import (
	"strings"

	"github.com/jinford/osmiadb/internal/gen/defs/serverflags"
)

// envPrefix is the prefix of the environment variable of each flag.
const envPrefix = "OSMIA_"

// envName returns the name of the environment variable of the flag it. It
// is the name of the flag without "--", in upper case, with "_" for "-",
// after OSMIA_.
func envName(it serverflags.Item) string {
	return envPrefix + strings.ToUpper(settingKey(it.Name()))
}

// readEnv returns the settings that the environment variables set. An empty
// variable sets the empty value.
func readEnv(getenv func(string) (string, bool)) []assignment {
	var out []assignment
	for _, it := range serverflags.All() {
		name := envName(it)
		if v, ok := getenv(name); ok {
			out = append(out, assignment{item: it, where: "the environment variable " + name, value: v})
		}
	}
	return out
}
