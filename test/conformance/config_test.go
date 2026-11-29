package conformance

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
)

// configServer starts osmia with args and env, and waits until addr accepts
// connections. It then stops the server, and returns the log lines. It fails
// the test when the server does not exit with 0, or when no line of
// server_started gives addr.
func configServer(t *testing.T, args, env []string, addr string) []outputLine {
	t.Helper()
	s := &osmiaServer{addr: addr, p: startOsmia(t, args, env)}
	s.waitForPort(t)
	if code := s.stop(t); code != 0 {
		t.Fatalf("osmia exited with %d after SIGTERM, want 0", code)
	}
	lines := s.p.logLines()
	if !slices.ContainsFunc(lines, func(l outputLine) bool {
		return l.fields["event"] == "server_started" && l.fields["address"] == addr
	}) {
		t.Fatalf("no log line of server_started with the address %s: %q", addr, lines)
	}
	t.Logf("covers event server_started")
	t.Logf("covers server_exit_code 0")
	return lines
}

// configRefused starts osmia with args and env, and checks that it does not
// start: it exits with 2, it writes no line of server_started, and its last
// log line is startup_failed with an error.
func configRefused(t *testing.T, args, env []string) {
	t.Helper()
	p := startOsmia(t, args, env)
	if code := p.wait(t); code != 2 {
		t.Errorf("osmia %q with %q exited with %d, want 2", args, env, code)
	}
	lines := p.logLines()
	if slices.ContainsFunc(lines, func(l outputLine) bool { return l.fields["event"] == "server_started" }) {
		t.Errorf("osmia %q with %q wrote server_started: %q", args, env, lines)
	}
	if slices.ContainsFunc(lines, func(l outputLine) bool { return l.fields["level"] == "warn" }) {
		t.Errorf("osmia %q with %q wrote a warning: %q", args, env, lines)
	}
	if len(lines) == 0 {
		t.Fatalf("osmia %q with %q wrote no log line", args, env)
	}
	last := lines[len(lines)-1].fields
	if e, _ := last["error"].(string); last["event"] != "startup_failed" || e == "" {
		t.Errorf("the last log line of osmia %q with %q is not startup_failed with an error: %q", args, env, lines)
	}
	t.Logf("covers event startup_failed")
	t.Logf("covers server_exit_code 2")
}

// configFile writes content to a new TOML file, and returns its path.
func configFile(t *testing.T, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "osmia.toml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write the configuration file: %v", err)
	}
	return path
}

// The release binary is named osmia, and with no --listen it listens on
// 127.0.0.1:7600.
func TestConfigDefaultListenAddress(t *testing.T) {
	configServer(t, []string{"--in-memory"}, nil, "127.0.0.1:7600")
	t.Logf("covers server_flag --listen")
	t.Logf("covers server_flag --in-memory")
}

// With no arguments, osmia starts the server. The environment variables
// OSMIA_<FLAG> give the settings.
func TestConfigNoArgumentsStartsTheServer(t *testing.T) {
	addr := freeAddress(t)
	configServer(t, nil, []string{"OSMIA_IN_MEMORY=true", "OSMIA_LISTEN=" + addr}, addr)
	t.Logf("covers server_flag --listen")
	t.Logf("covers server_flag --in-memory")
}

