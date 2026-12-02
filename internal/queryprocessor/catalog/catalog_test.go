package catalog

import (
	"testing"

	"github.com/osmiadb/osmia/internal/logentry"
	"github.com/osmiadb/osmia/internal/sql/catalog"
)

// state is a state of the catalog in memory, which counts its reads.
type state struct {
	values map[string][]byte
	reads  int
}

// stateWith returns a state with the namespace public, whose definition has
// the ID catalog.PublicID.
func stateWith(t *testing.T) *state {
	t.Helper()
	descriptor, err := catalog.EncodeDescriptor(&catalog.Namespace{ID: catalog.PublicID})
	if err != nil {
		t.Fatal(err)
	}
	target, err := catalog.EncodeNameTarget(catalog.NameTarget{Kind: catalog.KindNamespace, ID: catalog.PublicID})
	if err != nil {
		t.Fatal(err)
	}
	return &state{values: map[string][]byte{
		string(catalog.DescriptorKey(catalog.PublicID)):                  descriptor,
		string(catalog.NameKey(catalog.NoNamespace, catalog.PublicName)): target,
	}}
}

func (s *state) get(key []byte) ([]byte, bool, error) {
	s.reads++
	v, ok := s.values[string(key)]
	return v, ok, nil
}

// A Version reads and decodes an object at its first use, and gives the
// decoded object at each later use, also to another snapshot of the
// version. It keeps no name that no object has.
func TestAVersionDecodesEachObjectOnce(t *testing.T) {
	vs := NewVersions()
	v := vs.Take(3)
	first, second := stateWith(t), stateWith(t)
	for _, s := range []*state{first, second} {
		r := v.Reader(s.get)
		target, found, err := r.Name(catalog.NoNamespace, catalog.PublicName)
		if err != nil || !found || target != (catalog.NameTarget{Kind: catalog.KindNamespace, ID: catalog.PublicID}) {
			t.Fatalf("the name public gives %+v, %t, %v", target, found, err)
		}
		d, found, err := r.Descriptor(catalog.PublicID)
		if err != nil || !found || d.Object() != target {
			t.Fatalf("the definition of public gives %v, %t, %v", d, found, err)
		}
		if _, found, err := r.Name(catalog.NoNamespace, "none"); found || err != nil {
			t.Fatalf("the name none gives %t, %v, want no object", found, err)
		}
	}
	if first.reads != 3 || second.reads != 1 {
		t.Errorf("the first snapshot read %d keys and the second %d, want 3 and 1: the second reads only the name that no object has", first.reads, second.reads)
	}
	if v.Version() != 3 {
		t.Errorf("the version is %d, want 3", v.Version())
	}
	vs.Release(v)
}

// Versions keeps the newest version, and each version that a snapshot
// holds. A version older than the newest one is dropped when no snapshot
// holds it, and a version that a snapshot takes again after that is a new
// one, which decodes again.
func TestVersionsKeepsTheNewestVersionAndTheHeldOnes(t *testing.T) {
	vs := NewVersions()
	check := func(when string, want int) {
		t.Helper()
		if n := vs.Len(); n != want {
			t.Errorf("%s, Versions keeps %d versions, want %d", when, n, want)
		}
	}
	check("at first", 0)
	a := vs.Take(5)
	b := vs.Take(5)
	if a != b {
		t.Fatal("two snapshots of the version 5 got two versions")
	}
	check("after two snapshots of the version 5", 1)
	vs.Release(a)
	vs.Release(b)
	check("after their ends, the version 5 is the newest", 1)
	if c := vs.Take(5); c != a {
		t.Error("a later snapshot of the newest version got another version")
	} else {
		vs.Release(c)
	}

	held := vs.Take(5)
	newer := vs.Take(8)
	check("while a snapshot holds the version 5 and another the version 8", 2)
	vs.Release(held)
	check("after the end of the snapshot of the version 5", 1)
	vs.Release(newer)
	check("after the end of the snapshot of the version 8, the newest", 1)

	// A snapshot that took its view before the version 8, and takes its
	// catalog after it, gets a version 5 of its own.
	late := vs.Take(5)
	if late == a {
		t.Error("a snapshot of the dropped version 5 got the dropped version")
	}
	check("while a late snapshot holds the version 5", 2)
	vs.Release(late)
	check("after the end of the late snapshot", 1)

	newest := vs.Take(9)
	check("after a snapshot of the version 9, with no holder of the version 8", 1)
	vs.Release(newest)
	if v := vs.Take(logentry.LSN(9)); v != newest {
		t.Error("the newest version 9 was dropped after its last holder ended")
	} else {
		vs.Release(v)
	}
}

// Versions keeps at most one version more than the snapshots that hold
// one. Each of 1,000 snapshots holds a version of its own, and a snapshot of
// a newer version ends: Versions keeps 1,001 versions, and a take never
// fails. When the holders end, it keeps only the newest version.
func TestVersionsKeepsOneVersionMoreThanTheHolders(t *testing.T) {
	const holders = 1000
	vs := NewVersions()
	held := make([]*Version, holders)
	for i := range held {
		held[i] = vs.Take(logentry.LSN(i + 1))
	}
	vs.Release(vs.Take(holders + 1))
	if n := vs.Len(); n != holders+1 {
		t.Errorf("with %d holders of older versions, Versions keeps %d versions, want %d", holders, n, holders+1)
	}
	for _, v := range held {
		vs.Release(v)
	}
	if n := vs.Len(); n != 1 {
		t.Errorf("after the ends of the holders, Versions keeps %d versions, want 1", n)
	}
}
