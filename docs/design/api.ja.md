# API

OsmiaDB は、**gRPC（Protobuf）を正規プロトコル**とし、**HTTP/JSON（Connect プロトコル）を補助口**として提供する。公式 SDK が担う自動やり直し・リース延長・型正規化などのクライアント契約は[公式 SDK の契約](sdk.ja.md)にある。

## 設計方針

1. **1 つのトランザクションモデルに対する 2 つの RPC（[トランザクション](transactions.ja.md)）：**
   一括トランザクションは `ExecuteTx`（単一 RPC）で、対話型トランザクションは `Transaction`（gRPC 双方向ストリーム）で提供する。`ExecuteTx` は 1 回の RPC にテナント ID、条件ガード付き SQL 文、構造化 `Emit`、決着（`Settlement`）、冪等キーをまとめて送れるため、HTTP/JSON からもそのまま利用できる。公式 SDK は、対話型トランザクションを関数として受け取り、競合時に自動でやり直す API（例：`db.Transaction(ctx, func(tx) error)`）を主な入り口とする。
2. **SQL 文と構造化フィールドの併用：**
   `EMIT` と `ACK` / `NAK` / `TERM` は、SQL 文としてだけでなく、`ExecuteTx` の Protobuf 構造化フィールドとしても渡せる。
   * **原則の例外（[やり方はひとつだけ](../principles.ja.md#やり方はひとつだけ)）：** SQL では `EMIT ... FROM` や対話型トランザクション、CLI で自然に書け、構造化フィールドでは実行時まで数が決まらない `headers` やバイナリペイロードをエスケープ不要かつ型安全に扱えるためである。
   * 構造化 `EmitMutation` は、`EMIT` 文の `FROM` 句以外の句に対応する（時刻指定は `visible_at` に加え、サーバー時刻起点の相対時間 `visible_after` も選べる）。両方を併用した場合は、`statements` を記述順に実行したあと、`emits`（記述順）、`settlements` の順に処理する。
3. **Consumer の購読専用ストリーム：**
   Consumer の購読は同一 gRPC サービス上の双方向ストリーム `Consume` で提供する。HTTP/2 の多重化により 1 本の TCP 接続で複数の Consumer を並列に処理でき、クライアントが送るクレジットで配信量を制御する。公式 SDK は処理中の自動リース延長（`EXTEND`）と Graceful Shutdown を標準提供する。
4. **読み取り専用 RPC、HTTP/JSON の対応範囲、認証：**
   * `Query` RPC は、読み取り専用である。どの文をどの RPC で送れるかは、[文の送り方](sql.ja.md#文の送り方)にある。
   * HTTP/JSON 補助口は単一 RPC（`ExecuteTx`、`Settle`、`Control`、`GetServerInfo`）とサーバーストリーミングの `Query` に対応する。双方向ストリーム（`Transaction`、`Consume`）は gRPC 専用とする。
   * 認証トークンは gRPC メタデータまたは HTTP ヘッダの `Authorization: Bearer <token>` で渡す（[認証の方式](security.ja.md#認証の方式)）。
   * リクエストには、`traceparent` ヘッダ（W3C Trace Context）を付けられる（[エラーとログの突き合わせ](errors-and-logs.ja.md#エラーとログの突き合わせ)）。

## gRPC サービス定義

<!-- defgen begin: proto/osmia/v1/database_service.proto -->
```protobuf
syntax = "proto3";
package osmia.v1;

import "google/protobuf/duration.proto";
import "google/protobuf/struct.proto";
import "google/protobuf/timestamp.proto";
import "google/type/date.proto";

service DatabaseService {
  // Read-only query. It reads a snapshot.
  rpc Query(QueryRequest) returns (stream QueryResponse);   // The result comes back in parts.

  // Batch transaction. It commits SQL, EMIT, and transactional ACK atomically.
  rpc ExecuteTx(ExecuteTxRequest) returns (ExecuteTxResponse);

  // Interactive transaction. It reads a snapshot and checks for conflicts at commit.
  rpc Transaction(stream TransactionRequest) returns (stream TransactionResponse);

  // Consumer subscription. Delivery is a pull with credits, and it has backpressure.
  rpc Consume(stream ConsumeRequest) returns (stream ConsumeResponse);

  // Settlement outside a transaction. It sends one or more Ack, Nak, Term, or Extend actions.
  rpc Settle(SettleRequest) returns (SettleResponse);

  // Statement for operational control. It is not a transaction. It sends exactly one statement.
  rpc Control(ControlRequest) returns (ControlResponse);

  // The version of the server, and the level of the features that clients can use.
  rpc GetServerInfo(GetServerInfoRequest) returns (GetServerInfoResponse);
}

message GetServerInfoRequest {}

message GetServerInfoResponse {
  string version = 1;            // For example, "26.2".
  uint32 feature_level = 2;      // The level of the finalized features. In compatibility mode, it stays at the old level.
}

message Value {
  oneof kind {
    google.protobuf.NullValue null = 1;  // It has no type, so it can go to any Nullable column.
    bool bool_value = 2;
    int64 int64_value = 3;
    uint64 uint64_value = 4;
    double float64_value = 5;
    string decimal_value = 6;
    string string_value = 7;
    bytes bytes_value = 8;
    string uuid_value = 9;               // The standard form, in lowercase with hyphens.
    google.protobuf.Timestamp timestamp_value = 10;
    google.type.Date date_value = 11;
    google.protobuf.Duration interval_value = 12;
    string json_value = 13;
    ArrayValue array_value = 14;
  }
}

message ArrayValue {
  repeated Value values = 1;
}

// A parameter is a pair of a type and a value. If the type does not match the column or the
// expression, the request fails with TYPE_MISMATCH. There is no implicit type conversion.

message QueryRequest {
  string sql = 1;
  repeated Value params = 2;
  string tenant = 3;          // If omitted, the read does not specify a tenant ID.
  string tag = 4;             // Optional. A name that identifies the operation.
}

message QueryResponse {
  repeated Column columns = 1; // Only the first response frame has it.
  repeated Row rows = 2;
}

message TransactionRequest {
  oneof action {
    BeginTx begin = 1;         // Send it once, at the start of the stream.
    SqlStep execute = 2;       // An SQL statement. It can be EMIT, ACK, CANCEL, or another statement.
    CommitTx commit = 3;
    RollbackTx rollback = 4;
  }
}

message BeginTx {
  string tenant = 1;           // If omitted, the transaction does not specify a tenant ID.
  string idempotency_key = 2;  // If the key is recorded, the stream ends with committed (with replayed set) instead of begun.
  google.protobuf.Duration idempotency_ttl = 3;   // If omitted, 1 hour. The maximum is 7 days.
  string tag = 4;              // Optional. A name that identifies the operation.
}

message CommitTx {}

message RollbackTx {}

message TransactionResponse {
  oneof result {
    BeginTxResult begun = 1;
    StepResult step = 2;
    CommitTxResult committed = 3;
  }
}

message BeginTxResult {}

message CommitTxResult {
  repeated EmitResult emits = 1; // The events that this transaction emitted, in the order they were emitted.
  bool replayed = 2;             // The server returned the first response because of idempotency_key.
}

message ExecuteTxRequest {
  string idempotency_key = 1;
  google.protobuf.Duration idempotency_ttl = 2;   // If omitted, 1 hour. The maximum is 7 days.

  // SQL steps that run in order. Each step can have a conditional guard.
  repeated SqlStep statements = 3;

  // Structured EMIT. It commits atomically with the SQL updates.
  repeated EmitMutation emits = 4;

  // Transactional ACK, NAK, and TERM. They commit with the database updates.
  // If a receipt is not valid, the whole transaction aborts.
  repeated Settlement settlements = 5;

  // The tenant ID. If omitted, the transaction does not specify a tenant ID.
  string tenant = 6;

  // Optional. A name that identifies the operation.
  string tag = 7;
}

message SqlStep {
  string sql = 1;
  repeated Value params = 2;
  // If the count of the statement does not meet the condition, the whole transaction aborts.
  Assertion assert = 3;
}

// A condition on the count of a statement.
message Assertion {
  oneof condition {
    uint64 count_eq = 1;         // Exactly n.
    uint64 count_min = 2;        // n or more.
    uint64 count_max = 3;        // n or less.
  }
}

message ExecuteTxResponse {
  repeated StepResult results = 1;   // One for each element of statements, in the same order.
  repeated EmitResult emits = 2;     // One for each element of emits, in the same order. An element that was not emitted has ignored set.
  bool replayed = 3;                 // The server returned the first response because of idempotency_key.
}

message StepResult {
  uint64 count = 1;              // The count of the statement.
  ResultSet rows = 2;            // The rows that the statement returned. Empty if there are none.
}

message ResultSet {
  repeated Column columns = 1;   // The names and types of the columns.
  repeated Row rows = 2;
}

message Column {
  string name = 1;
  string type = 2;               // The name of the SQL type. For example, "INT64" or "Nullable(STRING)".
}

message Row {
  repeated Value values = 1;
}

message EmitResult {
  string event_id = 1;
  uint64 seq = 2;
  google.protobuf.Timestamp emitted_at = 3;
  google.protobuf.Timestamp visible_at = 4;
  bool ignored = 5;              // The event was not emitted because of ON_CONFLICT_IGNORE. The other fields are empty.
}

message EmitMutation {
  enum OnConflict {
    ON_CONFLICT_REJECT = 0;      // The default.
    ON_CONFLICT_IGNORE = 1;
  }

  string stream = 1;
  string type = 2;
  string tenant = 3;             // For example, "tenant_42".
  map<string, string> headers = 4;
  bytes payload = 5;             // Opaque bytes. The database does not parse them.

  oneof visibility {             // Optional. The time when the event becomes visible.
    google.protobuf.Timestamp visible_at = 6;
    google.protobuf.Duration visible_after = 7;
  }
  string name = 8;               // Allowed only when visibility is set.
  OnConflict on_conflict = 9;    // It has an effect only when name is set.
  string ordering_key = 10;      // Optional. The ordering key.
}

message Ack {}

message Nak {
  google.protobuf.Duration delay = 1;  // If omitted, an exponential backoff that starts from retry_delay_min.
  string reason = 2;                   // Optional.
}

message Term {
  string reason = 1;                   // Optional.
}

message Extend {}

message Settlement {
  string receipt = 1;
  oneof action {
    Ack ack = 2;
    Nak nak = 3;
    Term term = 4;
  }
}

message SettleAction {
  string receipt = 1;
  oneof action {
    Ack ack = 2;
    Nak nak = 3;
    Term term = 4;
    Extend extend = 5;           // Extends the processing deadline (ack_wait).
  }
}

message SettleRequest {
  repeated SettleAction actions = 1;
}

message SettleResponse {
  repeated SettleResult results = 1;   // One for each element of actions, in the same order.
}

message SettleResult {
  string receipt = 1;
  string error_reason = 2;             // Empty on success. On failure, a reason such as RECEIPT_INVALID.
}

message ControlRequest {
  string sql = 1;
  repeated Value params = 2;
}

message ControlResponse {}

message ConsumeRequest {
  oneof action {
    SubscribeInit init = 1;      // Send it once, at the start of the stream.
    PullCredit credit = 2;       // The number of additional messages that the client can receive (backpressure).
  }
}

message SubscribeInit {
  string consumer = 1;           // The name of the Consumer, with a namespace or in the default namespace.
}

message PullCredit {
  uint32 count = 1;
}

message ConsumeResponse {
  DeliveredMessage message = 1;
}

message DeliveredMessage {
  string receipt = 1;            // An opaque string that identifies one delivery.
  string event_id = 2;
  uint64 seq = 3;
  google.protobuf.Timestamp emitted_at = 4;
  string type = 5;
  string tenant = 6;
  uint64 deliver_count = 7;
  map<string, string> headers = 8;
  bytes payload = 9;
  string ordering_key = 10;      // The ordering key. Empty if the event has none.
  uint64 redrive_count = 11;     // The number of times the event was redriven.
  google.protobuf.Duration ack_wait = 12;  // The time until the processing deadline of this delivery.
}
```
<!-- defgen end: proto/osmia/v1/database_service.proto -->

## `tag`

`tag` は、アプリのどの処理が送ったリクエストかを表す名前である（例：`checkout.create_order`）。文の統計と、実行中のクエリの一覧で、絞り込みと集計に使う（[文の統計](system-views.ja.md#文の統計)）。

* `Query`、一括トランザクション、対話型トランザクションに、1 つずつ付けられる。省略できる。
* トランザクションの中の文は、そのトランザクションの `tag` を引き継ぐ。文ごとには付けられない。文は、文の形で見分けられるためである。
* `tag` は、リクエストの項目として渡す。SQL のコメントには書かない。コメントに意味を持たせると、コメントを消したときに統計のまとまり方が変わるためである（[明示的であり、驚かせない](../principles.ja.md#明示的であり驚かせない)）。
* 書式は、[名前の規則](limits.ja.md#名前の規則)にある。合わない場合は、エラー（`INVALID_VALUE`）とする。切り詰めたり、文字を置き換えたりはしない。
* `tag` には、処理の種類を表す名前を入れる。利用者の ID やリクエストの ID のように、リクエストごとに変わる値は入れない。種類が増えすぎた分は、文の統計で「その他」にまとまる（[区切りと上限](system-views.ja.md#区切りと上限)）。
* `tag` は、実行の結果を変えない。冪等キーで比べるリクエストの中身にも含めない（[冪等キー](transactions.ja.md#冪等キーidempotency_key)）。

## テスト用サービス

`--in-memory` で起動したインスタンスでのみ有効になるテスト専用サービスを提供する（[開発とテスト](operations.ja.md#開発とテスト)）。通常起動のサーバーでは拒否する（`INVALID_STATE`）。

<!-- defgen begin: proto/osmia/v1/test_service.proto -->
```protobuf
syntax = "proto3";
package osmia.v1;

import "google/protobuf/duration.proto";
import "google/protobuf/timestamp.proto";

service TestService {
  // Advances the virtual clock by the given duration.
  rpc AdvanceClock(AdvanceClockRequest) returns (AdvanceClockResponse);
}

message AdvanceClockRequest {
  google.protobuf.Duration delta = 1; // A positive duration.
}

message AdvanceClockResponse {
  google.protobuf.Timestamp now = 1;  // The virtual time after the clock advanced.
}
```
<!-- defgen end: proto/osmia/v1/test_service.proto -->

* `delta` が 0 以下の場合は、エラー（`INVALID_VALUE`）とする。

## 型の Protobuf 表現

SQL の型と `Value` のフィールドの対応は次のとおりとする。各型の意味と制約は[型](types.ja.md)にある。

| SQL の型 | Protobuf での表現 |
| --- | --- |
| `BOOL` | `bool` |
| `INT64` | `int64` |
| `UINT64` | `uint64` |
| `FLOAT64` | `double` |
| `DECIMAL(p, s)` | `string` |
| `STRING` | `string` |
| `BYTES` | `bytes` |
| `UUID` | `string`（[`UUID`](types.ja.md#uuid) の小文字標準形式） |
| `TIMESTAMP` | `google.protobuf.Timestamp` |
| `DATE` | `google.type.Date` |
| `INTERVAL` | `google.protobuf.Duration` |
| `JSON` | `string` |
| `Array(T)` | `ArrayValue`（`repeated Value`） |

HTTP/JSON の補助口では、Protobuf の標準の JSON 変換規則に従う。この規則では、`INT64` と `UINT64` の値は JSON の文字列（例：`"42"`）になる。JavaScript の数値では 2⁵³ を超える整数を正確に表せないためである。

## エラー

gRPC の標準のステータスコードに `google.rpc.ErrorInfo` を添えて返す（Google AIP-193 の方式）。

* サーバーが返すエラーは、下の表にある `reason` のどれかを持つ。`reason` が「—」の行は、gRPC コードだけで見分ける。
* 1 つの `reason` は、常に同じ gRPC コードで返す。対応はこの表だけに書く。他の仕様書は、エラーを `reason` で示す。
* `reason` は、呼び出し側の対処が変わる単位で分ける。プログラムを直すしかない誤り（書き方、型、定義）は少数の `reason` にまとめ、細目は `message` と `metadata` で伝える。
* `reason` と `metadata` の項目は、利用者がプログラムで分岐に使える。追加はするが、意味の変更、削除、分割はしない（[互換性](operations.ja.md#互換性)）。`message` は人が読むための文であり、変わることがある。
* `message` の規則と、エラーの大きさの上限は、[エラーの規則](errors-and-logs.ja.md#エラーの規則)にある。
* 各仕様書が「できない」「使えない」「書けない」と定めたことを、文やリクエストに書いた場合は、`INVALID_REQUEST` を返す。別の `reason` を返す場合は、その場所に書く。
* 各仕様書が「持たない」と定めた構文、型、関数を文に書いた場合は、`SQL_SYNTAX` を返す。文法にないためである。仕様書にない型の名前と、関数の名前を書いた場合も、同じである。別の `reason` を返す場合は、その場所に書く。

| `reason` | gRPC コード | 返す場面 | 公式 SDK のやり直し |
| --- | --- | --- | --- |
| `TX_CONFLICT` | `ABORTED` | 対話型トランザクションが競合した。または、実行時間の長い一括トランザクションが競合し続けた（[一括トランザクションのやり直し](transactions.ja.md#一括トランザクションのやり直し)） | 自動でやり直す |
| `NOT_LEADER` | `UNAVAILABLE` | フォロワーにリクエストが届いた。`metadata` にリーダーのアドレスを含める | 自動でやり直す |
| `LEADER_UNAVAILABLE` | `UNAVAILABLE` | 起動中、停止中、またはリーダーがいない | 自動でやり直す |
| `COMMIT_RESULT_UNKNOWN` | `UNKNOWN` | コミットされたかどうか分からない | `idempotency_key` があればやり直す。なければアプリに返す |
| `QUERY_KILLED` | `CANCELLED` | [`KILL QUERY`](system-views.ja.md#systemqueries-と-kill-query) により強制終了された | やり直さない |
| `ASSERTION_FAILED` | `FAILED_PRECONDITION` | 文の件数が `assert` の条件を満たさなかった（[`assert`](sql.ja.md#assert)） | やり直さない |
| `RECEIPT_INVALID` | `FAILED_PRECONDITION` | `receipt` が無効である（[`ACK` / `NAK` / `TERM`](consumers.ja.md#ack--nak--term)） | やり直さない |
| `IDEMPOTENCY_KEY_REUSED` | `FAILED_PRECONDITION` | 記録済みの冪等キーで、中身の違うリクエストが届いた（[冪等キー](transactions.ja.md#冪等キーidempotency_key)） | やり直さない |
| `CHECK_VIOLATION` | `FAILED_PRECONDITION` | `CHECK` 制約に違反した | やり直さない |
| `NOT_NULL_VIOLATION` | `FAILED_PRECONDITION` | `NULL` を許さない列に `NULL` を入れようとした | やり直さない |
| `DEPENDENTS_EXIST` | `FAILED_PRECONDITION` | 依存するものが残っている（[削除](schema-changes.ja.md#削除)、[参照されている列](schema-changes.ja.md#参照されている列)、[認証情報の管理](security.ja.md#認証情報の管理)） | やり直さない |
| `JOB_IN_PROGRESS` | `FAILED_PRECONDITION` | ジョブの枠が埋まっている（[枠](jobs.ja.md#枠)） | やり直さない |
| `INVALID_STATE` | `FAILED_PRECONDITION` | 今の状態では実行できない。例：finalize 前の機能の利用、`admin` を持つ認証情報がなくなる操作、過半数を割るノードの削除、今の状態ではできないジョブの操作 | やり直さない |
| `UNIQUE_VIOLATION` | `ALREADY_EXISTS` | 主キーまたはユニーク制約に違反した | やり直さない |
| `NAMED_EVENT_EXISTS` | `ALREADY_EXISTS` | 同じ名前の、まだ見えていないイベントがすでにある（[時刻指定のイベント](streams.ja.md#時刻指定のイベント)） | やり直さない |
| `OBJECT_ALREADY_EXISTS` | `ALREADY_EXISTS` | 同じ名前のオブジェクトがすでにある | やり直さない |
| `OBJECT_NOT_FOUND` | `NOT_FOUND` | 指定したオブジェクトが存在しない | やり直さない |
| `SQL_SYNTAX` | `INVALID_ARGUMENT` | SQL が文法に合わない | やり直さない |
| `TYPE_MISMATCH` | `INVALID_ARGUMENT` | 型が合わない（[暗黙の型変換の禁止](types.ja.md#暗黙の型変換の禁止)） | やり直さない |
| `TENANT_MISMATCH` | `INVALID_ARGUMENT` | リクエストの中の値が、トランザクションのテナント ID と食い違う（[トランザクションとテナント](tenants.ja.md#トランザクションとテナント)） | やり直さない |
| `INVALID_REQUEST` | `INVALID_ARGUMENT` | 文やリクエストの組み立てが規則に反する。例：主キーのないテーブルの定義、知らない設定項目、`Query` に渡した書き込みの文 | やり直さない |
| `INVALID_VALUE` | `INVALID_ARGUMENT` | 値が、型の書式、名前の規則、形式の上限に合わない。例：`UUID` の書式の誤り、不正な JSON、存在しない日付、長すぎる名前 | やり直さない |
| `VALUE_OUT_OF_RANGE` | `OUT_OF_RANGE` | 演算や変換の結果が、型の範囲や桁に収まらない | やり直さない |
| `DIVISION_BY_ZERO` | `OUT_OF_RANGE` | 0 で割った | やり直さない |
| `STREAM_FULL` | `RESOURCE_EXHAUSTED` | Stream が `max_size` に達した（[`CREATE STREAM`](streams.ja.md#create-stream)） | やり直さない |
| `TENANT_QUOTA_EXCEEDED` | `RESOURCE_EXHAUSTED` | テナントが `max_size_per_tenant` に達した（[`CREATE STREAM`](streams.ja.md#create-stream)） | やり直さない |
| `DISK_FULL` | `RESOURCE_EXHAUSTED` | ディスクの空きが足りない（[ディスクの空きと書き込みの失敗](operations.ja.md#ディスクの空きと書き込みの失敗)） | やり直さない |
| `TX_TOO_LARGE` | `RESOURCE_EXHAUSTED` | トランザクションの書き込みが上限を超えた（[大きさと時間の上限](limits.ja.md#大きさと時間の上限)） | やり直さない |
| `SNAPSHOT_EXPIRED` | `RESOURCE_EXHAUSTED` | スナップショットを保持できる時間を超えた（[大きさと時間の上限](limits.ja.md#大きさと時間の上限)） | やり直さない |
| `SIZE_LIMIT_EXCEEDED` | `RESOURCE_EXHAUSTED` | 行、リクエスト、応答、またはイベントが、大きさの上限を超えた（[大きさと時間の上限](limits.ja.md#大きさと時間の上限)） | やり直さない |
| — | `DEADLINE_EXCEEDED` | クライアントの期限切れ。結果は分からない | `idempotency_key` があればやり直す。なければアプリに返す |
| — | `CANCELLED` | クライアントが中断した | やり直さない |
| — | `PERMISSION_DENIED` | 権限がない | やり直さない |
| — | `UNAUTHENTICATED` | 認証に失敗した | トークンを取得するコールバックがあれば、新しいトークンでやり直す（[接続・認証・機能レベル](sdk.ja.md#接続認証機能レベル)） |
| — | `INTERNAL` | DB の不具合 | やり直さない |

`metadata` の項目は次のとおりである。値はすべて文字列で、番号は 10 進数で書く。当てはまらない項目は付けない。

| 項目 | 内容 | 付く `reason` |
| --- | --- | --- |
| `stepIndex` | 失敗した文の番号。`ExecuteTx` の `statements` の中の位置で、0 から数える | 文の実行で起きたエラー |
| `emitIndex` | 失敗した構造化 `Emit` の番号。`emits` の中の位置で、0 から数える | 構造化 `Emit` で起きたエラー |
| `settlementIndex` | 失敗した決着の番号。`settlements` の中の位置で、0 から数える | 決着で起きたエラー |
| `objectType` | オブジェクトの種類 | `OBJECT_NOT_FOUND`、`OBJECT_ALREADY_EXISTS`、`DEPENDENTS_EXIST` |
| `objectName` | オブジェクトの名前。名前空間を付ける | 同上 |
| `table` | テーブルの名前。名前空間を付ける | `UNIQUE_VIOLATION`、`CHECK_VIOLATION`、`NOT_NULL_VIOLATION` |
| `constraint` | 制約の名前 | `UNIQUE_VIOLATION`、`CHECK_VIOLATION` |
| `column` | 列の名前 | `NOT_NULL_VIOLATION` |
| `leaderAddress` | リーダーの、クライアント向けのアドレス | `NOT_LEADER` |
| `limit` | 超えた上限。`row`、`request`、`response`、`event` のどれか | `SIZE_LIMIT_EXCEEDED` |
| `jobId` | 枠を埋めているジョブの ID | `JOB_IN_PROGRESS` |

* `objectType` の値は、`schema`、`table`、`column`、`index`、`constraint`、`stream`、`consumer`、`role`、`token`、`token_issuer`、`job`、`query`、`node` のどれかである。
* 対話型トランザクションでは、`stepIndex` を付けない。文を 1 つずつ送るためである。
* `ErrorInfo` の `domain` は、常に `osmiadb` とする。
* サーバーは、実行していないことが確実な場合にだけ `UNAVAILABLE` を返す。
* 公式 SDK は、利用者が `idempotency_key` を付けていなければ自動で付ける。これにより、結果が分からない場合でも安全にやり直せる。
* HTTP/JSON の補助口では、Connect の標準の対応表に従って HTTP のステータスに変換する。
