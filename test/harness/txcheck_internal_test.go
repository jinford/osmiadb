package harness

import (
	"github.com/osmiadb/osmia/internal/format/keyspace"
	"github.com/osmiadb/osmia/internal/queryprocessor/access"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/osmiadb/osmia/internal/environment/vfs"
	"github.com/osmiadb/osmia/internal/format/logentry"
)

// The operations of scriptRequests, by their numbers in the history.
const (
	opSetup = iota
	opInsertA
	opQueryAfterA
	opReadThenInsertB
	opCreateC
	opQueryC
	opDuplicateD
	opQueryMissing
	opTransferE
	opDeleteF
	opRangeQuery
	opDecideG
	opRollbackH
	opCutI
	opKeyJ
	opProbe
	opKeyJAgain
	opKeyK
	opKeyKAgain
	opKeyL
	opKeyJOfTenant
	opPurgeTenant
	opReinsertL
	opKeyLAgain
	// scriptLen is the number of the operations of scriptRequests.
	scriptLen
)

// scriptRequests are requests that one worker sends one after the other, so
// that the history and the commits are the same in each run.
func scriptRequests() []txOp {
	row := func(k int64, w string, b Value) []Value {
		return []Value{Int64Value(k), StringValue(w), b, Int64Value(startAmount)}
	}
	batch := func(steps ...Step) txOp { return txOp{method: MethodExecuteTx, steps: steps} }
	marker := func(m int64) Step {
		return Step{SQL: "INSERT INTO " + markerTable + " (id) VALUES (?)", Params: []Value{Int64Value(m)}}
	}
	insert := func(table string, rows ...[]Value) Step {
		s := Step{SQL: "INSERT INTO " + table + " " + insertColumns + " VALUES " + strings.TrimSuffix(strings.Repeat("(?, ?, ?, ?), ", len(rows)), ", ")}
		for _, r := range rows {
			s.Params = append(s.Params, r...)
		}
		return s
	}
	keys := func(lo, hi int64) Step {
		return Step{SQL: "SELECT * FROM t0 WHERE k >= ? AND k < ?", Params: []Value{Int64Value(lo), Int64Value(hi)}}
	}
	move := func(sign string, amount, k int64) Step {
		return Step{SQL: "UPDATE t0 SET n = n " + sign + " ?, w = ? WHERE k = ?", Params: []Value{Int64Value(amount), StringValue("e"), Int64Value(k)}}
	}
	query := func(s Step) txOp { return txOp{method: MethodQuery, steps: []Step{s}} }
	// G reads the row of key 1, and sets its amount to 5 less than it read.
	decideG := func(results []StepResult) ([]Step, bool) {
		n, state := amountOf(results[0])
		if state != rowAmount {
			return nil, true
		}
		return []Step{{SQL: "UPDATE t0 SET n = ?, w = ? WHERE k = ?", Params: []Value{Int64Value(n - 5), StringValue("g"), Int64Value(1)}}, marker(12)}, false
	}
	return []txOp{
		opSetup:           {method: MethodExecuteTx, steps: []Step{{SQL: createMarkerTable}, {SQL: createTenantMarkerTable}, {SQL: createData("t0", false)}, {SQL: createData("tn0", false)}}, key: ddlMarkerKey(1)},
		opInsertA:         batch(insert("t0", row(1, "a", NullValue()), row(2, "a", BoolValue(true))), marker(2)),
		opQueryAfterA:     query(selectAll("t0")),
		opReadThenInsertB: batch(keys(2, 10), insert("t0", row(3, "b", BoolValue(false))), marker(3)),
		opCreateC:         {method: MethodExecuteTx, steps: []Step{{SQL: createData("t1", true)}}, key: ddlMarkerKey(4)},
		opQueryC:          query(selectAll("t1")),
		opDuplicateD:      batch(insert("t0", row(1, "d", NullValue())), marker(5)),
		opQueryMissing:    query(selectAll("t2")),
		opTransferE:       batch(move("-", 7, 1), move("+", 7, 2), marker(6)),
		opDeleteF:         batch(Step{SQL: "DELETE FROM t0 WHERE k = ?", Params: []Value{Int64Value(3)}}, marker(7)),
		opRangeQuery:      query(keys(2, 10)),
		opDecideG:         {method: MethodTransaction, steps: []Step{keys(1, 2)}, decide: decideG},
		opRollbackH:       {method: MethodTransaction, steps: []Step{selectAll("t0"), insert("t0", row(4, "h", NullValue())), marker(13)}, rollback: true},
		opCutI:            {method: MethodTransaction, steps: []Step{insert("t0", row(5, "i", NullValue())), marker(14)}, cut: &txCut{step: 2}},
		// J and K go again with their keys, and get their first responses
		// replayed. L goes again after PURGE TENANT of its tenant removed
		// the record of its key, so it runs again. The key of J in another
		// tenant is another key.
		opKeyJ:         keyJ,
		opProbe:        batch(marker(16)),
		opKeyJAgain:    keyJ,
		opKeyK:         keyK,
		opKeyKAgain:    keyK,
		opKeyL:         keyL,
		opKeyJOfTenant: {method: MethodExecuteTx, tenant: "a", steps: []Step{insert("tn0", row(9, "j", NullValue())), markerStepIn("a", 19)}, key: "key-j"},
		opPurgeTenant:  {method: MethodExecuteTx, tenant: "a", steps: []Step{{SQL: "PURGE TENANT ?", Params: []Value{StringValue("a")}}, markerStepIn("a", 20)}},
		opReinsertL:    {method: MethodExecuteTx, tenant: "a", steps: []Step{insert("tn0", row(8, "p", NullValue())), markerStepIn("a", 21)}},
		opKeyLAgain:    keyL,
	}
}

