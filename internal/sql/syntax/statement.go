package syntax

// StatementKind is the kind of a statement.
type StatementKind uint8

// The kinds of statements.
const (
	KindSelect StatementKind = iota + 1
	KindExplain
	KindInsert
	KindUpdate
	KindDelete
	KindTruncateTable
	KindEmit
	KindCancel
	KindAck
	KindNak
	KindTerm
	KindRedriveConsumer
	KindDeleteDeadLetters
	KindSeekConsumer
	KindTruncateStream
	KindPurgeTenant
	KindCreateSchema
	KindDropSchema
	KindCreateTable
	KindAlterTable
	KindDropTable
	KindCreateIndex
	KindAlterIndex
	KindDropIndex
	KindCreateStream
	KindAlterStream
	KindDropStream
	KindCreateConsumer
	KindAlterConsumer
	KindDropConsumer
	KindCreateRole
	KindDropRole
	KindGrant
	KindRevoke
	KindCreateToken
	KindDropToken
	KindCreateTokenIssuer
	KindAlterTokenIssuer
	KindDropTokenIssuer
	KindPauseJob
	KindResumeJob
	KindKillJob
	KindPauseConsumer
	KindResumeConsumer
	KindKillQuery
	KindAlterCluster
	KindBegin
	KindCommit
	KindRollback
)

// Class is the class of a statement. The class decides which RPCs can send
// the statement.
type Class uint8

// The classes of statements.
const (
	// ClassQuery is a query.
	ClassQuery Class = iota + 1
	// ClassTableDML writes the rows of tables.
	ClassTableDML
	// ClassStreamDML works on streams and consumers.
	ClassStreamDML
	// ClassDDL defines objects.
	ClassDDL
	// ClassAuth works on roles, privileges, tokens, and token issuers.
	ClassAuth
	// ClassControl controls jobs, consumers, queries, and the cluster.
	ClassControl
	// ClassTxControl begins and ends an interactive transaction in the CLI.
	ClassTxControl
)

// kindInfo is the name and the class of a kind of statement.
type kindInfo struct {
	name  string
	class Class
}

var kinds = [...]kindInfo{
	KindSelect:            {"SELECT", ClassQuery},
	KindExplain:           {"EXPLAIN", ClassQuery},
	KindInsert:            {"INSERT", ClassTableDML},
	KindUpdate:            {"UPDATE", ClassTableDML},
	KindDelete:            {"DELETE", ClassTableDML},
	KindTruncateTable:     {"TRUNCATE TABLE", ClassTableDML},
	KindEmit:              {"EMIT", ClassStreamDML},
	KindCancel:            {"CANCEL", ClassStreamDML},
	KindAck:               {"ACK", ClassStreamDML},
	KindNak:               {"NAK", ClassStreamDML},
	KindTerm:              {"TERM", ClassStreamDML},
	KindRedriveConsumer:   {"REDRIVE CONSUMER", ClassStreamDML},
	KindDeleteDeadLetters: {"DELETE FROM dead_letters()", ClassStreamDML},
	KindSeekConsumer:      {"SEEK CONSUMER", ClassStreamDML},
	KindTruncateStream:    {"TRUNCATE STREAM", ClassStreamDML},
	KindPurgeTenant:       {"PURGE TENANT", ClassStreamDML},
	KindCreateSchema:      {"CREATE SCHEMA", ClassDDL},
	KindDropSchema:        {"DROP SCHEMA", ClassDDL},
	KindCreateTable:       {"CREATE TABLE", ClassDDL},
	KindAlterTable:        {"ALTER TABLE", ClassDDL},
	KindDropTable:         {"DROP TABLE", ClassDDL},
	KindCreateIndex:       {"CREATE INDEX", ClassDDL},
	KindAlterIndex:        {"ALTER INDEX", ClassDDL},
	KindDropIndex:         {"DROP INDEX", ClassDDL},
	KindCreateStream:      {"CREATE STREAM", ClassDDL},
	KindAlterStream:       {"ALTER STREAM", ClassDDL},
	KindDropStream:        {"DROP STREAM", ClassDDL},
	KindCreateConsumer:    {"CREATE CONSUMER", ClassDDL},
	KindAlterConsumer:     {"ALTER CONSUMER", ClassDDL},
	KindDropConsumer:      {"DROP CONSUMER", ClassDDL},
	KindCreateRole:        {"CREATE ROLE", ClassAuth},
	KindDropRole:          {"DROP ROLE", ClassAuth},
	KindGrant:             {"GRANT", ClassAuth},
	KindRevoke:            {"REVOKE", ClassAuth},
	KindCreateToken:       {"CREATE TOKEN", ClassAuth},
	KindDropToken:         {"DROP TOKEN", ClassAuth},
	KindCreateTokenIssuer: {"CREATE TOKEN ISSUER", ClassAuth},
	KindAlterTokenIssuer:  {"ALTER TOKEN ISSUER", ClassAuth},
	KindDropTokenIssuer:   {"DROP TOKEN ISSUER", ClassAuth},
	KindPauseJob:          {"PAUSE JOB", ClassControl},
	KindResumeJob:         {"RESUME JOB", ClassControl},
	KindKillJob:           {"KILL JOB", ClassControl},
	KindPauseConsumer:     {"PAUSE CONSUMER", ClassControl},
	KindResumeConsumer:    {"RESUME CONSUMER", ClassControl},
	KindKillQuery:         {"KILL QUERY", ClassControl},
	KindAlterCluster:      {"ALTER CLUSTER", ClassControl},
	KindBegin:             {"BEGIN", ClassTxControl},
	KindCommit:            {"COMMIT", ClassTxControl},
	KindRollback:          {"ROLLBACK", ClassTxControl},
}

