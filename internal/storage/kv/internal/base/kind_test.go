package base

import "testing"

func TestTheKindsHaveTheNumbersOfTheFiles(t *testing.T) {
	// The files hold these numbers, so a change of a number breaks the
	// files that a build wrote before.
	cases := []struct {
		k    Kind
		n    uint8
		name string
	}{{KindValue, 1, "value"}, {KindDelete, 2, "delete mark"}, {KindValueRef, 3, "value reference"}}
	for _, c := range cases {
		if uint8(c.k) != c.n || !c.k.Valid() || c.k.String() != c.name {
			t.Errorf("the kind %s has the number %d and Valid %t, want %d and true", c.k, uint8(c.k), c.k.Valid(), c.n)
		}
	}
	for _, k := range []Kind{0, 4, 255} {
		if k.Valid() {
			t.Errorf("Kind(%d) is valid", k)
		}
		if k.String() == "" {
			t.Errorf("Kind(%d) has no name", k)
		}
	}
}