// The keyed requests of scriptRequests.
var (
	keyJ = txOp{method: MethodExecuteTx, steps: []Step{
		{SQL: "SELECT * FROM t0 WHERE k >= ? AND k < ?", Params: []Value{Int64Value(1), Int64Value(3)}},
		{SQL: "INSERT INTO t0 " + insertColumns + " VALUES (?, ?, ?, ?)", Params: []Value{Int64Value(6), StringValue("j"), NullValue(), Int64Value(startAmount)}},
		markerStep(15),
	}, key: "key-j", ttlSeconds: longTTLSeconds}
	keyK = txOp{method: MethodTransaction, steps: []Step{
		{SQL: "INSERT INTO t0 " + insertColumns + " VALUES (?, ?, ?, ?)", Params: []Value{Int64Value(7), StringValue("k"), NullValue(), Int64Value(startAmount)}},
		markerStep(17),
	}, key: "key-k"}
	keyL = txOp{method: MethodExecuteTx, tenant: "a", steps: []Step{
		{SQL: "INSERT INTO tn0 " + insertColumns + " VALUES (?, ?, ?, ?)", Params: []Value{Int64Value(8), StringValue("l"), NullValue(), Int64Value(startAmount)}},
		markerStepIn("a", 18),
	}, key: "key-l"}
)

// scriptOutcomes are the outcomes of the operations of scriptRequests.
var scriptOutcomes = []Outcome{OK, OK, OK, OK, OK, OK, Fail, Fail, OK, OK, OK, OK, Fail, Fail, OK, OK, OK, OK, OK, OK, OK, OK, OK, Fail}

// scriptRun runs scriptRequests on a server, and returns the history and the
// commits.
func scriptRun(t *testing.T) ([]Op, []Commit) {
	t.Helper()
	ops, commits, _ := runScript(t, scriptRequests(), scriptOutcomes)
	return ops, commits
}

