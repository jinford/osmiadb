package txn

import (
	"bytes"

	"github.com/osmiadb/osmia/internal/format/logentry"
)

// delRange records the delete of every key from lower up to upper: the keys
// at the snapshot, and the writes of the transaction in the range before the
// call, which it forgets. A key that the transaction writes after the call
// stays. The buffer keeps lower and upper.
func (b *buffer) delRange(lower, upper []byte) {
	for _, k := range b.keys(lower, upper) {
		b.acct.Unwrite([]byte(k), b.writes[k].value)
		delete(b.writes, k)
	}
	b.ranges = append(b.ranges, logentry.TableDeleteRange{Lower: lower, Upper: upper})
}

// dropped reports whether key is in a range that the transaction deleted.
func (b *buffer) dropped(key []byte) bool {
	for _, r := range b.ranges {
		if bytes.Compare(key, r.Lower) >= 0 && bytes.Compare(key, r.Upper) < 0 {
			return true
		}
	}
	return false
}

// DeleteRange removes every key from lower up to upper: the keys at the
// snapshot, and the keys that tx wrote before the call. A key that tx writes
// after the call stays. tx keeps lower and upper.
func (t *Tx) DeleteRange(lower, upper []byte) {
	t.writes.delRange(lower, upper)
	t.wrote(logentry.TableDeleteRange{Lower: lower, Upper: upper})
}

// Wrote reports whether tx wrote key: a Put or a Delete of key that no later
// DeleteRange removed.
func (t *Tx) Wrote(key []byte) bool {
	_, ok := t.writes.get(key)
	return ok
}
