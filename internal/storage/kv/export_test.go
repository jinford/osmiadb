package kv

import "github.com/cockroachdb/pebble/v2"

// Checkpoint makes a checkpoint of the Pebble under s in the directory dir:
// a copy of the files of Pebble at one point. The Store makes no checkpoint
// itself, so the contract test reaches Pebble through this function.
func Checkpoint(s Store, dir string) error { return s.(*pebbleStore).db.Checkpoint(dir) }

// LevelsOfRangeDeletions returns the levels of Pebble under s that have a
// file that holds a delete of a range, each level once, in order.
func LevelsOfRangeDeletions(s Store) []int {
	levels, err := s.(*pebbleStore).db.SSTables(pebble.WithProperties())
	if err != nil {
		panic(err)
	}
	var out []int
	for i, level := range levels {
		for _, f := range level {
			if f.Properties.NumRangeDeletions > 0 {
				out = append(out, i)
				break
			}
		}
	}
	return out
}

// MaxDeletedRanges is the largest number of deleted ranges that wait for
// their compaction.
const MaxDeletedRanges = maxDeletedRanges

// WaitingRanges returns the number of the deleted ranges of s that wait for
// their compaction.
func WaitingRanges(s Store) int {
	p := s.(*pebbleStore)
	p.mu.Lock()
	defer p.mu.Unlock()
	return len(p.waiting)
}