// runScript runs the requests reqs on a server, one after the other, and
// returns the history, the commits, and the content of the Table / State
// layer that the server kept at its stop. It fails the test unless each
// operation ends with its outcome in want.
func runScript(t *testing.T, reqs []txOp, want []Outcome) ([]Op, []Commit, Model) {
	t.Helper()
	dir := t.TempDir()
	dataDir := filepath.Join(dir, "data")
	rec := &recorder{}
	stop, err := runServerLife(t.Context(), dir, 0, dataDir, func(addr string) error {
		return sendAll(t.Context(), addr, EntryGRPC, 0, 0, reqs, rec)
	})
	if err != nil {
		t.Fatal(err)
	}
	if vs := CheckStop(stop); len(vs) > 0 {
		t.Fatalf("the server of the script stopped by itself: %v", vs)
	}
	ops, err := Ops(rec.history())
	if err != nil {
		t.Fatal(err)
	}
	for i, op := range ops {
		if op.Outcome != want[i] {
			t.Fatalf("operation %d of the script ended with %s (%s), want %s", i, op.Outcome, op.Error, want[i])
		}
	}
	rb, err := readCommits(t.Context(), filepath.Join(dataDir, serverWALDir), filepath.Join(dir, removedWALDir), filepath.Join(dir, "readback"))
	if err != nil {
		t.Fatal(err)
	}
	m, err := openMachine(vfs.OS{}, filepath.Join(dataDir, serverStateDir), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := m.Close(); err != nil {
			t.Error(err)
		}
	}()
	layers, err := m.layers()
	if err != nil {
		t.Fatal(err)
	}
	return ops, rb.commits, layers
}

// commitOf returns the index in commits of the commit whose entry inserts
// the marker m.
func commitOf(t *testing.T, commits []Commit, m int64) int {
	t.Helper()
	model := newTxModel()
	for i, c := range commits {
		e, err := logentry.DecodeEntry(c.LSN, c.Data)
		if err != nil {
			t.Fatal(err)
		}
		ch, err := model.decode(e)
		if err != nil {
			t.Fatal(err)
		}
		if slices.Contains(ch.markers(model), m) {
			return i
		}
		if err := model.apply(c.LSN, ch); err != nil {
			t.Fatal(err)
		}
	}
	t.Fatalf("no commit has the marker %d", m)
	return -1
}

// rowSpanOf returns the span of the rows of the table name after the
// commits.
func rowSpanOf(t *testing.T, commits []Commit, name string) keyspace.Span {
	t.Helper()
	model := newTxModel()
	for _, c := range commits {
		e, err := logentry.DecodeEntry(c.LSN, c.Data)
		if err != nil {
			t.Fatal(err)
		}
		ch, err := model.decode(e)
		if err != nil {
			t.Fatal(err)
		}
		if err := model.apply(c.LSN, ch); err != nil {
			t.Fatal(err)
		}
	}
	id, ok := model.names[name]
	if !ok {
		t.Fatalf("the commits have no table %s", name)
	}
	return access.RowSpan(id)
}

// editEntry returns c with the mutations of its entry changed by edit.
func editEntry(t *testing.T, c Commit, edit func([]logentry.Mutation) []logentry.Mutation) Commit {
	t.Helper()
	e, err := logentry.DecodeEntry(c.LSN, c.Data)
	if err != nil {
		t.Fatal(err)
	}
	e.Mutations = edit(e.Mutations)
	data, err := logentry.EncodeEntry(e)
	if err != nil {
		t.Fatal(err)
	}
	return Commit{LSN: c.LSN, Data: data}
}

// effectsOf returns the mutations of the entry of c.
func effectsOf(t *testing.T, c Commit) []logentry.Mutation {
	t.Helper()
	e, err := logentry.DecodeEntry(c.LSN, c.Data)
	if err != nil {
		t.Fatal(err)
	}
	return e.Mutations
}

// checkReports runs CheckTransactions on ops and commits, and fails the test
// unless it reports a violation of invariant whose message has each of
// words.
func checkReports(t *testing.T, ops []Op, commits []Commit, invariant string, words ...string) {
	t.Helper()
	vs, err := CheckTransactions(ops, commits)
	if err != nil {
		t.Fatal(err)
	}
	for _, v := range vs {
		if v.Invariant != invariant {
			continue
		}
		found := true
		for _, w := range words {
			found = found && strings.Contains(v.Message, w)
		}
		if found {
			return
		}
	}
	t.Errorf("CheckTransactions reported %v, want a violation of %q with %q", vs, invariant, words)
}

