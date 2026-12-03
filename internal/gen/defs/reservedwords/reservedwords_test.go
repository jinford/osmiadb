package reservedwords

import "testing"

func TestLookup(t *testing.T) {
	tests := []struct {
		in   string
		want bool
	}{
		{"SELECT", true},
		{"CONSTRAINT", true},
		{"select", false},
		{"EMIT", false},
		{"", false},
	}
	for _, tt := range tests {
		w, ok := Lookup([]byte(tt.in))
		if ok != tt.want || (ok && w != tt.in) {
			t.Errorf("Lookup(%q) = %q, %v, want %v", tt.in, w, ok, tt.want)
		}
	}
}

func TestEveryWordFitsInMaxLen(t *testing.T) {
	for w := range words {
		if len(w) > MaxLen {
			t.Errorf("the reserved word %s is longer than MaxLen %d", w, MaxLen)
		}
	}
}

func TestLookupAllocatesNothing(t *testing.T) {
	upper := []byte("SELECT")
	if n := testing.AllocsPerRun(100, func() { Lookup(upper) }); n != 0 {
		t.Errorf("Lookup allocates %v times, want 0", n)
	}
}

func TestAllHoldsTheWordsThatLookupFinds(t *testing.T) {
	all := All()
	if len(all) != len(words) {
		t.Errorf("All returns %d words, want %d", len(all), len(words))
	}
	for _, w := range all {
		if got, ok := Lookup([]byte(w)); !ok || got != w {
			t.Errorf("Lookup(%q) = %q, %v, want the word", w, got, ok)
		}
	}
	all[0] = "CHANGED"
	if All()[0] == "CHANGED" {
		t.Error("a change to the result of All changes the list")
	}
}
