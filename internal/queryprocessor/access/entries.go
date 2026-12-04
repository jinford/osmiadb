package access

import (
	"bytes"
	"fmt"
	"slices"
	"strconv"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/format/keyspace"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/account"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
	"github.com/osmiadb/osmia/internal/testkit/testport"
)

// The rows of a table decide the entries of its indexes, of its unique
// constraints, and of the keys of its REF columns. For each row, an index or a unique constraint has an entry
// whose key holds the values of its columns in the row and the primary key
// of the row. An index with an Array column has an entry for each distinct
// element of the Array of the row instead, and one entry with NULL in the
// place of the Array when the Array is empty, so that the entries of the
// columns before the Array still hold every row. The value of an entry is
// empty.
//
// The definition of the table lists the sets of entries: entrySets builds
// one entrySet for each index, each unique constraint, and each key of a
// REF column of the definition, whatever made them. The writes of rows keep every set in step with the
// rows. For the change of a row, Apply removes each entry of the old row
// that the new row does not have, and writes each entry of the new row that
// the old row does not have. An entry that both rows have is not written,
// so a change that keeps the values of the columns of an index does not
// conflict with the reads of that index.
//
// The entries are writes of the transaction like any other key. The
// transaction builds the rows again at its commit when the catalog changed
// after its snapshot. It keeps the entries as they are: the commit
// conflicts when an entry after the snapshot wrote the definition of a
// table that the transaction used, so the definitions that built the
// entries are the definitions at the commit.

// defectEntryKeptOnUpdate is the defect of the test-only build that makes a
// change of a row keep the entries of the old row that the new row does not
// have.
const defectEntryKeptOnUpdate = "entry_kept_on_update"

// entrySet is the entries of one index, one unique constraint, or the key
// of one REF column of a table.
type entrySet struct {
	// what names the index or the constraint in the errors, such as "the
	// index by_tag".
	what string
	// key returns the key of the entry with the values values of the
	// columns, of a row of the tenant part kt whose primary key has the
	// values pk.
	key func(kt keyspace.Tenant, values []keyspace.EntryValue, pk []keyspace.Value) ([]byte, error)
	// columns are the columns of the entries, in the order of their key.
	columns []entryColumn
	// verify checks an entry that a statement wrote, after the statement
	// wrote the entries of every change that it passed to Apply. It is nil
	// for a set with nothing to check.
	verify func(tx Txn, acct *account.Statement, t Table, e writtenEntry) error
}

// entryColumn is a column of the entries of an entrySet.
type entryColumn struct {
	// pos is the position of the column in the columns of the table.
	pos  int
	typ  types.Type
	desc bool
}

// writtenEntry is an entry that a statement wrote: its key, the values of
// its columns, and the tenant part of its key.
type writtenEntry struct {
	key    []byte
	values []keyspace.EntryValue
	kt     keyspace.Tenant
}

// entrySets returns the sets of entries of the table def: one for each of
// its indexes, then one for each of its unique constraints, and then one
// for each key of a REF column.
func entrySets(def *catalog.Table) ([]entrySet, error) {
	n := len(def.Indexes) + len(def.Uniques) + len(def.RefKeys)
	if n == 0 {
		return nil, nil
	}
	sets := make([]entrySet, 0, n)
	for _, ix := range def.Indexes {
		s, err := indexEntries(def, ix)
		if err != nil {
			return nil, err
		}
		sets = append(sets, s)
	}
	for _, u := range def.Uniques {
		s, err := uniqueEntries(def, u)
		if err != nil {
			return nil, err
		}
		sets = append(sets, s)
	}
	for _, k := range def.RefKeys {
		s, err := refKeyEntries(def, k)
		if err != nil {
			return nil, err
		}
		sets = append(sets, s)
	}
	return sets, nil
}

