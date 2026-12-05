package harness

import (
	"fmt"
	"maps"
	"math"
	"slices"
	"time"

	"github.com/osmiadb/osmia/internal/format/keyspace"
	"github.com/osmiadb/osmia/internal/format/logentry"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
)

// The checks of the idempotency keys run on the history and the committed
// entries of a run on a server, as a part of CheckTransactions. The requests
// of one key of one tenant are the sends of one transaction: they have the
// same statements, and so the same marker. The marker of a committed entry
// names the key, and the entry belongs to one send of the key: the send that
// ran and committed. The other sends got the first response replayed, got
// an error, ran before that send and did not commit, or have an unknown
// outcome.
//
// TX-6 says that the requests of the key take effect at most once while the
// record of the key is valid, and that a resend gets the first response.
// The record of a key that a commit at the leader time T wrote is valid
// while the leader time is before T plus the TTL, and until a PURGE TENANT
// of its tenant removes it. The leader time is the
// same at the leader and in the entries, and it does not go back (TX-7), so
// the leader times of the entries bound the leader time at which a send
// read the record: not before the leader time of the latest commit of a
// transaction that succeeded before the send started, and not after the
// leader time of a commit of a transaction that started after the send
// ended. The checks of TX-6:
//
//   - The marker of a key is committed at most once.
//   - A send that started after a transaction that succeeded and whose
//     commit is at the LSN of the commit of the key or later, and that read
//     the record before its expiry, gets the first response replayed: it
//     does not run again.
//   - A send that read the record after its expiry, or after a purge of its
//     tenant, does not get it replayed.
//   - The replayed responses of the batches of a key are the first
//     response: the response of the send that ran and committed, when its
//     client got it, and otherwise the same response for each.
//   - A send that got the first response replayed has its marker committed.
//   - No send gets IDEMPOTENCY_KEY_REUSED: the load sends no other request
//     with a key that it used in a tenant.
//
// The committed entry of a send with a key writes the record of the key,
// and no other record (TX-2). An entry without a marker can only delete
// records, as the removal of the expired records does.

// keyGroup is the sends of one idempotency key of one tenant, in the order
// of their starts.
type keyGroup struct {
	tenant, key string
	ttl         time.Duration
	method      string
	ops         []int
	marker      int64
}

// groupKeys puts each operation with an idempotency key in the group of its
// key and tenant, and gives each send of a group the marker of the group.
// It fails when the sends of a group have different methods, TTLs, or
// markers, or when two groups have one marker: the load does not send such
// requests.
func (c *txChecker) groupKeys() error {
	c.group = make([]int, len(c.ops))
	index := map[[2]string]int{}
	for i, op := range c.ops {
		c.group[i] = -1
		req := op.Request
		if req.Key == "" {
			continue
		}
		id := [2]string{req.Tenant, req.Key}
		g, ok := index[id]
		if !ok {
			g = len(c.groups)
			index[id] = g
			c.groups = append(c.groups, keyGroup{tenant: req.Tenant, key: req.Key, ttl: req.ttl(), method: req.Method})
		}
		kg := &c.groups[g]
		if req.ttl() != kg.ttl || req.Method != kg.method {
			return fmt.Errorf("operation %d sends the key %q of the tenant %q with another TTL or method than operation %d", op.ID, req.Key, req.Tenant, c.ops[kg.ops[0]].ID)
		}
		if m := c.marker[i]; m != 0 {
			if kg.marker != 0 && kg.marker != m {
				return fmt.Errorf("operation %d sends the key %q of the tenant %q with the marker %d, and operation %d with the marker %d", op.ID, req.Key, req.Tenant, m, c.ops[kg.ops[0]].ID, kg.marker)
			}
			kg.marker = m
		}
		kg.ops = append(kg.ops, i)
		c.group[i] = g
	}
	for g, kg := range c.groups {
		for _, i := range kg.ops {
			c.marker[i] = kg.marker
		}
		if kg.marker == 0 {
			continue
		}
		if prev, ok := c.byMarker[kg.marker]; ok && c.group[prev] != g {
			return fmt.Errorf("operations %d and %d have the same marker %d, and they are not of one key", c.ops[prev].ID, c.ops[kg.ops[0]].ID, kg.marker)
		}
		c.byMarker[kg.marker] = c.representative(g)
	}
	return nil
}

