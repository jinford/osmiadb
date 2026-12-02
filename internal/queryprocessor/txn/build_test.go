package txn

import (
	"fmt"
	"slices"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/commitrequest"
	"github.com/osmiadb/osmia/internal/format/keyspace"
	"github.com/osmiadb/osmia/internal/format/logentry"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/queryprocessor/account"
	"github.com/osmiadb/osmia/internal/queryprocessor/catalog"
	"github.com/osmiadb/osmia/internal/queryprocessor/types"
)

// definition returns the key and the value of the definition of a table
// with the ID id and n INT64 columns, the first of which is its primary key.
func definition(t *testing.T, id catalog.ObjectID, n int) []string {
	t.Helper()
	tab := catalog.NewTable(id)
	for i := range n {
		if _, err := tab.AddColumn(fmt.Sprintf("c%d", i+1), types.Type{Kind: types.Int64}); err != nil {
			t.Fatal(err)
		}
	}
	if err := tab.SetPrimaryKey("_pkey", []catalog.ColumnID{1}); err != nil {
		t.Fatal(err)
	}
	value, err := catalog.EncodeDescriptor(tab)
	if err != nil {
		t.Fatal(err)
	}
	return []string{string(catalog.DescriptorKey(id)), string(value)}
}

// shapeRows is the table with the ID table in a test. The key and the value
// of its rows show the number of the columns of the definition that built
// them: the key is a name, "#", and the number, and the value is "columns="
// and the number.
type shapeRows struct{ table catalog.ObjectID }

func (r shapeRows) BuildPut(c catalog.Reader, key, _ []byte) ([]byte, []byte, error) {
	n, err := r.columns(c)
	if err != nil {
		return nil, nil, err
	}
	return shapeKey(key, n), fmt.Appendf(nil, "columns=%d", n), nil
}

func (r shapeRows) BuildDelete(c catalog.Reader, key []byte) ([]byte, error) {
	n, err := r.columns(c)
	if err != nil {
		return nil, err
	}
	return shapeKey(key, n), nil
}

// columns returns the number of the columns of the table in c.
func (r shapeRows) columns(c catalog.Reader) (int, error) {
	d, found, err := c.Descriptor(r.table)
	if err != nil {
		return 0, err
	}
	if !found {
		return 0, catalog.NotFound("table", fmt.Sprint(r.table))
	}
	return len(d.(*catalog.Table).Columns), nil
}

// shapeKey returns the name of the key key, "#", and n.
func shapeKey(key []byte, n int) []byte {
	name, _, _ := strings.Cut(string(key), "#")
	return fmt.Appendf(nil, "%s#%d", name, n)
}

// put and del return the mutations of a put and of a delete.
func put(key, value string) logentry.Mutation {
	return logentry.TablePut{Key: []byte(key), Value: []byte(value)}
}
func del(key string) logentry.Mutation { return logentry.TableDelete{Key: []byte(key)} }

// BuildAgain builds the key and the value of each row that a transaction
// wrote again through its table, with the definitions of the catalog of the
// new state, and the key of each row that it removed. The writes of other
// keys, the ranges that it deleted, the reads, and the marks stay, and the
// request gets the version of
// the new catalog. A table that the transaction created has the definition
// that the transaction wrote.
func TestBuildAgainBuildsTheWritesOfTheRowsWithTheNewCatalog(t *testing.T) {
	for _, c := range []struct {
		name string
		// table is the ID of the table of the rows.
		table catalog.ObjectID
		// created is true when the transaction created the table.
		created bool
	}{
		{name: "a table of the snapshot", table: 7},
		{name: "a table that the transaction created", table: 8, created: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			// The table 7 has one column at the snapshot, and two in the new
			// state. The transaction creates the table 8 with three columns.
			s := newSnapshot(3, definition(t, 7, 1)...)
			s.catalog = catalog.NewVersions().Take(2)
			tx := New(s, &counter{}, request(t))
			read := []byte("\x7fread")
			if _, _, err := tx.Get(read); err != nil {
				t.Fatal(err)
			}
			if c.created {
				created := definition(t, 8, 3)
				tx.Put([]byte(created[0]), []byte(created[1]))
				if _, err := tx.NewObjectID(); err != nil {
					t.Fatal(err)
				}
			}
			before := map[bool]int{false: 1, true: 3}[c.created]
			tx.PutRow(fmt.Appendf(nil, "\x7fr1#%d", before), fmt.Appendf(nil, "columns=%d", before), shapeRows{table: c.table})
			tx.DeleteRow(fmt.Appendf(nil, "\x7fr2#%d", before), shapeRows{table: c.table})
			tx.Put([]byte("\x7fplain"), []byte("v"))
			tx.DeleteRange([]byte("\x7fq"), []byte("\x7fr"))
			req, failure, err := tx.Request()
			if err != nil || failure != nil {
				t.Fatalf("Request: %v, %v", failure, err)
			}
			if err := tx.Close(); err != nil {
				t.Fatal(err)
			}

			state := newSnapshot(9, definition(t, 7, 2)...)
			again, err := tx.BuildAgain(req, state, catalog.NewVersions().Take(6))
			if err != nil {
				t.Fatal(err)
			}
			after := map[bool]int{false: 2, true: 3}[c.created]
			deleted := logentry.TableDeleteRange{Lower: []byte("\x7fq"), Upper: []byte("\x7fr")}
			want := []logentry.Mutation{put("\x7fplain", "v"), put(fmt.Sprintf("\x7fr1#%d", after), fmt.Sprintf("columns=%d", after)), del(fmt.Sprintf("\x7fr2#%d", after))}
			if c.created {
				want = slices.Insert(want, 0, put(string(catalog.DescriptorKey(8)), definition(t, 8, 3)[1]))
			}
			want = slices.Insert(want, 0, logentry.Mutation(deleted))
			if !slices.EqualFunc(again.Mutations, want, sameMutation) {
				t.Errorf("the mutations built again = %v, want %v", again.Mutations, want)
			}
			var keys [][]byte
			for _, m := range want[1:] {
				keys = append(keys, mutationKey(m))
			}
			wantWrites := append([]commitrequest.Range{{Lower: deleted.Lower, Upper: deleted.Upper}}, points(keys...)...)
			if !slices.EqualFunc(again.Writes, wantWrites, sameRange) {
				t.Errorf("the writes built again = %v, want the deleted range and the keys of %v", again.Writes, want[1:])
			}
			if again.Catalog != 6 || !slices.EqualFunc(again.Reads, req.Reads, sameRange) || len(again.Marks) != len(req.Marks) || again.ChangesCatalog != req.ChangesCatalog {
				t.Errorf("the request built again = %+v, want the catalog version 6 and the reads, the marks, and the change of the catalog of %+v", again, req)
			}
			recount(t, "BuildAgain", tx)
		})
	}
}

