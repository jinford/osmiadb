//go:build linux

package conformance

import "testing"

// On a terminal, the end of the input rolls back the open transaction, and
// a failed statement in a transaction rolls it back without ending the run.
func TestSQLInteractiveRollsBackAnOpenTransaction(t *testing.T) {
	parallel(t)
	s := startServer(t)
	sqlCLI(t, s, "", "-c", createAccounts).wantExit(t, 0)
	for name, input := range map[string]string{
		"the end of the input": "BEGIN;\nINSERT INTO accounts (id, owner) VALUES (1, 'x');\n" + endOfInput,
		"a failure":            "BEGIN;\nINSERT INTO accounts (id, owner) VALUES (1, 'x');\nSELECT nope FROM accounts;\nCOMMIT;\n" + endOfInput,
	} {
		t.Run(name, func(t *testing.T) {
			r := runOnTerminal(t, []string{"sql", "--addr", s.addr}, input, false)
			r.wantExit(t, 0)
			after := sqlCLI(t, s, "", "-c", cliSelectRows)
			after.wantExit(t, 0)
			if got := ownerRecords(t, after); len(got) != 0 {
				t.Errorf("the rolled back transaction left the owners %v", got)
			}
		})
	}
}