// A flag beats its environment variable, and the environment variable beats
// the configuration file. The flag --config and the variable OSMIA_CONFIG
// both name the file.
func TestConfigOrderOfPrecedence(t *testing.T) {
	fileAddr, envAddr, flagAddr := freeAddress(t), freeAddress(t), freeAddress(t)
	file := configFile(t, "in-memory = true\nlisten = \""+fileAddr+"\"\n")
	other := configFile(t, "in-memory = true\nlisten = \""+envAddr+"\"\n")
	cases := []struct {
		name string
		args []string
		env  []string
		want string
	}{
		{"file by flag", []string{"--config", file}, nil, fileAddr},
		{"file by variable", nil, []string{"OSMIA_CONFIG=" + file}, fileAddr},
		{"flag config beats variable", []string{"--config", file}, []string{"OSMIA_CONFIG=" + other}, fileAddr},
		{"variable beats file", []string{"--config", file}, []string{"OSMIA_LISTEN=" + envAddr}, envAddr},
		{"flag beats variable and file", []string{"--config", file, "--listen", flagAddr}, []string{"OSMIA_LISTEN=" + envAddr}, flagAddr},
		{"flag form with equals", []string{"--config=" + file, "--listen=" + flagAddr}, nil, flagAddr},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			configServer(t, tc.args, tc.env, tc.want)
		})
	}
	t.Logf("covers server_flag --config")
	t.Logf("covers server_flag --listen")
	t.Logf("covers server_flag --in-memory")
}

// The configuration file is TOML. Its keys are the names of the flags
// without "--", a bool is a TOML boolean, and every other value is a TOML
// string. An unknown key, the key config, and a value of another type make
// the server not start.
func TestConfigFileRefusesWhatItDoesNotDefine(t *testing.T) {
	addr := freeAddress(t)
	cases := map[string]string{
		"unknown key":           "in-memory = true\nno-such-key = \"x\"\n",
		"key with underscores":  "in_memory = true\n",
		"key with dashes":       "\"--in-memory\" = true\n",
		"key config":            "in-memory = true\nconfig = \"other.toml\"\n",
		"string for a bool":     "in-memory = \"true\"\n",
		"bool for a string":     "in-memory = true\nlisten = true\n",
		"integer for a string":  "in-memory = true\nlog-level = 1\n",
		"table":                 "[in-memory]\nvalue = true\n",
		"not TOML":              "in-memory = \n",
		"duplicate key":         "in-memory = true\nin-memory = true\n",
		"invalid value in file": "in-memory = true\nlog-level = \"loud\"\n",
	}
	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			configRefused(t, []string{"--config", configFile(t, content), "--listen", addr}, nil)
		})
	}
	t.Run("missing file", func(t *testing.T) {
		configRefused(t, []string{"--in-memory", "--listen", addr, "--config", filepath.Join(t.TempDir(), "none.toml")}, nil)
	})
	t.Run("empty path", func(t *testing.T) {
		configRefused(t, []string{"--in-memory", "--listen", addr, "--config="}, nil)
	})
	t.Logf("covers server_flag --config")
}

// An empty environment variable sets the empty value, which is an error for
// a flag that needs a value. A bool variable takes only true and false.
func TestConfigEnvironmentValues(t *testing.T) {
	addr := freeAddress(t)
	cases := map[string][]string{
		"empty listen":    {"OSMIA_IN_MEMORY=true", "OSMIA_LISTEN="},
		"empty log level": {"OSMIA_IN_MEMORY=true", "OSMIA_LISTEN=" + addr, "OSMIA_LOG_LEVEL="},
		"empty config":    {"OSMIA_IN_MEMORY=true", "OSMIA_LISTEN=" + addr, "OSMIA_CONFIG="},
		"empty bool":      {"OSMIA_IN_MEMORY=", "OSMIA_LISTEN=" + addr},
		"bool 1":          {"OSMIA_IN_MEMORY=1", "OSMIA_LISTEN=" + addr},
		"bool yes":        {"OSMIA_IN_MEMORY=yes", "OSMIA_LISTEN=" + addr},
		"bool TRUE":       {"OSMIA_IN_MEMORY=TRUE", "OSMIA_LISTEN=" + addr},
	}
	for name, env := range cases {
		t.Run(name, func(t *testing.T) {
			configRefused(t, nil, env)
		})
	}
	// The flag overrides the variable, and the variable is still checked.
	t.Run("overridden by a flag", func(t *testing.T) {
		configRefused(t, []string{"--in-memory", "--listen", addr}, []string{"OSMIA_IN_MEMORY=yes"})
	})
	t.Logf("covers server_flag --in-memory")
	t.Logf("covers server_flag --listen")
	t.Logf("covers server_flag --log-level")
	t.Logf("covers server_flag --config")
}