// BuildAgain fails when a row does not build, and when the rows built again
// are over the limit of the writes.
func TestBuildAgainFailsWhenARowDoesNotBuild(t *testing.T) {
	tx := New(newSnapshot(3, definition(t, 7, 1)...), &counter{}, request(t))
	tx.PutRow([]byte("\x7fr1#1"), []byte("columns=1"), shapeRows{table: 7})
	req, _, err := tx.Request()
	if err != nil {
		t.Fatal(err)
	}
	_, err = tx.BuildAgain(req, newSnapshot(9), catalog.NewVersions().Take(6))
	wantReason(t, "BuildAgain after the drop of the table", err, reasons.ObjectNotFound)

	big := New(newSnapshot(3, definition(t, 7, 1)...), &counter{}, request(t))
	big.PutRow([]byte("\x7fr1"), make([]byte, account.WritesMax-len("\x7fr1")), growRows{})
	req, _, err = big.Request()
	if err != nil {
		t.Fatal(err)
	}
	_, err = big.BuildAgain(req, newSnapshot(9), catalog.NewVersions().Take(6))
	wantReason(t, "BuildAgain over the limit of the writes", err, reasons.TxTooLarge)
}

// growRows is a table whose rows grow by one byte when they are built
// again.
type growRows struct{}

func (growRows) BuildPut(_ catalog.Reader, key, value []byte) ([]byte, []byte, error) {
	return key, append(value, 0), nil
}

func (growRows) BuildDelete(_ catalog.Reader, key []byte) ([]byte, error) { return key, nil }

// mutationKey returns the key of a put or of a delete.
func mutationKey(m logentry.Mutation) []byte {
	switch m := m.(type) {
	case logentry.TablePut:
		return m.Key
	case logentry.TableDelete:
		return m.Key
	}
	panic(fmt.Sprintf("the test has no key of the mutation %T", m))
}

// sameMutation reports whether a and b are the same put, delete, or delete
// of a range.
func sameMutation(a, b logentry.Mutation) bool {
	switch a := a.(type) {
	case logentry.TableDeleteRange:
		b, ok := b.(logentry.TableDeleteRange)
		return ok && string(a.Lower) == string(b.Lower) && string(a.Upper) == string(b.Upper)
	case logentry.TablePut:
		b, ok := b.(logentry.TablePut)
		return ok && string(a.Key) == string(b.Key) && string(a.Value) == string(b.Value)
	case logentry.TableDelete:
		b, ok := b.(logentry.TableDelete)
		return ok && string(a.Key) == string(b.Key)
	}
	return false
}

// tableRanges is a delete of ranges that depend on the catalog in a test:
// the key "\x7fz" alone, and for each table, the keys that begin with
// "\x7ft", the ID of the table, and "/".
type tableRanges struct{}

