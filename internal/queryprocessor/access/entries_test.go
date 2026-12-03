package access

import (
	"errors"
	"maps"
	"math/rand/v2"
	"slices"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/format/keyspace"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/account"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/txn"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
	"github.com/osmiadb/osmia/internal/queryprocessor/types/tenant"
)

// docs returns a table with the ID id with indexes and a unique constraint
// over a column that allows NULL, a column in descending order, and an
// Array column, with a tenant column when tenanted is true:
//
//	id INT64 (1), s Nullable(STRING) (2), n INT64 (3), tags Array(STRING) (4),
//	[tn STRING (5),] PRIMARY KEY (id) [TENANT BY tn],
//	INDEX by_s (s) (1), INDEX by_n_s (n DESC, s) (2),
//	INDEX by_tags (tags, n) (3), INDEX by_tags_desc (tags DESC) (4),
//	UNIQUE (n, s) (2)
func docs(t testing.TB, id catalog.ObjectID, tenanted bool) Table {
	t.Helper()
	tbl := catalog.NewTable(id)
	cols := []catalog.Column{{Name: "id", Type: int64Type}, {Name: "s", Type: nullString}, {Name: "n", Type: int64Type}, {Name: "tags", Type: arrayOf(stringType)}}
	if tenanted {
		cols = append(cols, catalog.Column{Name: "tn", Type: stringType})
	}
	for _, c := range cols {
		if _, err := tbl.AddColumn(c.Name, c.Type); err != nil {
			t.Fatal(err)
		}
	}
	if err := tbl.SetPrimaryKey("_pkey", []catalog.ColumnID{1}); err != nil {
		t.Fatal(err)
	}
	if tenanted {
		tbl.TenantColumn = 5
	}
	for _, ix := range []struct {
		name string
		cols []catalog.IndexColumn
	}{
		{"by_s", []catalog.IndexColumn{{ID: 2}}},
		{"by_n_s", []catalog.IndexColumn{{ID: 3, Descending: true}, {ID: 2}}},
		{"by_tags", []catalog.IndexColumn{{ID: 4}, {ID: 3}}},
		{"by_tags_desc", []catalog.IndexColumn{{ID: 4, Descending: true}}},
	} {
		if _, err := tbl.AddIndex(ix.name, ix.cols); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := tbl.AddUnique("_n_s_key", []catalog.ColumnID{3, 2}); err != nil {
		t.Fatal(err)
	}
	if _, err := catalog.EncodeDescriptor(tbl); err != nil {
		t.Fatal(err)
	}
	return Table{Def: tbl, Name: "public.docs"}
}

// docRow returns a row of docs from r, with values from small sets, so that
// rows share values and the Arrays repeat their elements.
func docRow(r *rand.Rand, tbl Table, id int64) []types.Value {
	s := types.Null()
	if k := r.IntN(4); k > 0 {
		s = types.StringValue([]string{"", "a", "b"}[k-1])
	}
	tags := make([]types.Value, r.IntN(4))
	for i := range tags {
		tags[i] = types.StringValue([]string{"x", "y", "z"}[r.IntN(3)])
	}
	row := []types.Value{types.Int64Value(id), s, types.Int64Value(int64(r.IntN(3) - 1)), types.ArrayValue(tags)}
	if tbl.Def.HasTenant() {
		row = append(row, types.StringValue([]string{"t1", "t2"}[r.IntN(2)]))
	}
	return row
}

// docRowAmong returns a row of docs from r, as docRow does, that keeps the
// unique constraint (n, s) with the rows of others except the row id: its
// s is NULL, or no other row has its n and s, in any tenant.
func docRowAmong(r *rand.Rand, tbl Table, id int64, others map[int64][]types.Value) []types.Value {
	for {
		row := docRow(r, tbl, id)
		if row[1].IsNull() || !slices.ContainsFunc(slices.Collect(maps.Keys(others)), func(k int64) bool {
			o := others[k]
			return k != id && !o[1].IsNull() && o[1].AsString() == row[1].AsString() && o[2].AsInt64() == row[2].AsInt64()
		}) {
			return row
		}
	}
}

// encoded returns the row of tbl with the values values, as Encode gives
// it.
func encoded(t *testing.T, tbl Table, values []types.Value) *Row {
	t.Helper()
	row, err := Encode(tbl, values)
	if err != nil {
		t.Fatalf("Encode(%v): %v", values, err)
	}
	return &row
}

// statement returns the account of a statement of a transaction that does
// not end.
func statement(t *testing.T) *account.Statement {
	return account.NewRequest(t.Context(), tenant.ID{}, account.User).Transaction(func() error { return nil }).Statement()
}

// entryKeysIn returns the keys of the index entries and of the unique
// entries of the table tbl in m.
func entryKeysIn(m *memTxn, tbl Table) []string {
	var out []string
	for _, s := range []keyspace.Span{keyspace.IndexEntryGroupSpan(uint64(tbl.Def.ID)), keyspace.UniqueEntryGroupSpan(uint64(tbl.Def.ID))} {
		for k := range m.keys {
			if s.Contains([]byte(k)) {
				out = append(out, k)
			}
		}
	}
	slices.Sort(out)
	return out
}

// derivedKeys returns the keys of the entries of the rows rows of tbl, as
// EntryKeys gives them.
func derivedKeys(t *testing.T, tbl Table, rows map[int64][]types.Value) []string {
	t.Helper()
	var out []string
	for _, row := range rows {
		keys, err := tbl.EntryKeys(row)
		if err != nil {
			t.Fatal(err)
		}
		for _, k := range keys {
			out = append(out, string(k))
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// After random inserts, updates that keep or move the primary key, swaps
// of rows, and deletes, each in its own statement or several in one, the
// entries of the indexes and of the unique constraint are the entries that
// the rows give: no entry of an old row stays, and no entry of a row is
// missing. A swap gives a row the key and the values that another row of the
// same statement leaves, so its entries are the entries that the other row
// removes.
func TestTheEntriesAreTheEntriesOfTheRows(t *testing.T) {
	for _, tenanted := range []bool{false, true} {
		r := rand.New(rand.NewPCG(seed, 7))
		tbl := docs(t, 9, tenanted)
		m := &memTxn{keys: map[string][]byte{}}
		rows := map[int64][]types.Value{}
		// free returns a primary key that no row has. The steps keep at
		// most 16 rows of the 24 keys.
		free := func() int64 {
			for {
				if id := int64(r.IntN(24)); rows[id] == nil {
					return id
				}
			}
		}
		some := func() int64 {
			ids := slices.Sorted(maps.Keys(rows))
			return ids[r.IntN(len(ids))]
		}
		for step := range 600 {
			var changes []Change
			next := maps.Clone(rows)
			op := r.IntN(10)
			if len(rows) >= 16 && op < 3 {
				op = 3
			}
			switch {
			case len(rows) < 2 || op < 3:
				id := free()
				next[id] = docRowAmong(r, tbl, id, next)
				changes = append(changes, Change{New: encoded(t, tbl, next[id])})
				if id2 := free(); id2 != id && op == 0 {
					next[id2] = docRowAmong(r, tbl, id2, next)
					changes = append(changes, Change{New: encoded(t, tbl, next[id2]), N: 1})
				}
			case op < 5:
				id := some()
				delete(next, id)
				changes = append(changes, Change{Old: encoded(t, tbl, rows[id])})
			case op < 8:
				id, to := some(), some()
				if to != id {
					delete(next, id)
					to = free()
				}
				next[to] = docRowAmong(r, tbl, to, next)
				if tenanted {
					next[to][4] = rows[id][4]
				}
				changes = append(changes, Change{Old: encoded(t, tbl, rows[id]), New: encoded(t, tbl, next[to])})
			default:
				a, b := some(), some()
				if a == b {
					continue
				}
				// a takes the key and the values of b, and b takes the key
				// of a with new values.
				next[b] = rows[b]
				next[a] = docRowAmong(r, tbl, a, next)
				changes = append(changes,
					Change{Old: encoded(t, tbl, rows[a]), New: encoded(t, tbl, rows[b])},
					Change{Old: encoded(t, tbl, rows[b]), New: encoded(t, tbl, next[a]), N: 1})
			}
			if err := Apply(m, statement(t), &tbl, "the rows", changes...); err != nil {
				t.Fatalf("tenanted %v, step %d: Apply = %v", tenanted, step, err)
			}
			rows = next
			if got, want := entryKeysIn(m, tbl), derivedKeys(t, tbl, rows); !slices.Equal(got, want) {
				t.Fatalf("tenanted %v, step %d: the entries are\n%x\nwant the entries of the rows\n%x", tenanted, step, got, want)
			}
		}
	}
}

// The entries of a row hold the values of the columns of each index and of
// the unique constraint with the primary key: NULL as NULL, one entry for
// each distinct element of an Array, and one entry with NULL for an empty
// Array.
func TestTheEntriesOfARowHoldItsValuesAndItsPrimaryKey(t *testing.T) {
	tbl := docs(t, 9, false)
	key := func(index uint64, values ...keyspace.EntryValue) string {
		k, err := keyspace.IndexEntryKey(9, index, keyspace.NoTenant(), values, []keyspace.Value{keyspace.Int64(7)})
		if err != nil {
			t.Fatal(err)
		}
		return string(k)
	}
	unique := func(values ...keyspace.EntryValue) string {
		k, err := keyspace.UniqueEntryKey(9, 2, keyspace.NoTenant(), values, []keyspace.Value{keyspace.Int64(7)})
		if err != nil {
			t.Fatal(err)
		}
		return string(k)
	}
	str := func(s string, desc bool) keyspace.EntryValue { return keyspace.EntryOf(keyspace.String(s), desc) }
	n := keyspace.EntryOf(keyspace.Int64(2), false)
	for _, c := range []struct {
		name string
		tags []string
		want []string
	}{
		{"an Array with a repeated element", []string{"y", "x", "y"}, []string{
			key(1, keyspace.EntryNull(false)),
			key(2, keyspace.EntryOf(keyspace.Int64(2), true), keyspace.EntryNull(false)),
			key(3, str("x", false), n), key(3, str("y", false), n),
			key(4, str("y", true)), key(4, str("x", true)),
			unique(n, keyspace.EntryNull(false)),
		}},
		{"an empty Array", nil, []string{
			key(1, keyspace.EntryNull(false)),
			key(2, keyspace.EntryOf(keyspace.Int64(2), true), keyspace.EntryNull(false)),
			key(3, keyspace.EntryNull(false), n),
			key(4, keyspace.EntryNull(true)),
			unique(n, keyspace.EntryNull(false)),
		}},
	} {
		tags := make([]types.Value, len(c.tags))
		for i, s := range c.tags {
			tags[i] = types.StringValue(s)
		}
		keys, err := tbl.EntryKeys([]types.Value{types.Int64Value(7), types.Null(), types.Int64Value(2), types.ArrayValue(tags)})
		if err != nil {
			t.Fatal(err)
		}
		got := make([]string, len(keys))
		for i, k := range keys {
			got[i] = string(k)
		}
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: the entries are\n%x\nwant\n%x", c.name, got, c.want)
		}
	}
}

// writeRecorder is a memTxn that records the keys of its puts and deletes.
type writeRecorder struct {
	memTxn
	wrote []string
}

func (w *writeRecorder) Put(key, value []byte) {
	w.wrote = append(w.wrote, string(key))
	w.memTxn.Put(key, value)
}

func (w *writeRecorder) Delete(key []byte) {
	w.wrote = append(w.wrote, string(key))
	w.memTxn.Delete(key)
}

func (w *writeRecorder) PutRow(key, value []byte, _ txn.Rows) { w.Put(key, value) }
func (w *writeRecorder) DeleteRow(key []byte, _ txn.Rows)     { w.Delete(key) }

// A change of a row writes the entries that it changes and no other: an
// index whose columns keep their values gets no write, so the change does
// not conflict with the reads of that index.
func TestAChangeWritesOnlyTheEntriesThatItChanges(t *testing.T) {
	tbl := docs(t, 9, false)
	w := &writeRecorder{memTxn: memTxn{keys: map[string][]byte{}}}
	old := []types.Value{types.Int64Value(1), types.StringValue("a"), types.Int64Value(0), types.ArrayValue([]types.Value{types.StringValue("x")})}
	if err := Apply(w, statement(t), &tbl, "the rows", Change{New: encoded(t, tbl, old)}); err != nil {
		t.Fatal(err)
	}
	w.wrote = nil
	next := slices.Clone(old)
	next[2] = types.Int64Value(1)
	if err := Apply(w, statement(t), &tbl, "the rows", Change{Old: encoded(t, tbl, old), New: encoded(t, tbl, next)}); err != nil {
		t.Fatal(err)
	}
	bySpan := func(index uint64) keyspace.Span {
		s, err := keyspace.IndexEntrySpan(9, index, keyspace.NoTenant().Scope())
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	counts := map[string]int{}
	for _, k := range w.wrote {
		for name, s := range map[string]keyspace.Span{"by_s": bySpan(1), "by_n_s": bySpan(2), "by_tags": bySpan(3), "by_tags_desc": bySpan(4), "the unique constraint": keyspace.UniqueEntryGroupSpan(9)} {
			if s.Contains([]byte(k)) {
				counts[name]++
			}
		}
	}
	// n is in by_n_s, by_tags, and the unique constraint: each removes one
	// entry and writes one.
	if want := map[string]int{"by_n_s": 2, "by_tags": 2, "the unique constraint": 2}; !maps.Equal(counts, want) {
		t.Errorf("the writes of the change of n are %v, want %v", counts, want)
	}
}

// A row whose entry has a key over 4 KiB fails with INVALID_VALUE, when a
// statement writes it, and when CREATE INDEX indexes it. A key of exactly 4
// KiB is written.
func TestAnEntryOverTheLimitOfAKeyFails(t *testing.T) {
	docs := docs(t, 9, false)
	// tbl has the index by_s alone.
	tbl := Table{Def: docs.Def.Clone(), Name: docs.Name}
	tbl.Def.Indexes, tbl.Def.Uniques = tbl.Def.Indexes[:1], nil
	// at returns the row whose entry of by_s has exactly size bytes.
	at := func(size int) []types.Value {
		for n := size; n > 0; n-- {
			row := []types.Value{types.Int64Value(1), types.StringValue(strings.Repeat("k", n)), types.Int64Value(0), types.ArrayValue(nil)}
			keys, err := tbl.EntryKeys(row)
			if err != nil {
				t.Fatal(err)
			}
			if len(keys[0]) == size {
				return row
			}
		}
		t.Fatalf("no row has an entry of %d bytes", size)
		return nil
	}
	m := &memTxn{keys: map[string][]byte{}}
	if err := Apply(m, statement(t), &tbl, "VALUES", Change{New: encoded(t, tbl, at(keyMaxBytes))}); err != nil {
		t.Errorf("Apply of a row with an entry of %d bytes = %v", keyMaxBytes, err)
	}
	over := at(keyMaxBytes + 1)
	m = &memTxn{keys: map[string][]byte{}}
	err := Apply(m, statement(t), &tbl, "VALUES", Change{New: encoded(t, tbl, over)})
	wantReason(t, "Apply of a row with an entry over the limit", err, reasons.InvalidValue)

	plain := Table{Def: docs.Def.Clone(), Name: docs.Name}
	plain.Def.Indexes, plain.Def.Uniques = nil, nil
	m = &memTxn{keys: map[string][]byte{}}
	if err := Apply(m, statement(t), &plain, "VALUES", Change{New: encoded(t, plain, over)}); err != nil {
		t.Fatal(err)
	}
	err = CreateIndex(m, statement(t), tbl, 1)
	wantReason(t, "CreateIndex over a row with an entry over the limit", err, reasons.InvalidValue)
}

// CREATE INDEX writes the definition with the index, and the entries of the
// index for each row of the table, of every tenant. It writes no entry of
// another index.
func TestCreateIndexWritesTheEntriesOfTheRows(t *testing.T) {
	r := rand.New(rand.NewPCG(seed, 8))
	tbl := docs(t, 9, true)
	before := tbl.Def.Clone()
	before.Indexes = before.Indexes[:3]
	before.MaxIndexID = 3
	m := &memTxn{keys: map[string][]byte{}}
	rows := map[int64][]types.Value{}
	for id := range int64(20) {
		rows[id] = docRow(r, tbl, id)
		m.put(t, tbl, rows[id])
	}
	if err := CreateIndex(m, statement(t), tbl, 4); err != nil {
		t.Fatalf("CreateIndex = %v", err)
	}
	value, found := m.keys[string(catalog.DescriptorKey(9))]
	if !found {
		t.Fatal("CreateIndex wrote no definition")
	}
	d, err := catalog.DecodeDescriptor(9, value)
	if err != nil || len(d.(*catalog.Table).Indexes) != 4 {
		t.Fatalf("the written definition = %+v, %v; want the table with 4 indexes", d, err)
	}
	only := Table{Def: tbl.Def.Clone(), Name: tbl.Name}
	only.Def.Indexes = only.Def.Indexes[3:]
	only.Def.Uniques = nil
	delete(m.keys, string(catalog.DescriptorKey(9)))
	if got, want := entryKeysIn(m, tbl), derivedKeys(t, only, rows); !slices.Equal(got, want) {
		t.Errorf("the entries after CreateIndex are\n%x\nwant the entries of the index by_tags_desc of the rows\n%x", got, want)
	}
	if err := CreateIndex(m, statement(t), Table{Def: before, Name: tbl.Name}, 4); err == nil {
		t.Error("CreateIndex of an index that the definition does not have: no error")
	}
}

// The check of a set gets each entry that the changes of a statement add to
// the set, after the statement wrote every change, so it reads the entries
// of every row of the statement. An entry that the change keeps is not
// checked again. The failure of the check fails the statement.
func TestTheCheckOfASetGetsTheEntriesAfterEveryChange(t *testing.T) {
	tbl := docs(t, 9, false)
	sets, err := entrySets(tbl.Def)
	if err != nil {
		t.Fatal(err)
	}
	unique := len(sets) - 1
	m := &memTxn{keys: map[string][]byte{}}
	both := map[int64][]types.Value{1: rowsOf(1), 2: rowsOf(2)}
	all := len(derivedKeys(t, tbl, both))
	var checked []string
	sets[unique].verify = func(tx Txn, _ *account.Statement, _ Table, e writtenEntry) error {
		checked = append(checked, string(e.key))
		if got := len(entryKeysIn(m, tbl)); got != all {
			t.Errorf("the check of %x ran when the table had %d entries, want the %d entries of both rows", e.key, got, all)
		}
		return nil
	}
	changes := []Change{{New: encoded(t, tbl, rowsOf(1))}, {New: encoded(t, tbl, rowsOf(2)), N: 1}}
	if err := apply(m, statement(t), &tbl, "VALUES", sets, changes); err != nil {
		t.Fatal(err)
	}
	onlyUnique := Table{Def: tbl.Def.Clone(), Name: tbl.Name}
	onlyUnique.Def.Indexes = nil
	want := derivedKeys(t, onlyUnique, both)
	slices.Sort(checked)
	if !slices.Equal(checked, want) {
		t.Errorf("the check got the entries\n%x\nwant the entries of the unique constraint of both rows\n%x", checked, want)
	}

	checked = nil
	moved := rowsOf(1)
	moved[3] = types.ArrayValue(nil)
	if err := apply(m, statement(t), &tbl, "the rows", sets, []Change{{Old: encoded(t, tbl, rowsOf(1)), New: encoded(t, tbl, moved)}}); err != nil {
		t.Fatal(err)
	}
	if len(checked) != 0 {
		t.Errorf("a change that keeps the entry of the unique constraint has it checked again: %x", checked)
	}

	refused := errors.New("refused")
	sets[unique].verify = func(Txn, *account.Statement, Table, writtenEntry) error { return refused }
	err = apply(m, statement(t), &tbl, "VALUES", sets, []Change{{New: encoded(t, tbl, rowsOf(3))}})
	if !errors.Is(err, refused) {
		t.Errorf("apply with a check that fails = %v, want the failure of the check", err)
	}
}

// rowsOf returns the row of docs, without a tenant column, with the primary
// key id.
func rowsOf(id int64) []types.Value {
	return []types.Value{types.Int64Value(id), types.StringValue("s"), types.Int64Value(id), types.ArrayValue([]types.Value{types.StringValue("x")})}
}