// sends returns the operations whose marker is the marker of operation i:
// the sends of its key, or i alone.
func (c *txChecker) sends(i int) []int {
	if g := c.group[i]; g >= 0 {
		return c.groups[g].ops
	}
	return []int{i}
}

// sentMarker reports whether operation i sent the statement that inserts its
// marker or carried its DDL marker key. A Transaction that got the first
// response replayed sent none.
func (c *txChecker) sentMarker(i int) bool {
	if op := c.ops[i]; op.Request.Tenant == "" {
		if m, ok := parseDDLMarker(op.Request.Key); ok && m == c.marker[i] {
			return true
		}
	}
	for j, s := range c.ops[i].Request.Steps {
		if m, ok, err := markerOf(c.statements[i][j], s.Params); err == nil && ok && m == c.marker[i] {
			return true
		}
	}
	return false
}

// representative returns the send of the group g whose statements the
// checks of its commit run: the send that ran and committed, when it is
// known, and otherwise the first send that sent the marker. The sends of a
// key send the same statements.
func (c *txChecker) representative(g int) int {
	if e := c.executor(g); e >= 0 {
		return e
	}
	for _, i := range c.groups[g].ops {
		if c.sentMarker(i) {
			return i
		}
	}
	return c.groups[g].ops[0]
}

// executor returns the send of the group g that ran and committed, or -1
// when the history does not show which one: the one send that succeeded
// without a replay, or else the one send that sent the marker, has no
// replay, and has an unknown outcome.
func (c *txChecker) executor(g int) int {
	var ok, unknown []int
	for _, i := range c.groups[g].ops {
		op := c.ops[i]
		switch {
		case replayed(op) || !c.sentMarker(i):
		case op.Outcome == OK:
			ok = append(ok, i)
		case op.Outcome == Unknown:
			unknown = append(unknown, i)
		}
	}
	switch {
	case len(ok) == 1:
		return ok[0]
	case len(ok) == 0 && len(unknown) == 1:
		return unknown[0]
	}
	return -1
}

// canCommit reports whether a send of the group g can have committed: a send
// that succeeded without a replay, or whose outcome is unknown.
func (c *txChecker) canCommit(g int) bool {
	return slices.ContainsFunc(c.groups[g].ops, func(i int) bool {
		op := c.ops[i]
		return !replayed(op) && (op.Outcome == OK || op.Outcome == Unknown)
	})
}

// entryResults returns the results of the reads of the transaction of the
// commit that the operation i checks: those of i, or for a key, those of the
// send that ran and committed, or else the first response that a batch of
// the key got replayed.
func (c *txChecker) entryResults(i int) []StepResult {
	g := c.group[i]
	if g < 0 {
		return results(c.ops[i])
	}
	if e := c.executor(g); e >= 0 {
		return results(c.ops[e])
	}
	for _, j := range c.groups[g].ops {
		if op := c.ops[j]; replayed(op) && op.Request.Method == MethodExecuteTx {
			return op.Response.Results
		}
	}
	return nil
}

// started returns the index in the history of the earliest start of a send
// of the marker of operation i.
func (c *txChecker) started(i int) int {
	first := c.ops[i].Invoked
	for _, j := range c.sends(i) {
		first = min(first, c.ops[j].Invoked)
	}
	return first
}

// replayed reports whether op got the first response of its key replayed.
func replayed(op Op) bool { return op.Response != nil && op.Response.Replayed }

// recordKey returns the key of the record of the idempotency key of
// operation i, or nil for an operation without a key.
func (c *txChecker) recordKey(i int) ([]byte, error) {
	req := c.ops[i].Request
	if req.Key == "" {
		return nil, nil
	}
	kt := keyspace.NoTenant()
	if req.Tenant != "" {
		kt = keyspace.ForTenant(req.Tenant)
	}
	prefix, err := keyspace.IdempotencyKeyPrefix(kt)
	if err != nil {
		return nil, err
	}
	return append(prefix, req.Key...), nil
}