// indexEntries returns the entries of the index ix of the table def.
func indexEntries(def *catalog.Table, ix catalog.Index) (entrySet, error) {
	s := entrySet{
		what: "the index " + ix.Name,
		key: func(kt keyspace.Tenant, values []keyspace.EntryValue, pk []keyspace.Value) ([]byte, error) {
			return keyspace.IndexEntryKey(uint64(def.ID), uint64(ix.ID), kt, values, pk)
		},
	}
	for _, c := range ix.Columns {
		col, err := entryColumnOf(def, c.ID, c.Descending)
		if err != nil {
			return entrySet{}, fmt.Errorf("%s of the table %d: %w", s.what, def.ID, err)
		}
		s.columns = append(s.columns, col)
	}
	return s, nil
}

// uniqueEntries returns the entries of the unique constraint u of the table
// def.
func uniqueEntries(def *catalog.Table, u catalog.Unique) (entrySet, error) {
	s := entrySet{
		what: "the constraint " + u.Name,
		key: func(kt keyspace.Tenant, values []keyspace.EntryValue, pk []keyspace.Value) ([]byte, error) {
			return keyspace.UniqueEntryKey(uint64(def.ID), uint64(u.ID), kt, values, pk)
		},
		verify: uniqueCheck(def, u),
	}
	for _, id := range u.Columns {
		col, err := entryColumnOf(def, id, false)
		if err != nil {
			return entrySet{}, fmt.Errorf("%s of the table %d: %w", s.what, def.ID, err)
		}
		s.columns = append(s.columns, col)
	}
	return s, nil
}

// refKeyEntries returns the entries of the key k of a REF column of the
// table def. They are entries of the kind of the entries of an index.
func refKeyEntries(def *catalog.Table, k catalog.RefKey) (entrySet, error) {
	col, err := entryColumnOf(def, k.Column, false)
	if err != nil {
		return entrySet{}, fmt.Errorf("the key %d of a REF column of the table %d: %w", k.ID, def.ID, err)
	}
	return entrySet{
		what: "the key of the REF column " + def.Columns[col.pos].Name,
		key: func(kt keyspace.Tenant, values []keyspace.EntryValue, pk []keyspace.Value) ([]byte, error) {
			return keyspace.IndexEntryKey(uint64(def.ID), uint64(k.ID), kt, values, pk)
		},
		columns: []entryColumn{col},
	}, nil
}

// entryColumnOf returns the column id of def as a column of entries.
func entryColumnOf(def *catalog.Table, id catalog.ColumnID, desc bool) (entryColumn, error) {
	pos, found := def.ColumnIndex(id)
	if !found {
		return entryColumn{}, fmt.Errorf("the column ID %d is no column of the table", id)
	}
	return entryColumn{pos: pos, typ: def.Columns[pos].Type, desc: desc}, nil
}

// entryRow is a row as its entries hold it: the tenant part of their keys,
// the values of the primary key of the row, and the values of the row, one
// for each column of the table.
type entryRow struct {
	kt     keyspace.Tenant
	pk     []keyspace.Value
	values []types.Value
}

// entryRowOf returns the row of t with the values values as its entries
// hold it.
func entryRowOf(t Table, values []types.Value) (entryRow, error) {
	id, err := rowTenant(t.Def, t.Name, values)
	if err != nil {
		return entryRow{}, err
	}
	kt, err := keyTenant(t.Def, id)
	if err != nil {
		return entryRow{}, err
	}
	pkv, err := primaryKeyOf(t.Def, values)
	if err != nil {
		return entryRow{}, err
	}
	pk, err := keyValues(t.Def, pkv)
	if err != nil {
		return entryRow{}, err
	}
	return entryRow{kt: kt, pk: pk, values: values}, nil
}