// The server takes only the flags in its list, and only in the form --name.
func TestConfigRefusesUnknownArguments(t *testing.T) {
	addr := freeAddress(t)
	base := []string{"--in-memory", "--listen", addr}
	for _, extra := range [][]string{
		{"--no-such-flag"},
		{"--no-such-flag=x"},
		{"-listen", addr},
		{"serve"},
		{"--"},
		{"--log-level"},
		{"--in-memory=yes"},
		{"--listen", addr},
	} {
		t.Run(extra[0], func(t *testing.T) {
			configRefused(t, append(slices.Clone(base), extra...), nil)
		})
	}
}

// A setting that is out of range or not valid makes the server not start.
// The server does not change the value and start with a warning.
func TestConfigRefusesInvalidValues(t *testing.T) {
	for name, args := range map[string][]string{
		"port out of range":  {"--listen", "127.0.0.1:70000"},
		"negative port":      {"--listen", "127.0.0.1:-1"},
		"no port":            {"--listen", "127.0.0.1"},
		"host name":          {"--listen", "localhost:7600"},
		"log level":          {"--log-level", "loud"},
		"log level in upper": {"--log-level", "INFO"},
		"log level offset":   {"--log-level", "info+2"},
		"bool":               {"--in-memory=1"},
		"empty":              {"--listen="},
	} {
		t.Run(name, func(t *testing.T) {
			configRefused(t, append([]string{"--in-memory"}, args...), nil)
		})
	}
	t.Logf("covers server_flag --listen")
	t.Logf("covers server_flag --log-level")
	t.Logf("covers server_flag --in-memory")
}

// The server does not implement authentication, so it does not listen on an
// address other than a loopback address.
func TestConfigRefusesAnAddressOtherThanLoopback(t *testing.T) {
	for _, addr := range []string{"0.0.0.0:7600", "[::]:7600", ":7600", "192.0.2.1:7600"} {
		t.Run(addr, func(t *testing.T) {
			configRefused(t, []string{"--in-memory", "--listen", addr}, nil)
		})
	}
	t.Logf("covers server_flag --listen")
}

// A setting of a feature that the server does not implement makes the server
// not start, from each of the three sources. The server never ignores it.
func TestConfigRefusesUnimplementedFeatures(t *testing.T) {
	addr := freeAddress(t)
	base := []string{"--in-memory", "--listen", addr}
	flags := map[string]string{
		"--data-dir":         "./data",
		"--tls-cert":         "cert.pem",
		"--tls-key":          "key.pem",
		"--insecure":         "false",
		"--auth":             "false",
		"--admin-token":      "token",
		"--backup-url":       "s3://bucket/path",
		"--backup-retention": "14 days",
		"--node-id":          "n1",
		"--raft-listen":      "127.0.0.1:7601",
		"--raft-advertise":   "127.0.0.1:7601",
		"--raft-peers":       "n1=127.0.0.1:7601",
		"--raft-ca":          "ca.pem",
	}
	for name, value := range flags {
		t.Run(name, func(t *testing.T) {
			configRefused(t, append(slices.Clone(base), name+"="+value), nil)
			t.Logf("covers server_flag %s", name)
		})
	}
	t.Run("bool flag alone", func(t *testing.T) {
		configRefused(t, append(slices.Clone(base), "--auth"), nil)
	})
	t.Run("environment variable", func(t *testing.T) {
		configRefused(t, base, []string{"OSMIA_DATA_DIR=./data"})
	})
	t.Run("configuration file", func(t *testing.T) {
		configRefused(t, append(slices.Clone(base), "--config", configFile(t, "auth = false\n")), nil)
	})
}
