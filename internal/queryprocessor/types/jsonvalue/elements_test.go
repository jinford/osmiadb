package jsonvalue

import (
	"slices"
	"testing"
)

// Elements gives the kind of each element of an array, the number as the
// document writes it, and the characters of a string.
func TestElementsReadsTheElementsOfAnArray(t *testing.T) {
	doc := mustParse(t, `[1.50e3, "a\u0041\n", true, false, null, {"b": 1, "a": [2]}, [3, [4]], -0, ""]`)
	seq, ok := Elements(doc)
	if !ok {
		t.Fatalf("Elements(%s) is not an array", doc)
	}
	want := []Element{
		{Kind: Number, Text: "1.50e3"},
		{Kind: String, Text: "aA\n"},
		{Kind: Bool, Text: "true"},
		{Kind: Bool, Text: "false"},
		{Kind: Null},
		{Kind: Object},
		{Kind: Array},
		{Kind: Number, Text: "-0"},
		{Kind: String},
	}
	if got := slices.Collect(seq); !slices.Equal(got, want) {
		t.Errorf("Elements(%s) = %+v, want %+v", doc, got, want)
	}
	var first []Element
	for e := range seq {
		first = append(first, e)
		if len(first) == 2 {
			break
		}
	}
	if !slices.Equal(first, want[:2]) {
		t.Errorf("the first two elements of %s are %+v, want %+v", doc, first, want[:2])
	}
	if seq, ok := Elements(mustParse(t, ` [ ] `)); !ok || len(slices.Collect(seq)) != 0 {
		t.Errorf("Elements of an empty array = %t, want no element", ok)
	}
}

// A document that is not an array has no elements.
func TestElementsOfAValueThatIsNotAnArray(t *testing.T) {
	for _, in := range []string{`{"a": [1]}`, `1`, `"[1]"`, `null`, `true`} {
		if _, ok := Elements(mustParse(t, in)); ok {
			t.Errorf("Elements(%s) is an array, want not", in)
		}
	}
}
