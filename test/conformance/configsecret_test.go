package conformance

import (
	"fmt"
	"strings"
	"testing"
)

// A configuration file that is not valid TOML at the value of a secret makes
// the server not start. No character of the value appears in the output: the
// error gives only the position, and the key when it is a setting.
func TestConfigSyntaxErrorDoesNotShowTheValue(t *testing.T) {
	parallel(t)
	// The characters of the marker do not appear in any other output. The
	// parser names a character by its first byte, so they are ASCII.
	const marker = "~^|"
	for name, content := range map[string]string{
		"bare value of a known key":   "in-memory = true\nadmin-token = " + marker + "\n",
		"bare value of unknown key":   "in-memory = true\nadmin_token = " + marker + "\n",
		"unterminated string":         "in-memory = true\nadmin-token = \"" + marker + "\n",
		"value after a valid string":  "in-memory = true\nadmin-token = \"x\"" + marker + "\n",
		"unknown key from the marker": "in-memory = true\n" + marker + " = \"x\"\n",
	} {
		t.Run(name, func(t *testing.T) {
			path := configFile(t, content)
			p := startOsmia(t, []string{"--config", path, "--listen", listenAnyPort}, nil)
			if code := p.wait(t); code != 2 {
				t.Errorf("osmia exited with %d, want 2", code)
			}
			lines := append(p.stdoutLines(), p.stderrLines()...)
			var failed bool
			for _, l := range lines {
				if l.fields["event"] == "startup_failed" {
					failed = true
				}
				for _, r := range marker {
					if strings.ContainsRune(l.text, r) || strings.Contains(l.text, fmt.Sprintf("U+%04X", r)) {
						t.Errorf("the output shows the character %q of the value: %s", r, l.text)
					}
				}
			}
			if !failed {
				t.Errorf("no log line of startup_failed: %q", lines)
			}
		})
	}
	t.Logf("covers event startup_failed")
	t.Logf("covers server_exit_code 2")
	t.Logf("covers server_flag --config")
}
