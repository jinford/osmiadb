package adjudicator

import (
	"context"
	"sync"

	"github.com/osmiadb/osmia/internal/commitrequest"
	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/format/logentry"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
)

// The counters of the AUTO_INCREMENT columns give their numbers outside the
// transactions. A transaction takes a number from the Adjudicator, and not
// from the state of its snapshot, so the number is not a read of the
// transaction, and two transactions that insert at the same time do not
// conflict on the counter. The Adjudicator holds each counter that the term
// uses by its key. The key is opaque bytes, as the ranges are.
//
// In a term, a counter never gives a number twice, and gives its numbers in
// increasing order. A later term gives no number of a committed row, and no
// number that a client saw. The commit of a transaction that took a number
// or raised a counter writes the counter with a mark of the value Counter.
// The Adjudicator fills the mark when it appends the entry, with the highest
// number that the counter gave, or more. So the state after the entry of a
// row holds a counter at or above the number of the row, and a later term
// gives numbers above it. A batch shows its numbers to nobody before its
// commit: it returns its results after the commit. An interactive
// transaction shows the result of each statement before its commit, so the
// Query Processor saves the numbers that a statement took with SaveNumbers
// before it returns the result. A save writes saveAhead more numbers than it
// needs, so that the next statements need no entry of their own. A later
// term can give again a number of a batch that did not commit, which nobody
// saw.
//
// An entry that deletes keys can delete counters: the drop of a table and the
// purge of a tenant do. After such an entry, the Adjudicator no longer holds
// the counters whose keys it deleted, and reads a counter again only from a
// state at that entry or after it. When the Adjudicator holds more than
// maxHeldCounters, it lets go of each counter whose value an entry wrote, and
// reads such a counter again only from a state at that entry or after it.

// maxHeldCounters is the number of the counters above which the Adjudicator
// lets go of the counters whose values an entry wrote.
const maxHeldCounters = 1 << 16

// saveAhead is the number of the numbers after the number of a save that the
// entry of the save writes to the counter.
const saveAhead = 32

// counters holds the counters that the term uses. Its methods are safe for
// concurrent use.
type counters struct {
	mu   sync.Mutex
	held map[string]*counter
	// max is the number of the counters above which the Adjudicator lets
	// go of the counters whose values an entry wrote: maxHeldCounters.
	max int
	// floor is an LSN from which each state holds the value of each counter
	// that the Adjudicator does not hold: the LSN of the last entry that
	// deleted keys, of the last entry that wrote a counter that the
	// Adjudicator let go, or of the last entry before the term.
	floor logentry.LSN
}

// counter is one counter that the Adjudicator holds.
type counter struct {
	// taken is the highest number that the counter gave or that a writer
	// raised it to, or the value of the counter in the state from which the
	// Adjudicator read it.
	taken uint64
	// reserved is the highest number that a save asked an entry to write.
	reserved uint64
	// limit is the highest number of the counter.
	limit uint64
	// written is the value that the last entry of the counter wrote, and at
	// is the LSN of that entry. Before the first entry, they are the value
	// and the LSN of the state from which the Adjudicator read the counter.
	written uint64
	at      logentry.LSN
}

// high returns the value that an entry of c writes: at least each number
// that c gave, and each number that a save reserved.
func (c *counter) high() uint64 { return max(c.taken, c.reserved) }

// filled is the value that a mark of the value Counter wrote to a counter.
type filled struct {
	c     *counter
	value uint64
}

// TakeNumber returns the next number of the counter at key: one more than the
// highest number that the counter gave or that a writer raised it to. The
// counter never gives the number again. TakeNumber returns 0 when that
// number would be above limit, the highest number of the counter. When the
// Adjudicator does not hold the counter, TakeNumber reads it with read. It
// fails with the error of read.
func (a *Adjudicator) TakeNumber(key []byte, limit uint64, read commitrequest.ReadCounter) (uint64, error) {
	var n uint64
	err := a.counters.use(key, limit, read, func(c *counter) {
		if c.taken < c.limit {
			c.taken++
			n = c.taken
		}
	})
	return n, err
}

// RaiseCounter raises the counter at key to n when the counter gave no
// number as high as n, so that it gives the numbers after n. A writer that
// writes the number n itself raises the counter. The commit of the writer
// writes the counter with a mark of the value Counter. When the Adjudicator
// does not hold the counter, RaiseCounter reads it with read, as TakeNumber
// does.
func (a *Adjudicator) RaiseCounter(key []byte, limit, n uint64, read commitrequest.ReadCounter) error {
	return a.counters.use(key, limit, read, func(c *counter) { c.taken = max(c.taken, min(n, c.limit)) })
}

