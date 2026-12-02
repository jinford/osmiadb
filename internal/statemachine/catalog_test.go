package statemachine_test

import (
	"errors"
	"fmt"
	"maps"
	"strconv"
	"testing"
	"time"

	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/osmiadb/osmia/internal/gen/defs/keys"
	"github.com/osmiadb/osmia/internal/gen/internalv1"
	"github.com/osmiadb/osmia/internal/logentry"
	"github.com/osmiadb/osmia/internal/statemachine"
	"github.com/osmiadb/osmia/internal/storage/kv"
	"github.com/osmiadb/osmia/internal/testworkers"
	"github.com/osmiadb/osmia/internal/vfs"
)

// catalogKey returns a key of the kind k, which the test uses as a key of
// the catalog or as data, as the class of k says.
func catalogKey(k keys.Kind, rest string) string { return string(k.Tag()) + rest }

// catalogHistory writes and deletes keys of the catalog and data. want holds
// the catalog version after each entry: the LSN of the last entry that wrote
// or deleted a key of a kind of the catalog.
var catalogHistory = []struct {
	entry
	want logentry.LSN
}{
	{entry{t0, []logentry.Mutation{put(catalogKey(keys.TableRow, "r"), "1")}}, 0},
	{entry{t0, []logentry.Mutation{put(catalogKey(keys.Descriptor, "d"), "2"), put(catalogKey(keys.TableRow, "r"), "2")}}, 2},
	{entry{t0, []logentry.Mutation{put(catalogKey(keys.TableRow, "r"), "3"), emit(1, 0, "e")}}, 2},
	{entry{t0, []logentry.Mutation{del(catalogKey(keys.Name, "n"))}}, 4},
	{entry{t0, []logentry.Mutation{delRange(catalogKey(keys.TableRow, ""), catalogKey(keys.IndexEntry, ""))}}, 4},
	{entry{t0, []logentry.Mutation{put(catalogKey(keys.Name, "n"), "6"), put(catalogKey(keys.Descriptor, "d"), "6")}}, 6},
	{entry{t0, []logentry.Mutation{put(catalogKey(keys.TableRow, "r"), "7")}}, 6},
	{entry{t0, []logentry.Mutation{delRange(catalogKey(keys.Descriptor, ""), catalogKey(keys.Descriptor, "z"))}}, 8},
	{entry{t0, []logentry.Mutation{put(catalogKey(keys.TableRow, "r"), "9")}}, 8},
}

// catalogIn returns the keys of the kinds of the catalog in v, and their
// values.
func catalogIn(t *testing.T, v *statemachine.View) map[string]string {
	t.Helper()
	got := map[string]string{}
	if err := v.Scan(nil, nil, func(key, value []byte) error {
		if logentry.ChangesCatalog(logentry.TableDelete{Key: key}) {
			got[string(key)] = string(value)
		}
		return nil
	}); err != nil {
		t.Fatalf("Scan of the View at LSN %d: %v", v.LSN(), err)
	}
	return got
}

// TestAViewGivesTheCatalogVersionOfItsState takes a View after each entry,
// and keeps it while the Machine applies the later entries, makes a
// checkpoint, and closes. Each View gives its LSN, the catalog version after
// the entry at that LSN, and the keys of the catalog at that version: the
// keys that the View at the version reads. Two Views with one catalog
// version read the same catalog. A Machine that opens on the directory
// starts with the catalog version of the last entry.
func TestAViewGivesTheCatalogVersionOfItsState(t *testing.T) {
	fsys := vfs.NewMem()
	m := openMachine(t, fsys, smallSegments)
	if v := m.CatalogVersion(); v != 0 {
		t.Fatalf("the catalog version of the empty state is %d, want 0", v)
	}
	views := []*statemachine.View{view(t, m)}
	for i, c := range catalogHistory {
		applyAll(t, m, c.entry)
		if got := m.CatalogVersion(); got != c.want {
			t.Errorf("after the entry at LSN %d, CatalogVersion = %d, want %d", i+1, got, c.want)
		}
		views = append(views, view(t, m))
	}
	if err := m.Checkpoint(); err != nil {
		t.Fatalf("Checkpoint: %v", err)
	}
	// catalogs holds the catalog that the View at each catalog version
	// reads.
	catalogs := map[logentry.LSN]map[string]string{}
	for lsn, v := range views {
		want := logentry.LSN(0)
		if lsn > 0 {
			want = catalogHistory[lsn-1].want
		}
		if v.LSN() != logentry.LSN(lsn) || v.CatalogVersion() != want {
			t.Errorf("the View after the entry at LSN %d gives the LSN %d and the catalog version %d, want %d and %d", lsn, v.LSN(), v.CatalogVersion(), lsn, want)
		}
		got := catalogIn(t, v)
		if first, ok := catalogs[want]; ok && !maps.Equal(got, first) {
			t.Errorf("the View at LSN %d reads the catalog %q at the catalog version %d, and an earlier View at that version reads %q", lsn, got, want, first)
		}
		catalogs[want] = got
	}
	if catalogs[2][catalogKey(keys.Descriptor, "d")] != "2" || len(catalogs[8]) != 1 {
		t.Errorf("the catalogs %v are not those that the entries wrote", catalogs)
	}
	for _, v := range views {
		closeView(t, v)
	}
	if err := m.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	again := openMachine(t, fsys, smallSegments)
	v := view(t, again)
	defer closeView(t, v)
	if again.CatalogVersion() != 8 || v.CatalogVersion() != 8 || v.LSN() != 9 {
		t.Errorf("after Open, the Machine has the catalog version %d, and a View gives the LSN %d and the catalog version %d; want 8, 9, and 8", again.CatalogVersion(), v.LSN(), v.CatalogVersion())
	}
}

