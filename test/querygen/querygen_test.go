package querygen_test

import (
	"math/rand/v2"
	"os"
	"testing"

	"github.com/osmiadb/osmia/internal/queryprocessor/sql/syntax"
	"github.com/osmiadb/osmia/internal/testkit/leakcheck"
	"github.com/osmiadb/osmia/test/querygen"
)

func TestMain(m *testing.M) {
	os.Exit(leakcheck.Run(m))
}

// Every generated query and transformed form parses with the SQL grammar.
func TestGeneratedQueriesParse(t *testing.T) {
	for seed := range uint64(8) {
		g := querygen.New(rand.New(rand.NewPCG(seed+1, seed+101)))
		g.Schema()
		for _, c := range g.Cases(10) {
			if _, err := syntax.Parse(c.Query); err != nil {
				t.Fatalf("seed %d (%s): parse query %q: %v", seed, c.Transformation, c.Query, err)
			}
			for _, f := range c.Forms {
				for _, stmt := range f.Statements {
					if _, err := syntax.Parse(stmt); err != nil {
						t.Fatalf("seed %d (%s / %s): parse form %q: %v", seed, c.Transformation, f.Name, stmt, err)
					}
				}
			}
		}
	}
}
