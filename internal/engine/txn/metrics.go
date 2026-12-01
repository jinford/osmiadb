package txn

import "time"

// Metrics records the metrics of the transactions. Its methods are safe for
// concurrent use.
type Metrics interface {
	// TxCommitted counts one transaction of the kind kind that committed.
	TxCommitted(kind string)
	// TxConflicted counts one conflict of a transaction of the kind kind,
	// also when the leader runs the transaction again.
	TxConflicted(kind string)
	// TxCommitTook records the time d from the request to commit a
	// transaction until its commit was final.
	TxCommitTook(d time.Duration)
	// TxHistoryLimitConflicted counts one conflict of a transaction of the
	// kind kind because the history of the committed writes dropped an
	// entry after its snapshot at its limit. TxConflicted counts it too.
	TxHistoryLimitConflicted(kind string)
	// TxHistorySize records the size of the history of the committed
	// writes, counted as its limit counts it.
	TxHistorySize(bytes int64)
	// InProgress records the number n of the transactions or the queries of
	// the kind kind in progress.
	InProgress(kind string, n int)
}

// The kinds of the transactions and the queries in the metrics.
const (
	kindBatch = "BATCH_TX"
	kindQuery = "QUERY"
)

// noMetrics records nothing.
type noMetrics struct{}

func (noMetrics) TxCommitted(string)              {}
func (noMetrics) TxConflicted(string)             {}
func (noMetrics) TxCommitTook(time.Duration)      {}
func (noMetrics) TxHistoryLimitConflicted(string) {}
func (noMetrics) TxHistorySize(int64)             {}
func (noMetrics) InProgress(string, int)          {}
