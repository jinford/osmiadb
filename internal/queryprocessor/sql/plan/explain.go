package plan

// Explain is the plan of EXPLAIN: the plan of its statement, which does not
// run. Reads of Of gives the rows of EXPLAIN.
type Explain struct {
	Of Plan
}

func (*Explain) planned() {}