func (tableRanges) Build(tables []*catalog.Table) ([]keyspace.Span, error) {
	spans := []keyspace.Span{{Start: []byte("\x7fz"), End: []byte("\x7fz\x00")}}
	for _, tab := range tables {
		spans = append(spans, keyspace.Span{Start: fmt.Appendf(nil, "\x7ft%d/", tab.ID), End: fmt.Appendf(nil, "\x7ft%d0", tab.ID)})
	}
	return spans, nil
}

// tableRange returns the mutation that deletes the range of tableRanges of
// the table id.
func tableRange(id catalog.ObjectID) logentry.Mutation {
	return logentry.TableDeleteRange{Lower: fmt.Appendf(nil, "\x7ft%d/", id), Upper: fmt.Appendf(nil, "\x7ft%d0", id)}
}

// DeleteRanges deletes the ranges that it builds with the tables of the
// catalog of the transaction: the catalog of the snapshot, with the table
// that the transaction created. It removes the writes in the ranges before
// it, and not the writes after it. BuildAgain builds the ranges again with
// the tables of the new catalog, also of a table that another transaction
// created after the snapshot. The writes stay as they were after the
// statement.
func TestBuildAgainBuildsTheRangesThatDependOnTheCatalog(t *testing.T) {
	for _, c := range []struct {
		name string
		// created is true when the transaction creates the table 8.
		created bool
	}{
		{name: "the tables of the snapshot"},
		{name: "a table that the transaction created", created: true},
	} {
		t.Run(c.name, func(t *testing.T) {
			s := newSnapshot(3, definition(t, 7, 1)...)
			s.catalog = catalog.NewVersions().Take(2)
			tx := New(s, &counter{}, request(t))
			tables := []catalog.ObjectID{7}
			if c.created {
				created := definition(t, 8, 1)
				tx.Put([]byte(created[0]), []byte(created[1]))
				tables = append(tables, 8)
			}
			tx.Put([]byte("\x7ft7/before"), []byte("v"))
			if err := tx.DeleteRanges(tableRanges{}); err != nil {
				t.Fatal(err)
			}
			tx.Put([]byte("\x7ft7/after"), []byte("v"))
			for key, want := range map[string]bool{"\x7ft7/before": false, "\x7ft7/after": true} {
				if _, found, err := tx.Lookup([]byte(key)); err != nil || found != want {
					t.Errorf("Lookup(%q) after DeleteRanges: found %v, error %v; want found %v", key, found, err, want)
				}
			}
			mutations := func(tables ...catalog.ObjectID) []logentry.Mutation {
				m := []logentry.Mutation{logentry.TableDeleteRange{Lower: []byte("\x7fz"), Upper: []byte("\x7fz\x00")}}
				for _, id := range tables {
					m = append(m, tableRange(id))
				}
				if c.created {
					created := definition(t, 8, 1)
					m = append(m, put(created[0], created[1]))
				}
				return append(m, put("\x7ft7/after", "v"))
			}
			req, failure, err := tx.Request()
			if err != nil || failure != nil {
				t.Fatalf("Request: %v, %v", failure, err)
			}
			if want := mutations(tables...); !slices.EqualFunc(req.Mutations, want, sameMutation) {
				t.Errorf("the mutations of the request = %v, want %v", req.Mutations, want)
			}
			if err := tx.Close(); err != nil {
				t.Fatal(err)
			}

			state := newSnapshot(9, append(definition(t, 7, 1), definition(t, 9, 1)...)...)
			again, err := tx.BuildAgain(req, state, catalog.NewVersions().Take(6))
			if err != nil {
				t.Fatal(err)
			}
			want := mutations(append(tables, 9)...)
			if !slices.EqualFunc(again.Mutations, want, sameMutation) {
				t.Errorf("the mutations built again = %v, want %v", again.Mutations, want)
			}
			if len(again.Writes) != len(want) {
				t.Errorf("the request built again writes %v, want a range for each of %v", again.Writes, want)
			}
			recount(t, "BuildAgain", tx)
		})
	}
}

// fixedRanges is a delete of ranges in a test that builds the same spans in
// every catalog.
type fixedRanges []keyspace.Span

func (r fixedRanges) Build([]*catalog.Table) ([]keyspace.Span, error) { return r, nil }

// DeleteRanges fails, and deletes nothing, when the delete builds no range,
// or an empty range: a request with no mutation commits without the check
// of its catalog, so such a delete would not be built again at the commit.
func TestDeleteRangesFailsWhenItBuildsNoRange(t *testing.T) {
	for name, r := range map[string]fixedRanges{
		"no range":       nil,
		"an empty range": {{Start: []byte("\x7fb"), End: []byte("\x7fa")}},
	} {
		tx := New(newSnapshot(3), &counter{}, request(t))
		if err := tx.DeleteRanges(r); err == nil {
			t.Errorf("DeleteRanges of %s = nil, want an error", name)
		}
		if !tx.WroteNothing() {
			t.Errorf("DeleteRanges of %s wrote %v, want nothing", name, tx.Writes())
		}
	}
}
