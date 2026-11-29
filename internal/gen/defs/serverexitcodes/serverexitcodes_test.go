package serverexitcodes

import "testing"

func TestCodes(t *testing.T) {
	for want, c := range []Item{Code0, Code1, Code2} {
		if c.Code() != want || c.Meaning() == "" {
			t.Errorf("Code%d has the code %d and the meaning %q", want, c.Code(), c.Meaning())
		}
	}
}
