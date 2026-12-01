package kv

// RangeDeletionsLast returns a copy of b in which each delete of a range
// comes after the other writes of b. A store with a deliberate defect of the
// tests writes it in place of b, so that a delete of a range removes the
// sets that come after it in the same batch.
func RangeDeletionsLast(b *Batch) *Batch {
	out := &Batch{applied: b.applied}
	for _, last := range []bool{false, true} {
		for _, o := range b.ops {
			if o.ranged == last {
				out.ops = append(out.ops, o)
			}
		}
	}
	return out
}
