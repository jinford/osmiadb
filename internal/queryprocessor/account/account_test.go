package account

import (
	"context"
	"errors"
	"maps"
	"os"
	"testing"

	"connectrpc.com/connect/v2/connectproto"
	"google.golang.org/genproto/googleapis/rpc/errdetails"

	"github.com/osmiadb/osmia/internal/dberr"
	"github.com/osmiadb/osmia/internal/gen/defs/reasons"
	"github.com/osmiadb/osmia/internal/keyspace"
	"github.com/osmiadb/osmia/internal/leakcheck"
)

func TestMain(m *testing.M) { os.Exit(leakcheck.Run(m)) }

// newTransaction returns the account of a transaction of a request of a
// client, whose snapshot never ends.
func newTransaction(t *testing.T) *Transaction {
	return NewRequest(t.Context(), keyspace.NoTenant(), User).Transaction(func() error { return nil })
}

// wantLimit fails the test when err is not the error want with the
// metadata limit.
func wantLimit(t *testing.T, what string, err error, want reasons.Error, limit string) {
	t.Helper()
	e, ok := errors.AsType[*dberr.Error](err)
	if !ok || e.Reason() != want {
		t.Fatalf("%s = %v, want the error %s", what, err, want.Reason())
	}
	m, err := connectproto.UnmarshalErrorDetail(e.Wire("t").Details()[0])
	if err != nil {
		t.Fatal(err)
	}
	if got := m.(*errdetails.ErrorInfo).GetMetadata(); !maps.Equal(got, map[string]string{"limit": limit}) {
		t.Errorf("%s has the metadata %v, want limit=%s", what, got, limit)
	}
}

// limit is one limit of a request in bytes: how to add n bytes to a new
// account, and how to read the count.
type limit struct {
	name   string
	max    int
	reason reasons.Error
	// metadata is the value of the metadata limit of its error.
	metadata string
	// start returns the functions that add n bytes to a new account, and
	// that read its count.
	start func(t *testing.T) (add func(n int) error, count func() int64)
}

// limits are the limits of a request in bytes. Each one adds its bytes by
// one of its rules.
var limits = []limit{
	{"the writes of a transaction", WritesMax, reasons.TxTooLarge, "writes", func(t *testing.T) (func(int) error, func() int64) {
		tx := newTransaction(t)
		// Each write is a new key of one byte, and a value of the rest.
		keys := 0
		return func(n int) error {
			keys++
			return tx.Write([]byte{byte(keys)}, make([]byte, n-1))
		}, tx.Writes
	}},
	{"the record of the reads of a transaction", ReadRecordMax, reasons.TxTooLarge, "read_record", func(t *testing.T) (func(int) error, func() int64) {
		tx := newTransaction(t)
		// A read of a range of n bytes, or of one key when n is 1.
		return func(n int) error {
			if n == 1 {
				return tx.ReadKey([]byte{0})
			}
			return tx.ReadRange(make([]byte, n/2), make([]byte, n-n/2))
		}, tx.ReadRecord
	}},
	{"the working memory of a statement", MemoryMax, reasons.SizeLimitExceeded, "statement_memory", func(t *testing.T) (func(int) error, func() int64) {
		st := newTransaction(t).Statement()
		// A row with a key of one byte, and a value of the rest.
		return func(n int) error { return st.Hold([]byte{0}, make([]byte, n-1)) }, st.Memory
	}},
}

// TestEachLimitOfARequestAcceptsTheLimitAndRefusesOneByteMore fills each
// limit of a request in bytes. The account accepts the limit, in one step
// and after a smaller step. It refuses one byte more, in one step and at the
// limit, and then does not count the refused bytes.
func TestEachLimitOfARequestAcceptsTheLimitAndRefusesOneByteMore(t *testing.T) {
	for _, l := range limits {
		t.Run(l.name, func(t *testing.T) {
			add, count := l.start(t)
			if err := add(l.max); err != nil || count() != int64(l.max) {
				t.Fatalf("an add of the limit of %d bytes = %v with the count %d, want nil and the limit", l.max, err, count())
			}

			add, count = l.start(t)
			wantLimit(t, "an add of the limit and one byte more", add(l.max+1), l.reason, l.metadata)
			if count() != 0 {
				t.Errorf("the count after the refused add is %d, want 0", count())
			}

			add, count = l.start(t)
			if err := add(1000); err != nil {
				t.Fatal(err)
			}
			if err := add(l.max - 1000); err != nil || count() != int64(l.max) {
				t.Fatalf("an add up to the limit = %v with the count %d, want nil and the limit", err, count())
			}
			wantLimit(t, "an add of one byte at the limit", add(1), l.reason, l.metadata)
			if count() != int64(l.max) {
				t.Errorf("the count after the refused byte is %d, want the limit %d", count(), l.max)
			}
		})
	}
}