// checkRecords checks the records of the idempotency keys that the
// committed entry at lsn with the changes ch writes and deletes, for the
// transaction of operation i, or for no transaction when i is -1.
func (c *txChecker) checkRecords(lsn logentry.LSN, i int, ch *entryChanges) error {
	if i < 0 {
		if len(ch.records) > 0 {
			c.add("TX-2", "the committed entry at LSN %d has no marker, and writes %d records of idempotency keys, which only a transaction with a key writes", lsn, len(ch.records))
		}
		return nil
	}
	op := c.ops[i]
	want, err := c.recordKey(i)
	if err != nil {
		return fmt.Errorf("operation %d: %w", op.ID, err)
	}
	if want != nil {
		if _, ok := ch.records[string(want)]; !ok {
			c.add("TX-2", "the committed entry at LSN %d of the transaction of operation %d does not write the record of its idempotency key %q", lsn, op.ID, op.Request.Key)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(ch.records)) {
		if key != string(want) {
			c.add("TX-2", "the committed entry at LSN %d of the transaction of operation %d writes the record %x, which is not the record of its idempotency key", lsn, op.ID, key)
		}
	}
	for _, key := range ch.recordDeletes {
		c.add("TX-2", "the committed entry at LSN %d of the transaction of operation %d deletes the record %x of an idempotency key, which no statement of the transaction deletes", lsn, op.ID, key)
	}
	return nil
}

// ranAgain reports whether the server ran the send op of a key, and did not
// replay the first response: it succeeded with no replay, it failed with an
// error of the run of its request, or it is a Transaction that the server
// answered with begun, so that it sent statements.
func ranAgain(op Op) bool {
	switch {
	case replayed(op):
		return false
	case op.Outcome == OK:
		return true
	case op.Reason != "" && op.Reason != reasons.LeaderUnavailable.Reason():
		return true
	}
	return op.Request.Method == MethodTransaction && len(op.Request.Steps) > 0
}

// checkKeys checks TX-6 on the groups of the idempotency keys, and counts
// the scenes of the keys. done is what c.done returns.
func (c *txChecker) checkKeys(done []int) {
	if c.scenes == nil {
		c.scenes = Scenes{}
	}
	c.scenes.Add(Scenes{SceneResendUnknown: 0, SceneSameKeyAtOnce: 0, SceneResendAfterTTL: 0, SceneBeginWaitsForKey: 0, SceneSameKeyOtherTenant: 0})
	tenants := map[string]int{}
	for g, kg := range c.groups {
		for _, i := range kg.ops {
			if op := c.ops[i]; op.Reason == reasons.IdempotencyKeyReused.Reason() {
				c.add("TX-6", "operation %d got IDEMPOTENCY_KEY_REUSED for the key %q of the tenant %q, and each request of the key in the tenant is the same", op.ID, kg.key, kg.tenant)
			}
		}
		if slices.ContainsFunc(kg.ops, func(i int) bool { return c.ops[i].Outcome != Unknown }) {
			tenants[kg.key]++
		}
		c.countKeyScenes(kg)
		at := c.committed[kg.ops[0]]
		if len(at) != 1 {
			continue
		}
		lsn := at[0]
		expiry := c.leaderTime[lsn].Add(kg.ttl)
		purged := c.purgeAfter(kg.tenant, lsn)
		var first *Response
		if e := c.executor(g); e >= 0 && c.ops[e].Outcome == OK {
			first = c.ops[e].Response
		}
		for _, i := range kg.ops {
			op := c.ops[i]
			lower, upper, _ := c.window(i, done)
			after := lower > 0 && !c.leaderTime[lower].Before(expiry)
			if after {
				c.scenes[SceneResendAfterTTL]++
			}
			switch {
			case replayed(op) && after:
				c.add("TX-6", "operation %d got the first response of the key %q of the tenant %q replayed, and it started after the commit at LSN %d with the leader time %s, after the expiry %s of the record of the key", op.ID, kg.key, kg.tenant, lower, c.leaderTime[lower].UTC().Format(time.RFC3339Nano), expiry.UTC().Format(time.RFC3339Nano))
			case replayed(op) && purged > 0 && purged <= lower:
				c.add("TX-6", "operation %d got the first response of the key %q of the tenant %q replayed, and it started after PURGE TENANT of the tenant at LSN %d removed the record of the key", op.ID, kg.key, kg.tenant, purged)
			case purged > 0 && purged <= upper:
				// The send can have read the state after the purge, which
				// removed the record, and run again.
			case replayed(op) && op.Request.Method == MethodExecuteTx:
				if first == nil {
					first = op.Response
				}
				if d := diffResponses(first, op.Response, nil); d != "" {
					c.add("TX-6", "operation %d got a replayed response of the key %q of the tenant %q that is not the first response: it %s", op.ID, kg.key, kg.tenant, d)
				}
			case lsn <= lower && c.beforeExpiry(i, expiry, kg.ttl) && ranAgain(op):
				c.add("TX-6", "operation %d of the key %q of the tenant %q started after the commit of the key at LSN %d was visible, within the TTL, and the server ran it again: it ended with %s", op.ID, kg.key, kg.tenant, lsn, describeRun(op))
			}
		}
	}
	for _, n := range tenants {
		if n > 1 {
			c.scenes[SceneSameKeyOtherTenant]++
		}
	}
}

// purgeAfter returns the LSN of the first committed PURGE TENANT of the
// tenant tn after the LSN lsn, or 0 when tn is "" or no such purge
// committed. A purge removes the records of the keys of its tenant.
func (c *txChecker) purgeAfter(tn string, lsn logentry.LSN) logentry.LSN {
	var first logentry.LSN
	for _, p := range c.purges() {
		if tn != "" && p.tenant == tn && p.lsn > lsn && (first == 0 || p.lsn < first) {
			first = p.lsn
		}
	}
	return first
}

// beforeExpiry reports whether operation i surely read the record of its
// key before the expiry: when the TTL ttl outlasts the run, or when a
// transaction that started after operation i ended committed before the
// expiry.
func (c *txChecker) beforeExpiry(i int, expiry time.Time, ttl time.Duration) bool {
	if ttl >= longTTL {
		return true
	}
	end := c.ops[i].Ended
	if end < 0 {
		return false
	}
	for _, lsn := range c.lsns {
		if j, ok := c.commitOp[lsn]; ok && c.started(j) > end && c.leaderTime[lsn].Before(expiry) {
			return true
		}
	}
	return false
}

// describeRun says how op ended, for a message.
func describeRun(op Op) string {
	switch {
	case op.Outcome == OK:
		return "a response that is not replayed"
	case op.Reason != "":
		return op.Reason
	}
	return fmt.Sprintf("begun, and %d statements", len(op.Request.Steps))
}

// countKeyScenes counts the scenes of the sends of the key kg.
func (c *txChecker) countKeyScenes(kg keyGroup) {
	end := func(i int) int {
		if e := c.ops[i].Ended; e >= 0 {
			return e
		}
		return math.MaxInt
	}
	for k, i := range kg.ops {
		var unknown, atOnce, waits bool
		for _, j := range kg.ops[:k] {
			a, b := c.ops[j], c.ops[i]
			unknown = unknown || a.Outcome == Unknown && a.Ended >= 0 && a.Ended < b.Invoked
			overlap := b.Invoked < end(j)
			atOnce = atOnce || overlap && a.Worker != b.Worker
			waits = waits || overlap && kg.method == MethodTransaction
		}
		if unknown {
			c.scenes[SceneResendUnknown]++
		}
		if atOnce {
			c.scenes[SceneSameKeyAtOnce]++
		}
		if waits {
			c.scenes[SceneBeginWaitsForKey]++
		}
	}
}