func TestCheckTransactionsFindsNoViolationInTheScript(t *testing.T) {
	ops, commits := scriptRun(t)
	vs, err := CheckTransactions(ops, commits)
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) > 0 {
		t.Errorf("CheckTransactions reported %v on the history of the script, want none", vs)
	}
}

func TestCheckTransactionsReportsASuccessWhoseMarkerIsNotCommitted(t *testing.T) {
	ops, commits := scriptRun(t)
	b := commitOf(t, commits, 3)
	commits = slices.Delete(slices.Clone(commits), b, b+1)
	checkReports(t, ops, commits, "TX-1", "operation 3 succeeded", "not committed")
}

func TestCheckTransactionsReportsAFailureWhoseMarkerIsCommitted(t *testing.T) {
	ops, commits := scriptRun(t)
	ops = slices.Clone(ops)
	ops[opInsertA].Outcome, ops[opInsertA].Reason, ops[opInsertA].Response = Fail, "UNIQUE_VIOLATION", nil
	checkReports(t, ops, commits, "TX-2", "operation 1 failed", "is committed")
}

func TestCheckTransactionsReportsAMarkerCommittedTwice(t *testing.T) {
	ops, commits := scriptRun(t)
	again := commits[commitOf(t, commits, 2)]
	commits = append(slices.Clone(commits), Commit{LSN: commits[len(commits)-1].LSN + 1, Data: again.Data})
	checkReports(t, ops, commits, "TX-2", "committed 2 times")
}

func TestCheckTransactionsReportsAnEntryWithAPartOfItsBatch(t *testing.T) {
	ops, commits := scriptRun(t)
	commits = slices.Clone(commits)
	t0 := rowSpanOf(t, commits, "t0")
	a := commitOf(t, commits, 2)
	commits[a] = editEntry(t, commits[a], func(mutations []logentry.Mutation) []logentry.Mutation {
		i := slices.IndexFunc(mutations, func(eff logentry.Mutation) bool {
			p, ok := eff.(logentry.TablePut)
			return ok && t0.Contains(p.Key)
		})
		return slices.Delete(mutations, i, i+1)
	})
	checkReports(t, ops, commits, "TX-2", "operation 1", "does not write the row")
}

func TestCheckTransactionsReportsAnEntryWithTheMarkersOfTwoBatches(t *testing.T) {
	ops, commits := scriptRun(t)
	commits = slices.Clone(commits)
	a, b := commitOf(t, commits, 2), commitOf(t, commits, 3)
	// The entry of A also gets the mutations of the entry of B.
	extra := effectsOf(t, commits[b])
	commits[a] = editEntry(t, commits[a], func(mutations []logentry.Mutation) []logentry.Mutation {
		return append(mutations, extra...)
	})
	checkReports(t, ops, commits, "TX-2", "markers [2 3]")
}

func TestCheckTransactionsReportsAnEntryWithoutAMarkerThatWritesATable(t *testing.T) {
	ops, commits := scriptRun(t)
	commits = slices.Clone(commits)
	markers := rowSpanOf(t, commits, markerTable)
	a := commitOf(t, commits, 2)
	commits[a] = editEntry(t, commits[a], func(mutations []logentry.Mutation) []logentry.Mutation {
		return slices.DeleteFunc(mutations, func(eff logentry.Mutation) bool {
			p, ok := eff.(logentry.TablePut)
			return ok && markers.Contains(p.Key)
		})
	})
	checkReports(t, ops, commits, "TX-2", "no marker", "rows")
}

func TestCheckTransactionsReportsAReadThatMissesAnEarlierSuccess(t *testing.T) {
	ops, commits := scriptRun(t)
	ops = slices.Clone(ops)
	q := ops[opQueryAfterA]
	q.Response = &Response{Results: []StepResult{{Columns: q.Response.Results[0].Columns}}}
	ops[opQueryAfterA] = q
	checkReports(t, ops, commits, "TX-4", "operation 2 see the state at LSN", "operation 1 succeeded before operation 2 started")
}