// TestAViewGivesTheDataAndTheCatalogVersionOfOneEntry applies entries on one
// goroutine while other goroutines take Views. Each entry writes its LSN to
// a key of data, and every third entry also writes its LSN to a key of the
// catalog. So each View reads the data and the catalog of one entry: the key
// of data holds the LSN of the View, and the key of the catalog holds the
// catalog version of the View, the last multiple of 3 up to the LSN.
func TestAViewGivesTheDataAndTheCatalogVersionOfOneEntry(t *testing.T) {
	const entries, readers, viewsPerReader = 90, 4, 200
	dataKey, catKey := []byte(catalogKey(keys.TableRow, "r")), []byte(catalogKey(keys.Descriptor, "d"))
	var data [][]byte
	for n := 1; n <= entries; n++ {
		mutations := []logentry.Mutation{put(string(dataKey), strconv.Itoa(n))}
		if n%3 == 0 {
			mutations = append(mutations, put(string(catKey), strconv.Itoa(n)))
		}
		data = append(data, mustEncode(t, logentry.Entry{LeaderTime: t0, Mutations: mutations}))
	}
	m := newMachine(t)
	check := func(v *statemachine.View) error {
		value, found, err := v.Get(dataKey)
		if err != nil {
			return err
		}
		if v.LSN() > 0 && (!found || string(value) != strconv.Itoa(int(v.LSN()))) {
			return fmt.Errorf("the View at LSN %d reads the data %q", v.LSN(), value)
		}
		value, found, err = v.Get(catKey)
		if err != nil {
			return err
		}
		want := v.LSN() / 3 * 3
		if v.CatalogVersion() != want || want > 0 && (!found || string(value) != strconv.Itoa(int(want))) {
			return fmt.Errorf("the View at LSN %d gives the catalog version %d and reads the catalog %q, want %d", v.LSN(), v.CatalogVersion(), value, want)
		}
		return nil
	}
	err := testworkers.Start(1+readers, func(i int) error {
		if i == 0 {
			for n, d := range data {
				if err := m.Apply(logentry.LSN(n+1), d); err != nil {
					return err
				}
			}
			return nil
		}
		for range viewsPerReader {
			v, err := m.Views().View()
			if err != nil {
				return err
			}
			err = check(v)
			last := v.LSN() == entries
			if cerr := v.Close(); cerr != nil {
				err = errors.Join(err, cerr)
			}
			if err != nil || last {
				return err
			}
		}
		return nil
	}).Wait()
	if err != nil {
		t.Fatal(err)
	}
}

// TestARecordOfAnOlderBuildStartsAtTheCatalogVersion0 opens a Machine on a
// state whose applied record has no catalog version, as an older build wrote
// it. The Machine starts with the catalog version 0, which names the catalog
// of that state, and moves to the LSN of the next entry that changes the
// catalog.
func TestARecordOfAnOlderBuildStartsAtTheCatalogVersion0(t *testing.T) {
	fsys := vfs.NewMem()
	var b kv.Batch
	b.Set([]byte(catalogKey(keys.Descriptor, "d")), []byte("old"))
	b.SetApplied(marshal(t, &internalv1.AppliedRecord{Lsn: 5, LeaderTime: timestamppb.New(t0)}))
	writeRoot(t, fsys, &b)
	m := openMachine(t, fsys, smallSegments)
	v := view(t, m)
	defer closeView(t, v)
	if m.AppliedLSN() != 5 || m.CatalogVersion() != 0 || v.CatalogVersion() != 0 {
		t.Fatalf("after Open, the Machine is at LSN %d with the catalog version %d, and a View gives the catalog version %d; want 5, 0, and 0", m.AppliedLSN(), m.CatalogVersion(), v.CatalogVersion())
	}
	if got := catalogIn(t, v); got[catalogKey(keys.Descriptor, "d")] != "old" {
		t.Errorf("the View at the catalog version 0 reads the catalog %q", got)
	}
	applyAll(t, m, entry{t0.Add(time.Second), []logentry.Mutation{put(catalogKey(keys.TableRow, "r"), "6")}})
	if m.CatalogVersion() != 0 {
		t.Errorf("after an entry of data, the catalog version is %d, want 0", m.CatalogVersion())
	}
	applyAll(t, m, entry{t0.Add(time.Second), []logentry.Mutation{put(catalogKey(keys.Descriptor, "d"), "new")}})
	if m.CatalogVersion() != 7 {
		t.Errorf("after an entry that writes the catalog at LSN 7, the catalog version is %d, want 7", m.CatalogVersion())
	}
}