// A transaction keeps its first failure. After a refused write, it refuses
// every growth of its writes and of its record of the reads with that
// failure, also a growth within the limits. It still counts the writes that
// shrink and the writes that leave, so the count stays the size of the
// content.
func TestATransactionThatFailedCountsOnlyWhatShrinks(t *testing.T) {
	tx := newTransaction(t)
	if err := tx.Write([]byte("a"), make([]byte, 99)); err != nil {
		t.Fatal(err)
	}
	if err := tx.Write([]byte("b"), make([]byte, WritesMax)); err == nil {
		t.Fatal("a write over the limit = nil, want TX_TOO_LARGE")
	}
	first := tx.Err()
	for what, err := range map[string]error{
		"a new write":                tx.Write([]byte("c"), nil),
		"a write that grows a value": tx.Replace([]byte("a"), make([]byte, 99), make([]byte, 100)),
		"a read of a key":            tx.ReadKey([]byte("c")),
		"a check":                    tx.Check(),
		"a pass":                     tx.Pass(0),
	} {
		if !errors.Is(err, first) {
			t.Errorf("%s after the failure = %v, want the first failure %v", what, err, first)
		}
	}
	if tx.Writes() != 100 || tx.ReadRecord() != 0 {
		t.Errorf("the counts after the refusals are %d and %d, want 100 and 0", tx.Writes(), tx.ReadRecord())
	}
	if err := tx.Replace([]byte("a"), make([]byte, 99), nil); err != nil || tx.Writes() != 1 {
		t.Errorf("a delete that replaces the value = %v with the writes %d, want nil and 1", err, tx.Writes())
	}
	tx.Unwrite([]byte("a"), nil)
	if tx.Writes() != 0 {
		t.Errorf("the writes after the write left are %d, want 0", tx.Writes())
	}
}

// Pass checks the transaction after passWork turns of a loop, and after
// fewer turns when they handle many bytes. The snapshot ends during a loop,
// so the loop stops at the next check, and each later pass fails at once.
func TestPassChecksAfterAFixedAmountOfWork(t *testing.T) {
	expired := dberr.New(reasons.SnapshotExpired, "the transaction held its snapshot past the limit")
	var end error
	checks := 0
	tx := NewRequest(t.Context(), keyspace.NoTenant(), User).Transaction(func() error {
		checks++
		return end
	})
	for range passWork - 1 {
		if err := tx.Pass(0); err != nil {
			t.Fatal(err)
		}
	}
	if checks != 0 {
		t.Fatalf("%d checks after %d turns, want none", checks, passWork-1)
	}
	if err := tx.Pass(0); err != nil || checks != 1 {
		t.Fatalf("the turn %d = %v after %d checks, want nil after 1", passWork, err, checks)
	}
	if err := tx.Pass((passWork - 1) * passUnitBytes); err != nil || checks != 2 {
		t.Fatalf("a turn of %d KiB = %v after %d checks, want nil after 2", passWork-1, err, checks)
	}

	turns := 0
	for err := error(nil); err == nil; turns++ {
		if turns == 10 {
			end = expired
		}
		err = tx.Pass(0)
	}
	if turns != passWork || checks != 3 {
		t.Errorf("the loop stopped after %d turns and %d checks, want %d turns and 3 checks", turns, checks, passWork)
	}
	if err := tx.Pass(0); !errors.Is(err, expired) || checks != 3 {
		t.Errorf("a pass after the end = %v after %d checks, want the end without a check", err, checks)
	}
}

// Check reports the cancellation of the request before the end of the
// snapshot, and keeps reporting it.
func TestCheckReportsTheCancellationOfTheRequest(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	tx := NewRequest(ctx, keyspace.NoTenant(), User).Transaction(func() error {
		return dberr.New(reasons.SnapshotExpired, "the transaction held its snapshot past the limit")
	})
	cancel()
	if err := tx.Check(); !errors.Is(err, context.Canceled) {
		t.Errorf("a check after the cancellation = %v, want context.Canceled", err)
	}
	if err := tx.Pass(0); !errors.Is(err, context.Canceled) {
		t.Errorf("a pass after the cancellation = %v, want context.Canceled", err)
	}
}

// A request carries its tenant and the class of its work to its accounts.
func TestARequestCarriesItsTenantAndItsClass(t *testing.T) {
	r := NewRequest(t.Context(), keyspace.ForTenant("acme"), Background)
	tx := r.Transaction(func() error { return nil })
	id, ok := tx.Statement().Transaction().Request().Tenant().ID()
	if !ok || id != "acme" || tx.Request().Class() != Background {
		t.Errorf("the request has the tenant %q (%t) and the class %d, want acme and Background", id, ok, tx.Request().Class())
	}
}