func TestCheckTransactionsReportsAReadOfNoCommittedState(t *testing.T) {
	ops, commits := scriptRun(t)
	ops = slices.Clone(ops)
	q := ops[opQueryAfterA]
	res := q.Response.Results[0]
	res.Rows = append(slices.Clone(res.Rows), []Value{Int64Value(99), StringValue("x"), NullValue()})
	q.Response = &Response{Results: []StepResult{res}}
	ops[opQueryAfterA] = q
	checkReports(t, ops, commits, "TX-4", "operation 2 see no committed state")
}

func TestCheckTransactionsReportsAMissingTableAfterItsCreation(t *testing.T) {
	ops, commits := scriptRun(t)
	ops = slices.Clone(ops)
	ops[opQueryC].Outcome, ops[opQueryC].Reason, ops[opQueryC].Response = Fail, "OBJECT_NOT_FOUND", nil
	checkReports(t, ops, commits, "TX-4", "operation 5", "operation 4 succeeded before operation 5 started")
}

func TestCheckTransactionsReportsAReadAfterARestartThatMissesASuccess(t *testing.T) {
	ops, commits := scriptRun(t)
	ops = slices.Clone(ops)
	q := ops[opQueryAfterA]
	req := *q.Request
	req.Life = 1
	q.Request = &req
	q.Response = &Response{Results: []StepResult{{Columns: q.Response.Results[0].Columns}}}
	ops[opQueryAfterA] = q
	checkReports(t, ops, commits, "TX-1", "operation 2 see the state at LSN")
}

func TestCheckTransactionsReportsAnInternalError(t *testing.T) {
	ops, commits := scriptRun(t)
	ops = slices.Clone(ops)
	ops[opDuplicateD].Outcome, ops[opDuplicateD].Code, ops[opDuplicateD].Reason = Unknown, codeInternal, ""
	checkReports(t, ops, commits, "", "operation 6 got an error with the code INTERNAL")
}

func TestCheckTransactionsReportsAWriteOfAnotherValue(t *testing.T) {
	ops, commits := scriptRun(t)
	commits = slices.Clone(commits)
	t0 := rowSpanOf(t, commits, "t0")
	// The entry of E writes the row of key 1 with the value that A wrote, as
	// a transfer that read an old state does.
	a := effectsOf(t, commits[commitOf(t, commits, 2)])
	first := a[slices.IndexFunc(a, func(eff logentry.Mutation) bool {
		p, ok := eff.(logentry.TablePut)
		return ok && t0.Contains(p.Key)
	})].(logentry.TablePut)
	e := commitOf(t, commits, 6)
	commits[e] = editEntry(t, commits[e], func(mutations []logentry.Mutation) []logentry.Mutation {
		for i, eff := range mutations {
			if p, ok := eff.(logentry.TablePut); ok && string(p.Key) == string(first.Key) {
				mutations[i] = first
			}
		}
		return mutations
	})
	checkReports(t, ops, commits, "TX-3", "operation 8", "writes the row", "on the state before the entry")
}

func TestCheckTransactionsReportsAStatementThatFailsBeforeItsEntry(t *testing.T) {
	ops, commits := scriptRun(t)
	ops = slices.Clone(ops)
	e := ops[opTransferE]
	req := *e.Request
	req.Steps = slices.Clone(req.Steps)
	req.Steps[0].SQL = strings.Replace(req.Steps[0].SQL, "t0", "t9", 1)
	e.Request = &req
	ops[opTransferE] = e
	checkReports(t, ops, commits, "TX-3", "operation 8", "statement 0, which fails on the state before the entry")
}

func TestCheckTransactionsReportsADeleteThatTheEntryLacks(t *testing.T) {
	ops, commits := scriptRun(t)
	commits = slices.Clone(commits)
	f := commitOf(t, commits, 7)
	commits[f] = editEntry(t, commits[f], func(mutations []logentry.Mutation) []logentry.Mutation {
		return slices.DeleteFunc(mutations, func(eff logentry.Mutation) bool {
			_, ok := eff.(logentry.TableDelete)
			return ok
		})
	})
	checkReports(t, ops, commits, "TX-2", "operation 9", "does not delete the row")
}

