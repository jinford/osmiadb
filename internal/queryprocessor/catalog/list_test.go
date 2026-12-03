package catalog

import (
	"errors"
	"fmt"
	"slices"
	"testing"
)

// scanOf returns a Scan of the keys of kv, each with its value.
func scanOf(kv map[string][]byte) Scan {
	return func(lower, upper []byte, fn func(key, value []byte) error) error {
		var keys []string
		for k := range kv {
			if k >= string(lower) && (upper == nil || k < string(upper)) {
				keys = append(keys, k)
			}
		}
		slices.Sort(keys)
		for _, k := range keys {
			if err := fn([]byte(k), kv[k]); err != nil {
				return err
			}
		}
		return nil
	}
}

// nameTarget returns the value of a name key of the object t.
func nameTarget(t *testing.T, target NameTarget) []byte {
	t.Helper()
	v, err := EncodeNameTarget(target)
	if err != nil {
		t.Fatal(err)
	}
	return v
}

// Names lists the names of one namespace in the byte order of the names,
// with their objects, and no name of another namespace, also of the
// namespaces with the IDs next to it. The names of the namespaces are the
// names in NoNamespace. An error of fn stops the list, and a name key whose
// value does not decode fails it.
func TestNamesListsTheNamesOfOneNamespace(t *testing.T) {
	kv := map[string][]byte{
		string(NameKey(NoNamespace, PublicName)): nameTarget(t, NameTarget{Kind: KindNamespace, ID: PublicID}),
		string(NameKey(NoNamespace, "billing")):  nameTarget(t, NameTarget{Kind: KindNamespace, ID: 7}),
		string(NameKey(PublicID, "zeta")):        nameTarget(t, NameTarget{Kind: KindTable, ID: 3}),
		string(NameKey(PublicID, "alpha")):       nameTarget(t, NameTarget{Kind: KindTable, ID: 4}),
		string(NameKey(PublicID, "alpha_2")):     nameTarget(t, NameTarget{Kind: KindTable, ID: 5}),
		string(NameKey(2, "other")):              nameTarget(t, NameTarget{Kind: KindTable, ID: 6}),
		string(NameKey(7, "invoices")):           nameTarget(t, NameTarget{Kind: KindTable, ID: 8}),
		string(DescriptorKey(3)):                 {1},
		string(IDCounterKey()):                   {2},
	}
	list := func(ns ObjectID) []string {
		t.Helper()
		var got []string
		err := scanOf(kv).Names(ns, func(name string, target NameTarget) error {
			got = append(got, fmt.Sprintf("%s=%s/%d", name, target.Kind, target.ID))
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	if got, want := list(NoNamespace), []string{"billing=namespace/7", "public=namespace/1"}; !slices.Equal(got, want) {
		t.Errorf("the names of the namespaces are %q, want %q", got, want)
	}
	if got, want := list(PublicID), []string{"alpha=table/4", "alpha_2=table/5", "zeta=table/3"}; !slices.Equal(got, want) {
		t.Errorf("the names in public are %q, want %q", got, want)
	}
	if got := list(9); len(got) != 0 {
		t.Errorf("the names in a namespace with no name are %q, want none", got)
	}

	stop := errors.New("stop")
	n := 0
	err := scanOf(kv).Names(PublicID, func(string, NameTarget) error { n++; return stop })
	if !errors.Is(err, stop) || n != 1 {
		t.Errorf("Names with an fn that fails = %v after %d calls, want the error of fn after 1 call", err, n)
	}
	kv[string(NameKey(PublicID, "broken"))] = []byte{0xff}
	if err := scanOf(kv).Names(PublicID, func(string, NameTarget) error { return nil }); err == nil {
		t.Error("Names over a name key whose value does not decode succeeded")
	}
}
