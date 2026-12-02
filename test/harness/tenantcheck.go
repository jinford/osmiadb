package harness

import (
	"bytes"
	"fmt"
	"maps"
	"slices"

	"github.com/osmiadb/osmia/internal/format/keyspace"
	"github.com/osmiadb/osmia/internal/format/logentry"
	"github.com/osmiadb/osmia/internal/gen/defs/keys"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/tenant"
)

// The checks of the tenants run on the history and the committed entries of
// a run on a server, as a part of CheckTransactions. They look only at what
// the server did: the keys that an entry writes, and the rows that a read
// returns. A row of a table with a tenant column has the tenant ID of its
// tenant column, which the key of the row also holds.

// checkTenantWrites checks TN-1 on the committed entry at lsn with the
// changes ch, of the batch of operation i. In a batch with a tenant ID, each
// row of a table with a tenant column that the entry writes or deletes is a
// row of that tenant, and the ranges that the entry deletes remove no row of
// another tenant from the state before the entry.
func (c *txChecker) checkTenantWrites(lsn logentry.LSN, i int, ch *entryChanges) {
	op := c.ops[i]
	tn := op.Request.Tenant
	if tn == "" {
		return
	}
	report := func(what string, others []string) {
		if len(others) > 0 {
			c.add("TN-1", "the committed entry at LSN %d of the batch of operation %d with the tenant %s %s %d rows of other tenants, such as %s", lsn, op.ID, tn, what, len(others), others[0])
		}
	}
	var others []string
	for _, key := range slices.Sorted(maps.Keys(ch.puts)) {
		if id, ok := keyTenant(ch.rowTables[key], key); ok && id != tn {
			others = append(others, describeTenantRow(key, id))
		}
	}
	report("writes", others)
	others = nil
	for _, key := range ch.deletes {
		if !bytes.HasPrefix(key, keys.TableRow.Tag()) {
			continue
		}
		t := c.rowTableOf(ch, key)
		if id, ok := keyTenant(t, string(key)); ok && id != tn {
			others = append(others, describeTenantRow(string(key), id))
		}
	}
	report("deletes", others)
	others = nil
	for _, r := range ch.ranges {
		span := keyspace.Span{Start: r.Lower, End: r.Upper}
		for _, id := range slices.Sorted(maps.Keys(c.model.rows)) {
			for _, key := range slices.Sorted(maps.Keys(c.model.rows[id])) {
				if !span.Contains([]byte(key)) {
					continue
				}
				if kt, ok := keyTenant(c.model.tables[id], key); ok && kt != tn {
					others = append(others, describeTenantRow(key, kt))
				}
			}
		}
	}
	report("deletes with its ranges", others)
}

// rowTableOf returns the definition of the table of the row whose key is
// key, from the changes ch or from the model, or nil when neither has it.
func (c *txChecker) rowTableOf(ch *entryChanges, key []byte) *catalog.Table {
	id, err := rowTable(key)
	if err != nil {
		return nil
	}
	if t, ok := ch.tables[id]; ok {
		return t
	}
	return c.model.tables[id]
}

// keyTenant returns the tenant ID of the key of a row of t. ok is false when
// t is nil, when t has no tenant column, or when the key does not decode,
// which the check of the state reports.
func keyTenant(t *catalog.Table, key string) (id string, ok bool) {
	if t == nil || !t.HasTenant() {
		return "", false
	}
	_, kt, _, err := keyspace.DecodeTableRowPrefix([]byte(key), true)
	if err != nil {
		return "", false
	}
	return kt.ID()
}

// describeTenantRow returns the row whose key is key, of the tenant tn, in a
// form for a message.
func describeTenantRow(key, tn string) string {
	return fmt.Sprintf("the row %x of the tenant %s", key, tn)
}

// checkTenantReads checks TN-1 on the reads of the operations with a tenant
// ID that succeeded: each row that a read of a table with a tenant column
// returns has the tenant ID of the operation in its tenant column.
func (c *txChecker) checkTenantReads() {
	for i, op := range c.ops {
		tn := op.Request.Tenant
		if tn == "" || op.Outcome != OK || op.Response == nil {
			continue
		}
		for j, s := range c.statements[i] {
			q, ok := s.(*syntax.Query)
			if !ok || j >= len(op.Response.Results) {
				continue
			}
			// observations reports a read of another form.
			name, _, err := readOf(q)
			if err != nil {
				continue
			}
			col, ok := c.model.tenantColumn(name)
			if !ok {
				continue
			}
			res := op.Response.Results[j]
			pos := slices.IndexFunc(res.Columns, func(rc Column) bool { return rc.Name == col })
			if pos < 0 {
				c.add("TN-1", "statement %d of operation %d with the tenant %s reads the table %s, and its result has no tenant column %s", j, op.ID, tn, name, col)
				continue
			}
			var others []string
			for _, row := range res.Rows {
				if id := valueTenant(row[pos]); id != tn {
					others = append(others, fmt.Sprintf("a row of the tenant %q", id))
				}
			}
			if len(others) > 0 {
				c.add("TN-1", "statement %d of operation %d with the tenant %s reads %d rows of other tenants of the table %s, such as %s", j, op.ID, tn, len(others), name, others[0])
			}
		}
	}
}

// valueTenant returns the tenant ID of the value v of a tenant column, or
// "" when v is no tenant ID.
func valueTenant(v Value) string {
	typed, err := v.typed()
	if err != nil {
		return ""
	}
	id, err := tenant.Of(typed, "")
	if err != nil {
		return ""
	}
	s, _ := id.Get()
	return s
}

// tenantColumn returns the name of the tenant column of the table name, from
// a version of the name with a table that has a tenant column. ok is false
// when no table of the name has a tenant column. The load never gives a name
// tables of two definitions.
func (m *txModel) tenantColumn(name string) (string, bool) {
	for _, v := range m.versions[name] {
		if v.table == nil || !v.table.HasTenant() {
			continue
		}
		if i, ok := v.table.ColumnIndex(v.table.TenantColumn); ok {
			return v.table.Columns[i].Name, true
		}
	}
	return "", false
}