func TestCheckTransactionsReportsARangeReadOfAnOldState(t *testing.T) {
	ops, commits := scriptRun(t)
	ops = slices.Clone(ops)
	q := ops[opRangeQuery]
	res := q.Response.Results[0]
	if len(res.Rows) != 1 {
		t.Fatalf("the range query of the script got %d rows, want 1", len(res.Rows))
	}
	// The row of key 2 before the transfer E.
	old := slices.Clone(res.Rows[0])
	old[1], old[3] = StringValue("a"), Int64Value(startAmount)
	res.Rows = [][]Value{old}
	q.Response = &Response{Results: []StepResult{res}}
	ops[opRangeQuery] = q
	checkReports(t, ops, commits, "TX-4", "operation 10 see the state at LSN", "operation 9 succeeded before operation 10 started")
}

// A Transaction that did not commit by what its client sent, and whose
// marker is committed, is a violation of TX-2.
func TestCheckTransactionsReportsAnInteractiveTransactionThatDidNotCommitAndWhoseMarkerIsCommitted(t *testing.T) {
	ops, commits := scriptRun(t)
	for _, tc := range []struct {
		name   string
		finish string
		cut    bool
		words  string
	}{
		{"rollback", FinishRollback, false, "operation 11 failed with its RollbackTx"},
		{"cut", "", true, "operation 11 failed with a cut of its connection before CommitTx"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ops := slices.Clone(ops)
			ops[opDecideG].Outcome, ops[opDecideG].Finish, ops[opDecideG].Cut = Fail, tc.finish, tc.cut
			checkReports(t, ops, commits, "TX-2", tc.words, "its marker 12 is committed")
		})
	}
}

// A Transaction whose client cut its connection after it sent CommitTx has
// an unknown outcome: its marker can be committed, or not.
func TestCheckTransactionsAllowsEitherEndOfACutAfterCommitTx(t *testing.T) {
	ops, commits := scriptRun(t)
	ops = slices.Clone(ops)
	for _, i := range []int{opDecideG, opRollbackH} {
		ops[i].Outcome, ops[i].Finish, ops[i].Cut = Unknown, FinishCommit, true
	}
	vs, err := CheckTransactions(ops, commits)
	if err != nil {
		t.Fatal(err)
	}
	if len(vs) > 0 {
		t.Errorf("CheckTransactions reported %v, want none: a committed marker and a missing one both fit an unknown outcome", vs)
	}
}

// The read of a committed Transaction returns the rows that the state before
// its entry has. A read of an older state is a violation of TX-3, as two
// transactions that read a row and both wrote it from what they read.
func TestCheckTransactionsReportsAnInteractiveReadOfAnOlderStateThanItsEntry(t *testing.T) {
	ops, commits := scriptRun(t)
	ops = slices.Clone(ops)
	g := ops[opDecideG]
	res := g.Response.Results[0]
	if len(res.Rows) != 1 {
		t.Fatalf("the read of G got %d rows, want 1", len(res.Rows))
	}
	// The row of key 1 before the transfer E.
	old := slices.Clone(res.Rows[0])
	old[3] = Int64Value(startAmount)
	res.Rows = [][]Value{old}
	g.Response = &Response{Results: append([]StepResult{res}, g.Response.Results[1:]...)}
	ops[opDecideG] = g
	checkReports(t, ops, commits, "TX-3", "operation 11", "has its read 0, which returned other rows than the state before the entry has")
}

// The reads of a Transaction that rolled back see the state at one LSN, as
// those of any transaction.
func TestCheckTransactionsReportsAReadOfNoCommittedStateInARollback(t *testing.T) {
	ops, commits := scriptRun(t)
	ops = slices.Clone(ops)
	h := ops[opRollbackH]
	res := h.Response.Results[0]
	res.Rows = append(slices.Clone(res.Rows), []Value{Int64Value(99), StringValue("x"), NullValue(), Int64Value(startAmount)})
	h.Response = &Response{Results: append([]StepResult{res}, h.Response.Results[1:]...)}
	ops[opRollbackH] = h
	checkReports(t, ops, commits, "TX-4", "operation 12 see no committed state")
}