// entries returns the entries of s for the row r, in the order of their
// keys, each once. It passes each entry through acct, and counts its key in
// held, which holds the entries until the caller releases it. With a nil
// acct, it passes and counts nothing.
func (s entrySet) entries(r entryRow, acct, held *account.Statement) ([]writtenEntry, error) {
	values := make([]keyspace.EntryValue, len(s.columns))
	array := -1
	for i, c := range s.columns {
		v := r.values[c.pos]
		switch {
		case c.typ.Kind() == types.Array:
			array = i
		case v.IsNull():
			values[i] = keyspace.EntryNull(c.desc)
		default:
			kv, err := keyValue(c.typ, v)
			if err != nil {
				return nil, fmt.Errorf("%s: %w", s.what, err)
			}
			values[i] = keyspace.EntryOf(kv, c.desc)
		}
	}
	var out []writtenEntry
	add := func(values []keyspace.EntryValue) error {
		key, err := s.key(r.kt, values, r.pk)
		if err != nil {
			return err
		}
		if acct != nil {
			if err := acct.Pass(len(key)); err != nil {
				return err
			}
			if err := held.Hold(len(key)); err != nil {
				return err
			}
		}
		out = append(out, writtenEntry{key: key, values: values, kt: r.kt})
		return nil
	}
	if array < 0 {
		return out, add(values)
	}
	c := s.columns[array]
	elems := r.values[c.pos].Elems()
	if len(elems) == 0 {
		values[array] = keyspace.EntryNull(c.desc)
		return out, add(values)
	}
	for _, e := range elems {
		kv, err := keyValue(c.typ.Elem(), e)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", s.what, err)
		}
		next := slices.Clone(values)
		next[array] = keyspace.EntryOf(kv, c.desc)
		if err := add(next); err != nil {
			return nil, err
		}
	}
	slices.SortFunc(out, func(a, b writtenEntry) int { return bytes.Compare(a.key, b.key) })
	return slices.CompactFunc(out, func(a, b writtenEntry) bool { return bytes.Equal(a.key, b.key) }), nil
}

// entryChange is what the change of one row does to the entries of one
// set: the entries of the old row that the new row does not have, and the
// entries of the new row that the old row does not have, each in the order
// of their keys.
type entryChange struct {
	gone, added []writtenEntry
}

// entryChanges returns what the change c of a row of t does to each set of
// sets, in the order of sets. It passes each entry through acct, and counts
// the entries of both rows in held.
func entryChanges(t Table, sets []entrySet, c Change, acct, held *account.Statement) ([]entryChange, error) {
	old, err := changedRow(t, c.Old)
	if err != nil {
		return nil, err
	}
	next, err := changedRow(t, c.New)
	if err != nil {
		return nil, err
	}
	out := make([]entryChange, len(sets))
	for i, s := range sets {
		before, err := s.entriesOf(old, acct, held)
		if err != nil {
			return nil, err
		}
		after, err := s.entriesOf(next, acct, held)
		if err != nil {
			return nil, err
		}
		out[i] = entryChange{gone: without(before, after), added: without(after, before)}
	}
	return out, nil
}

// changedRow returns the row r of t, a row of a change, as its entries hold
// it, or nil when r is nil.
func changedRow(t Table, r *Row) (*entryRow, error) {
	if r == nil {
		return nil, nil
	}
	er, err := entryRowOf(t, r.Values)
	if err != nil {
		return nil, err
	}
	return &er, nil
}

// entriesOf returns the entries of s for the row r, as entries does, or
// none when r is nil.
func (s entrySet) entriesOf(r *entryRow, acct, held *account.Statement) ([]writtenEntry, error) {
	if r == nil {
		return nil, nil
	}
	return s.entries(*r, acct, held)
}

// without returns the entries of a that b does not have. Both are in the
// order of their keys, each once.
func without(a, b []writtenEntry) []writtenEntry {
	var out []writtenEntry
	j := 0
	for _, e := range a {
		for j < len(b) && bytes.Compare(b[j].key, e.key) < 0 {
			j++
		}
		if j < len(b) && bytes.Equal(b[j].key, e.key) {
			continue
		}
		out = append(out, e)
	}
	return out
}

