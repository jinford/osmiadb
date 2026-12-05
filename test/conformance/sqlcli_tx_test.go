package conformance

import (
	"slices"
	"testing"
)

// BEGIN, COMMIT, and ROLLBACK in a script run an interactive transaction.
// COMMIT makes its writes visible, and ROLLBACK discards them. A statement in
// the transaction returns its rows.
func TestSQLScriptRunsInteractiveTransactions(t *testing.T) {
	parallel(t)
	s := startServer(t)
	sqlCLI(t, s, "", "-c", createAccounts).wantExit(t, 0)
	r := sqlCLI(t, s, "", "-c", "BEGIN; INSERT INTO accounts (id, owner) VALUES (1, 'kept'); SELECT id, owner FROM accounts; COMMIT;"+
		"BEGIN; INSERT INTO accounts (id, owner) VALUES (2, 'discarded'); ROLLBACK;")
	r.wantExit(t, 0)
	if got, want := ownerRecords(t, r), []any{"kept"}; !slices.Equal(got, want) {
		t.Errorf("the SELECT in the transaction returned the owners %v, want %v", got, want)
	}
	after := sqlCLI(t, s, "", "-c", cliSelectRows)
	after.wantExit(t, 0)
	if got, want := ownerRecords(t, after), []any{"kept"}; !slices.Equal(got, want) {
		t.Errorf("after the transactions, the owners are %v, want %v", got, want)
	}
}

// A script that fails in a transaction, or that ends in one, exits with 1,
// and the transaction is rolled back.
func TestSQLScriptRollsBackAnOpenTransaction(t *testing.T) {
	parallel(t)
	s := startServer(t)
	sqlCLI(t, s, "", "-c", createAccounts).wantExit(t, 0)
	for name, script := range map[string]string{
		"a failure":          "BEGIN; INSERT INTO accounts (id, owner) VALUES (1, 'x'); SELECT nope FROM accounts; COMMIT;",
		"DDL in transaction": "BEGIN; INSERT INTO accounts (id, owner) VALUES (1, 'x'); CREATE TABLE other (id INT64, PRIMARY KEY (id)); COMMIT;",
		"the end":            "BEGIN; INSERT INTO accounts (id, owner) VALUES (1, 'x');",
		"a BEGIN in a BEGIN": "BEGIN; INSERT INTO accounts (id, owner) VALUES (1, 'x'); BEGIN; COMMIT;",
	} {
		t.Run(name, func(t *testing.T) {
			r := sqlCLI(t, s, "", "-c", script)
			r.wantExit(t, 1)
			if r.stderr == "" {
				t.Error("osmia sql wrote no error to the standard error")
			}
			after := sqlCLI(t, s, "", "-c", cliSelectRows)
			after.wantExit(t, 0)
			if got := ownerRecords(t, after); len(got) != 0 {
				t.Errorf("the rolled back transaction left the owners %v", got)
			}
		})
	}
}

// BEGIN FOR TENANT runs the transaction with the tenant ID, and --tenant
// gives the tenant ID of a BEGIN without one.
func TestSQLBeginForTenant(t *testing.T) {
	parallel(t)
	s := startServer(t)
	sqlCLI(t, s, "", "-c", createInvoices).wantExit(t, 0)
	sqlCLI(t, s, "", "-c", "BEGIN FOR TENANT 'tenant_1'; INSERT INTO invoices (id, amount) VALUES (1, 10); COMMIT;").wantExit(t, 0)
	sqlCLI(t, s, "", "--tenant", "tenant_2", "-c", "BEGIN; INSERT INTO invoices (id, amount) VALUES (2, 20); COMMIT;").wantExit(t, 0)
	r := sqlCLI(t, s, "", "-c", "SELECT tenant_id, id FROM invoices ORDER BY id")
	r.wantExit(t, 0)
	var tenants []any
	for _, rec := range r.jsonRecords(t) {
		if v, ok := rec["tenant_id"]; ok {
			tenants = append(tenants, v)
		}
	}
	if want := []any{"tenant_1", "tenant_2"}; !slices.Equal(tenants, want) {
		t.Errorf("the tenant IDs of the rows are %v, want %v", tenants, want)
	}
}