// SaveNumbers returns when a committed entry holds the counter of each save
// at the number of the save or above it, so that no later term gives the
// number again, and the caller can show the number. When the Adjudicator
// appended such an entry before, SaveNumbers waits until the Journal
// committed it. Otherwise it appends an entry that writes the counters with
// their marks, and waits for it. A counter that the Adjudicator no longer
// holds has its value in an entry at or before the floor, unless an entry
// deleted it.
//
// SaveNumbers fails with the error of ctx when ctx ends first, and with
// LEADER_UNAVAILABLE when the Journal is closed or does not confirm the
// entry. The caller then does not show the numbers: a later term can give
// them again.
func (a *Adjudicator) SaveNumbers(ctx context.Context, saves []commitrequest.Save) error {
	marks, wait := a.counters.reserve(saves)
	own := len(marks) > 0
	if own {
		if err := a.lock(ctx); err != nil {
			return err
		}
		now := a.clock.Now()
		mutations, filled := a.fill(nil, marks, now)
		lsn, err := a.append(ctx, now, mutations)
		if err == nil {
			a.counters.appended(lsn, filled, nil)
		}
		a.unlock()
		if err != nil {
			return err
		}
		wait = lsn
	}
	if wait == 0 {
		return nil
	}
	wctx, stop := a.waits.until(ctx)
	err := a.journal.WaitCommitted(wctx, wait)
	stop()
	if own {
		a.waits.done(wait)
	}
	switch {
	case err == nil:
		return nil
	case ctx.Err() != nil:
		return ctx.Err()
	}
	return dberr.New(reasons.LeaderUnavailable, "the log layer did not confirm the entry that saves the counters of AUTO_INCREMENT, so the statement shows no number that a later leader could give again")
}

// use calls fn with the counter at key, under mu. When the Adjudicator does
// not hold the counter, use reads it with read, from a state at the floor or
// after it, and holds it with the highest number limit. When an entry
// raised the floor above the state of the read meanwhile, use reads again.
func (cs *counters) use(key []byte, limit uint64, read commitrequest.ReadCounter, fn func(*counter)) error {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	for {
		if c, ok := cs.held[string(key)]; ok {
			fn(c)
			return nil
		}
		floor := cs.floor
		cs.mu.Unlock()
		value, at, err := read(floor)
		cs.mu.Lock()
		if err != nil {
			return err
		}
		if _, ok := cs.held[string(key)]; !ok && at >= cs.floor {
			cs.hold(string(key), &counter{taken: value, limit: limit, written: value, at: at})
		}
	}
}

// hold holds the counter c at key. When the Adjudicator holds max counters
// or more, it first lets go of each counter whose value an entry wrote, and
// raises the floor to the LSN of that entry. The caller holds mu.
func (cs *counters) hold(key string, c *counter) {
	if len(cs.held) >= cs.max {
		for k, h := range cs.held {
			if h.high() == h.written {
				delete(cs.held, k)
				cs.floor = max(cs.floor, h.at)
			}
		}
	}
	cs.held[key] = c
}

// value returns the counter at key and the value that a mark of the counter
// writes now, or nil when the Adjudicator does not hold the counter.
func (cs *counters) value(key []byte) (*counter, uint64) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	c, ok := cs.held[string(key)]
	if !ok {
		return nil, 0
	}
	return c, c.high()
}

// appended records that the entry at lsn, which the Journal took, wrote each
// counter of filled with its value, and had the mutations mutations. Then
// the Adjudicator lets go of each counter whose key a mutation deletes, and
// raises the floor to lsn when a mutation deletes keys.
func (cs *counters) appended(lsn logentry.LSN, filled []filled, mutations []logentry.Mutation) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	for _, f := range filled {
		f.c.written, f.c.at = f.value, lsn
	}
	var ranges []commitrequest.Range
	for _, m := range mutations {
		switch m := m.(type) {
		case logentry.TableDelete:
			delete(cs.held, string(m.Key))
			cs.floor = lsn
		case logentry.TableDeleteRange:
			ranges = append(ranges, commitrequest.Range{Lower: m.Lower, Upper: m.Upper})
			cs.floor = lsn
		}
	}
	if len(ranges) == 0 {
		return
	}
	deleted := newRangeSet(ranges)
	for k := range cs.held {
		if deleted.holds(commitrequest.Point([]byte(k))) {
			delete(cs.held, k)
		}
	}
}

// reserve returns the marks of the saves whose numbers no entry wrote: the
// reserved number of each such counter becomes saveAhead numbers after the
// number of the save, or its highest number. It also returns the LSN of the
// last entry that wrote the numbers of the other saves.
func (cs *counters) reserve(saves []commitrequest.Save) ([]commitrequest.Mark, logentry.LSN) {
	cs.mu.Lock()
	defer cs.mu.Unlock()
	var marks []commitrequest.Mark
	var wait logentry.LSN
	for _, s := range saves {
		c, ok := cs.held[string(s.Mark.Key)]
		switch {
		case !ok:
			wait = max(wait, cs.floor)
		case c.written >= s.Number:
			wait = max(wait, c.at)
		default:
			upTo := c.limit
			if c.limit >= saveAhead && s.Number < c.limit-saveAhead {
				upTo = s.Number + saveAhead
			}
			c.reserved = max(c.reserved, upTo)
			marks = append(marks, s.Mark)
		}
	}
	return marks, wait
}