// removeEntries removes the entries of the sets of t that the change c
// takes from its row. It passes each write through acct.
func removeEntries(tx Txn, acct *account.Statement, t Table, sets []entrySet, c Change) error {
	if len(sets) == 0 || c.Old == nil || c.New != nil && testport.Enabled && testport.Defect(defectEntryKeptOnUpdate) {
		return nil
	}
	held := acct.Scope()
	defer held.Release()
	changes, err := entryChanges(t, sets, c, acct, held)
	if err != nil {
		return err
	}
	for _, ch := range changes {
		for _, e := range ch.gone {
			tx.Delete(e.key)
			if err := acct.Pass(len(e.key)); err != nil {
				return err
			}
		}
	}
	return nil
}

// addEntries writes the entries of the sets of t that the change c gives to
// its row, and appends to written the entries of the sets with a check,
// for verifyEntries. It passes each write through acct, and fails with
// INVALID_VALUE when the key of an entry is larger than keyMaxBytes. which
// says which row it is, for the error.
func addEntries(tx Txn, acct *account.Statement, t Table, sets []entrySet, c Change, which string, written [][]writtenEntry) error {
	if len(sets) == 0 || c.New == nil {
		return nil
	}
	held := acct.Scope()
	defer held.Release()
	changes, err := entryChanges(t, sets, c, acct, held)
	if err != nil {
		return err
	}
	for i, ch := range changes {
		for _, e := range ch.added {
			if err := sets[i].checkSize(t, e, which); err != nil {
				return err
			}
			tx.Put(e.key, nil)
			if err := acct.Pass(len(e.key)); err != nil {
				return err
			}
			if sets[i].verify != nil {
				if err := acct.Hold(len(e.key)); err != nil {
					return err
				}
				written[i] = append(written[i], e)
			}
		}
	}
	return nil
}

// checkSize fails with INVALID_VALUE when the key of the entry e of s, an
// entry of a row of t, is larger than keyMaxBytes. which says which row it
// is, for the error.
func (s entrySet) checkSize(t Table, e writtenEntry, which string) error {
	if len(e.key) <= keyMaxBytes {
		return nil
	}
	//msgcheck:allow the message holds the names of an index or a constraint and of a table, and sizes, which the rule allows; which is built from constants and numbers
	return dberr.New(reasons.InvalidValue, fmt.Sprintf("%s of the table %s has an entry of %d bytes for %s, more than the limit of %d bytes of a key", s.what, t.Name, len(e.key), which, keyMaxBytes))
}

// verifyEntries checks the entries written, with the sets that they are of,
// by the checks of their sets.
func verifyEntries(tx Txn, acct *account.Statement, t Table, sets []entrySet, written [][]writtenEntry) error {
	for i, entries := range written {
		for _, e := range entries {
			if err := sets[i].verify(tx, acct, t, e); err != nil {
				return err
			}
		}
	}
	return nil
}

// EntryKeys returns the keys of the entries of the indexes and of the
// unique constraints of t for the row with the values values, one for each
// column of t, in the order of the sets of the definition, and of the keys
// in each set.
func (t Table) EntryKeys(values []types.Value) ([][]byte, error) {
	sets, err := entrySets(t.Def)
	if err != nil {
		return nil, err
	}
	r, err := entryRowOf(t, values)
	if err != nil {
		return nil, err
	}
	var out [][]byte
	for _, s := range sets {
		entries, err := s.entries(r, nil, nil)
		if err != nil {
			return nil, err
		}
		for _, e := range entries {
			out = append(out, e.key)
		}
	}
	return out, nil
}

// rowName returns the name of the row n of of, counted from 0, for the
// errors, such as "the row 2 of VALUES".
func rowName(n int, of string) string { return "the row " + strconv.Itoa(n+1) + " of " + of }
