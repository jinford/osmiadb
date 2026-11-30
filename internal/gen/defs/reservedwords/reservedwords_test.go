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