// String returns the name of the kind, such as "DROP TABLE".
func (k StatementKind) String() string { return kinds[k].name }

// Class returns the class of the kind.
func (k StatementKind) Class() Class { return kinds[k].class }

// AllKinds returns every kind of statement.
func AllKinds() []StatementKind {
	all := make([]StatementKind, 0, len(kinds)-1)
	for k := KindSelect; int(k) < len(kinds); k++ {
		all = append(all, k)
	}
	return all
}

// starts maps the first keyword of a statement to the kinds that begin with
// it. A kind with one keyword maps from the empty second keyword.
var starts = map[string]map[string]StatementKind{
	"EMIT":     {"": KindEmit},
	"CANCEL":   {"": KindCancel},
	"ACK":      {"": KindAck},
	"NAK":      {"": KindNak},
	"TERM":     {"": KindTerm},
	"GRANT":    {"": KindGrant},
	"REVOKE":   {"": KindRevoke},
	"BEGIN":    {"": KindBegin},
	"COMMIT":   {"": KindCommit},
	"ROLLBACK": {"": KindRollback},
	"REDRIVE":  {"CONSUMER": KindRedriveConsumer},
	"SEEK":     {"CONSUMER": KindSeekConsumer},
	"PURGE":    {"TENANT": KindPurgeTenant},
	"TRUNCATE": {"TABLE": KindTruncateTable, "STREAM": KindTruncateStream},
	"PAUSE":    {"JOB": KindPauseJob, "CONSUMER": KindPauseConsumer},
	"RESUME":   {"JOB": KindResumeJob, "CONSUMER": KindResumeConsumer},
	"KILL":     {"JOB": KindKillJob, "QUERY": KindKillQuery},
	"CREATE": {
		"SCHEMA":   KindCreateSchema,
		"TABLE":    KindCreateTable,
		"INDEX":    KindCreateIndex,
		"STREAM":   KindCreateStream,
		"CONSUMER": KindCreateConsumer,
		"ROLE":     KindCreateRole,
		"TOKEN":    KindCreateToken,
	},
	"ALTER": {
		"TABLE":    KindAlterTable,
		"INDEX":    KindAlterIndex,
		"STREAM":   KindAlterStream,
		"CONSUMER": KindAlterConsumer,
		"TOKEN":    KindAlterTokenIssuer,
		"CLUSTER":  KindAlterCluster,
	},
	"DROP": {
		"SCHEMA":   KindDropSchema,
		"TABLE":    KindDropTable,
		"INDEX":    KindDropIndex,
		"STREAM":   KindDropStream,
		"CONSUMER": KindDropConsumer,
		"ROLE":     KindDropRole,
		"TOKEN":    KindDropToken,
	},
}
