package conformance

import (
	"slices"
	"testing"
)

// A flag that is not a bool takes its value in the form --name value or
// --name=value. The server starts with either form, and the startup line has
// the value.
func TestFlagsTakeAValueInBothForms(t *testing.T) {
	for name, form := range map[string]func(flag, value string) []string{
		"--name value": func(flag, value string) []string { return []string{flag, value} },
		"--name=value": func(flag, value string) []string { return []string{flag + "=" + value} },
	} {
		t.Run(name, func(t *testing.T) {
			addr := freeAddress(t)
			args := slices.Concat([]string{"--in-memory"}, form("--listen", addr), form("--log-level", "debug"))
			lines := configServer(t, args, nil, addr)
			if !slices.ContainsFunc(lines, func(l outputLine) bool {
				settings, _ := l.fields["settings"].(map[string]any)
				return l.fields["event"] == "server_started" && settings["log_level"] == "debug" && settings["listen"] == addr
			}) {
				t.Errorf("no line of server_started with the settings log_level debug and listen %s: %q", addr, lines)
			}
			t.Logf("covers server_flag --listen")
			t.Logf("covers server_flag --log-level")
		})
	}
}

// A bool flag is --name, --name=true, or --name=false. --name alone is true.
// The flag does not take its value as the next argument.
func TestFlagsBoolForms(t *testing.T) {
	for _, flag := range []string{"--in-memory", "--in-memory=true"} {
		t.Run(flag, func(t *testing.T) {
			addr := freeAddress(t)
			lines := configServer(t, []string{flag, "--listen", addr}, nil, addr)
			if !slices.ContainsFunc(lines, func(l outputLine) bool {
				settings, _ := l.fields["settings"].(map[string]any)
				return l.fields["event"] == "server_started" && settings["in_memory"] == true
			}) {
				t.Errorf("no line of server_started with the setting in_memory true: %q", lines)
			}
			t.Logf("covers server_flag --in-memory")
		})
	}
	// --in-memory=false is a valid form. The server does not start, because it
	// has no storage on disk, and the startup line is never written.
	t.Run("--in-memory=false", func(t *testing.T) {
		configRefused(t, []string{"--in-memory=false", "--listen", freeAddress(t)}, nil)
	})
	for _, args := range [][]string{
		{"--in-memory", "true", "--listen"},
		{"--in-memory=True", "--listen"},
		{"--in-memory=", "--listen"},
	} {
		t.Run(args[0]+" "+args[1], func(t *testing.T) {
			configRefused(t, append(args, freeAddress(t)), nil)
		})
	}
}
