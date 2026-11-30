package conformance

import (
	"slices"
	"testing"
)

// A flag that is not a bool takes its value in the form --name value or
// --name=value. The server starts with either form, and the startup line has
// the value.
func TestFlagsTakeAValueInBothForms(t *testing.T) {
	parallel(t)
	for name, form := range map[string]func(flag, value string) []string{
		"--name value": func(flag, value string) []string { return []string{flag, value} },
		"--name=value": func(flag, value string) []string { return []string{flag + "=" + value} },
	} {
		t.Run(name, func(t *testing.T) {
			args := slices.Concat([]string{"--in-memory"}, form("--listen", listenAnyPort), form("--log-level", "debug"))
			lines := configServer(t, args, nil, listenAnyPort)
			if !slices.ContainsFunc(lines, func(l outputLine) bool {
				settings, _ := l.fields["settings"].(map[string]any)
				return l.fields["event"] == "server_started" && settings["log_level"] == "debug" && settings["listen"] == listenAnyPort
			}) {
				t.Errorf("no line of server_started with the settings log_level debug and listen %s: %q", listenAnyPort, lines)
			}
			t.Logf("covers server_flag --listen")
			t.Logf("covers server_flag --log-level")
		})
	}
}

// A bool flag is --name, --name=true, or --name=false. --name alone is true.
// The flag does not take its value as the next argument.
func TestFlagsBoolForms(t *testing.T) {
	parallel(t)
	for flag, want := range map[string]bool{"--in-memory": true, "--in-memory=true": true, "--in-memory=false": false} {
		t.Run(flag, func(t *testing.T) {
			lines := configServer(t, []string{flag, "--listen", listenAnyPort}, nil, listenAnyPort)
			if !slices.ContainsFunc(lines, func(l outputLine) bool {
				settings, _ := l.fields["settings"].(map[string]any)
				return l.fields["event"] == "server_started" && settings["in_memory"] == want
			}) {
				t.Errorf("no line of server_started with the setting in_memory %t: %q", want, lines)
			}
			t.Logf("covers server_flag --in-memory")
		})
	}
	for _, args := range [][]string{
		{"--in-memory", "true", "--listen"},
		{"--in-memory=True", "--listen"},
		{"--in-memory=", "--listen"},
	} {
		t.Run(args[0]+" "+args[1], func(t *testing.T) {
			configRefused(t, append(args, listenAnyPort), nil)
		})
	}
}
