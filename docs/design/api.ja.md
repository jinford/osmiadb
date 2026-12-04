# API

OsmiaDB は、**gRPC（Protobuf）を正規プロトコル**とし、**HTTP/JSON（Connect プロトコル）を補助口**として提供する。公式 SDK が担う自動やり直し・リース延長・型正規化などのクライアント契約は[公式 SDK の契約](sdk.ja.md)にある。

## 設計方針

1. **1 つのトランザクションモデルに対する 2 つの RPC（[トランザクション](transactions.ja.md)）：**
   一括トランザクションは `ExecuteTx`（単一 RPC）で、対話型トランザクションは `Transaction`（gRPC 双方向ストリーム）で提供する。`ExecuteTx` は 1 回の RPC にテナント ID、条件ガード付き SQL 文、構造化 `AppendBatch`、構造化 `Emit`、決着（`Settlement`）、冪等キーをまとめて送れるため、HTTP/JSON からもそのまま利用できる。公式 SDK は、対話型トランザクションを関数として受け取り、競合時に自動でやり直す API（例：`db.Transaction(ctx, func(tx) error)`）を主な入り口とする。
2. **SQL 文と構造化フィールドの併用：**
   `EMIT`、`CANCEL`、`ACK` / `NAK` / `TERM`、および Append-Only テーブルへの追記（`AppendBatch`）は、SQL 文としてだけでなく、`ExecuteTx` の Protobuf 構造化フィールドとしても渡せる。
   * **原則の例外（[やり方はひとつだけ](../principles.ja.md#やり方はひとつだけ)）：** SQL では `EMIT ... FROM`、`INSERT ... SELECT`、`RETURNING`、対話型トランザクション、CLI で自然に書け、構造化フィールドでは実行時まで数が決まらない `headers`、バイナリペイロード、大量行のバッチ追記を SQL 文字列の組み立てやエスケープなしに型安全かつ高スループットに扱えるためである。
   * 構造化 `EmitMutation` は、`EMIT` 文の `FROM` 句と `RETURNING` 句以外の句に対応する（`visible_at` は `VISIBLE AT` に、`visible_after` は `VISIBLE AFTER` に対応する）。
   * 構造化 `AppendBatch` は、Append-Only テーブルへの複数行の一括追記に対応する（通常テーブルを指定した場合はエラー `INVALID_REQUEST`）。省略された列には `DEFAULT`（およびテナント付きトランザクションの `TENANT BY` 列にはトランザクションのテナント ID、生成列は自動計算）を適用し、権限・型・`NOT NULL`・`CHECK` 制約・テナント一致・大きさの上限は SQL の `INSERT` と同じ規則で検証する。
     * `columns` に重複した列名や生成列を指定した場合、または各 `Row` の値の数が `columns` の数と一致しない場合はエラー（`INVALID_REQUEST`）とする。
     * `rows` が空の場合も、テーブルの存在・権限・`columns` の妥当性を検証したうえで `count = 0` を返す。
   * 複数を併用した場合は、`statements`（記述順）→ `appends`（記述順）→ `emits`（記述順）→ `settlements`（記述順）の順に処理する。
3. **Consumer の購読専用ストリーム：**
   Consumer の購読は同一 gRPC サービス上の双方向ストリーム `Consume` で提供する。HTTP/2 の多重化により 1 本の TCP 接続で複数の Consumer を並列に処理でき、クライアントが送るクレジットで配信量を制御する。公式 SDK は処理中の自動リース延長（`EXTEND`）と Graceful Shutdown を標準提供する。
4. **読み取り専用 RPC、HTTP/JSON の対応範囲、認証：**
   * `Query` RPC は、読み取り専用である。どの文をどの RPC で送れるかは、[文の送り方](sql.ja.md#文の送り方)にある。
   * HTTP/JSON 補助口は単一 RPC（`ExecuteTx`、`Settle`、`Control`、`GetServerInfo`）とサーバーストリーミングの `Query` に対応する。双方向ストリーム（`Transaction`、`Consume`）は gRPC 専用とする。
   * 認証トークンは gRPC メタデータまたは HTTP ヘッダの `Authorization: Bearer <token>` で渡す（[認証の方式](security.ja.md#認証の方式)）。
   * リクエストには、`traceparent` ヘッダ（W3C Trace Context）を付けられる（[エラーとログの突き合わせ](errors-and-logs.ja.md#エラーとログの突き合わせ)）。
   * `x-osmia-min-catalog-version` ヘッダは、`ExecuteTx`、`Transaction`、`Query` に加え、`Consume` と `Control` でも指定できる。10 進の非負整数として不正な値は `INVALID_VALUE`、追いつき中に Meta Raft へ到達できない場合は `LEADER_UNAVAILABLE` を返す。
   * 複数シャードにまたがる `SettleRequest` で一部シャードが処理済み・別シャードが到達不能となった場合、実行済み操作があるため RPC 全体を `UNAVAILABLE` で失敗させず、失敗した要素の `SettleResult.error_reason` に `LEADER_UNAVAILABLE` を返す。

## gRPC サービス定義

<!-- defgen begin: proto/osmia/v1/database_service.proto -->
```protobuf
syntax = "proto3";
package osmia.v1;

import "google/protobuf/duration.proto";
import "google/protobuf/struct.proto";
import "google/protobuf/timestamp.proto";
import "google/type/date.proto";

// The headers of the requests and the responses, in the gRPC metadata or in
// HTTP:
//   x-osmia-catalog-version      response  The catalog_version that a DDL
//                                          transaction made final.
//   x-osmia-min-catalog-version  request   The Data Shard runs the request
//                                          with a catalog of this version or
//                                          newer, so that an INSERT in
//                                          another transaction right after a
//                                          DDL is linearizable.
service DatabaseService {
  // Read-only query. It reads a snapshot.
  rpc Query(QueryRequest) returns (stream QueryResponse);   // The result comes back in parts.

  // Batch transaction. It commits SQL, EMIT, and transactional ACK atomically.
  rpc ExecuteTx(ExecuteTxRequest) returns (ExecuteTxResponse);

  // Interactive transaction. It reads a snapshot and checks for conflicts at commit.
  rpc Transaction(stream TransactionRequest) returns (stream TransactionResponse);

  // Consumer subscription. Delivery is a pull with credits, and it has backpressure.
  rpc Consume(stream ConsumeRequest) returns (stream ConsumeResponse);

  // Settlement outside a transaction. It sends one or more Ack, Nak, Term, Cancel, or Extend actions.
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
    StructValue struct_value = 15;
    MapValue map_value = 16;
  }
}

message ArrayValue {
  repeated Value values = 1;
}

// The values of the fields, in the order of the fields. The names of the
// fields are in the type of the column.
message StructValue {
  repeated Value fields = 1;
}

// The entries of a map. The server returns them in the order of the keys.
message MapValue {
  repeated MapEntry entries = 1;
}

message MapEntry {
  Value key = 1;
  Value value = 2;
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

  // Transactional ACK, NAK, TERM, and CANCEL. They commit with the database updates.
  // If a receipt is not valid, the whole transaction aborts.
  repeated Settlement settlements = 5;

  // The tenant ID. If omitted, the transaction does not specify a tenant ID.
  string tenant = 6;

  // Optional. A name that identifies the operation.
  string tag = 7;

  // Structured appends to Append-Only tables. They commit atomically with the SQL updates.
  repeated AppendBatch appends = 8;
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
  repeated AppendResult appends = 4; // One for each element of appends, in the same order.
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

// Rows to append to an Append-Only table.
message AppendBatch {
  string table = 1;            // Append-Only table name, with or without namespace.
  repeated string columns = 2; // Column names in the order of values in each row.
  repeated Row rows = 3;       // Rows to append. Each row has the same number of values as columns.
}

message AppendResult {
  uint64 count = 1;            // Number of rows appended.
}

message EmitResult {
  string event_id = 1;
  uint64 seq = 2;
  google.protobuf.Timestamp emitted_at = 3;
  google.protobuf.Timestamp visible_at = 4;
  bool ignored = 5;              // The event was not emitted because of ON_CONFLICT_IGNORE. The other fields are empty.
  string receipt = 6;            // Set when visibility was specified; valid while the event is not visible yet.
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

message Cancel {}

message Extend {}

message Settlement {
  string receipt = 1;
  oneof action {
    Ack ack = 2;
    Nak nak = 3;
    Term term = 4;
    Cancel cancel = 5;
  }
}

message SettleAction {
  string receipt = 1;
  oneof action {
    Ack ack = 2;
    Nak nak = 3;
    Term term = 4;
    Extend extend = 5;           // Extends the deadline of a delivery (ack_wait) or of a VISIBLE AFTER event.
    Cancel cancel = 6;           // Cancels a scheduled event before it becomes visible.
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

## `Query` の結果

`Query` は、1 つのスナップショットを読み、行を分けて返す（複数シャードにまたがる `CROSS TENANT` の横断 `Query` は各シャード内のスナップショットを読み、シャード間の厳密な同一瞬間スナップショットは約束しない。[読み取りの一貫性](high-availability.ja.md#読み取りの一貫性)）。

* 行の後にエラーが届いた場合、それまでに届いた行は、そのスナップショットの結果の先頭の部分である。結果は、完全ではない。例は、`SNAPSHOT_EXPIRED`、`QUERY_KILLED`、後の行の評価のエラー、接続の切断である。
* サーバーは、送った行を取り消せない。続きが要る場合は、アプリが、受け取った最後のキーから新しいクエリを始める。新しいクエリは、別のスナップショットを読む。
* サーバーは、gRPC のフロー制御に従う。クライアントが読むのを止めると、サーバーは走査を止める。
* 公式 SDK がやり直す時点は、[自動やり直しと冪等性](sdk.ja.md#自動やり直しと冪等性)にある。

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

* `delta` が 0 以下の場合、ない場合、`google.protobuf.Duration` として正しくない場合、仮想時計を timestamp の範囲の外まで進める場合は、エラー（`INVALID_VALUE`）とする。

## 型の Protobuf 表現

SQL の型と `Value` のフィールドの対応は次のとおりとする。各型の意味と制約は[型](types.ja.md)にある。

<!-- defgen begin: defs/sqltypes.txtpb#protobuf -->
| SQL の型 | Protobuf での表現 |
| --- | --- |
| `BOOL` | `bool` |
| `INT64` | `int64` |
| `UINT64` | `uint64` |
| `DECIMAL(p, s)` | `string` |
| `FLOAT64` | `double` |
| `STRING` | `string` |
| `BYTES` | `bytes` |
| `UUID` | `string` (the standard form in lowercase) |
| `TIMESTAMP` | `google.protobuf.Timestamp` |
| `DATE` | `google.type.Date` |
| `INTERVAL` | `google.protobuf.Duration` |
| `JSON` | `string` |
| `Array(T)` | `ArrayValue` (`repeated Value`) |
| `Struct(<name> T, ...)` | `StructValue` (`repeated Value`, in the order of the fields) |
| `Map(K, V)` | `MapValue` (`repeated MapEntry`. A `MapEntry` has the `Value`s `key` and `value`) |
| `REF(<table>)` | The field of the type of the primary key of the table |
<!-- defgen end: defs/sqltypes.txtpb#protobuf -->

* `UUID` の標準形式は、[`UUID`](types.ja.md#uuid) にある。
* `StructValue` は、フィールドの名前を持たない。フィールドの名前と型は、結果の `Column.type` の型の名前で送る。例：`Struct(id INT64, name Nullable(STRING))`。型の名前は、SQL で型を書く形と同じである。値ごとに名前を送らないのは、型に一度書けば足りるためである。
* `StructValue` の値の数が、フィールドの数と違う場合は、エラー（`TYPE_MISMATCH`）とする。
* サーバーが返す `MapValue` の要素は、キーの昇順に並ぶ（[`Map`](types.ja.md#map)）。サーバーは、どの順に並んだ `MapValue` も受け付ける。

HTTP/JSON の補助口では、Protobuf の標準の JSON 変換規則に従う。この規則では、`INT64` と `UINT64` の値は JSON の文字列（例：`"42"`）になる。JavaScript の数値では 2⁵³ を超える整数を正確に表せないためである。

## エラー

gRPC の標準のステータスコードに `google.rpc.ErrorInfo` を添えて返す（Google AIP-193 の方式）。

* サーバーが返すエラーは、下の表にある `reason` のどれかを持つ。`reason` が「—」の行は、gRPC コードだけで見分ける。その行のエラーには、`google.rpc.ErrorInfo` を添えない。
* 1 つの `reason` は、常に同じ gRPC コードで返す。対応はこの表だけに書く。他の仕様書は、エラーを `reason` で示す。
* `reason` は、呼び出し側の対処が変わる単位で分ける。プログラムを直すしかない誤り（書き方、型、定義）は少数の `reason` にまとめ、細目は `message` と `metadata` で伝える。
* `reason` と `metadata` の項目は、利用者がプログラムで分岐に使える。追加はするが、意味の変更、削除、分割はしない（[互換性](operations.ja.md#互換性)）。`message` は人が読むための文であり、変わることがある。
* `message` の規則と、エラーの大きさの上限は、[エラーの規則](errors-and-logs.ja.md#エラーの規則)にある。
* 各仕様書が「できない」「使えない」「書けない」と定めたことを、文やリクエストに書いた場合は、`INVALID_REQUEST` を返す。別の `reason` を返す場合は、その場所に書く。
* 各仕様書が「持たない」と定めた構文、型、関数を文に書いた場合は、`SQL_SYNTAX` を返す。文法にないためである。仕様書にない型の名前と、関数の名前を書いた場合も、同じである。別の `reason` を返す場合は、その場所に書く。

<!-- defgen begin: defs/reasons.txtpb#errors -->
| `reason` | gRPC コード | 返す場面 | 公式 SDK のやり直し |
| --- | --- | --- | --- |
| `TX_CONFLICT` | `ABORTED` | An interactive transaction had a conflict. Or, a batch transaction that runs for a long time kept having conflicts | Retries automatically |
| `LEADER_UNAVAILABLE` | `UNAVAILABLE` | The server is starting or stopping, or there is no leader | Retries automatically |
| `ISSUER_KEYS_UNAVAILABLE` | `UNAVAILABLE` | A JWT came from an issuer whose public keys (JWKS) the server has never fetched. A new token does not help | Retries automatically |
| `COMMIT_RESULT_UNKNOWN` | `UNKNOWN` | It is not known whether the transaction was committed | Retries when the request has an `idempotency_key`. Otherwise, returns the error to the application |
| `QUERY_KILLED` | `CANCELLED` | `KILL QUERY` stopped the query | Does not retry |
| `ASSERTION_FAILED` | `FAILED_PRECONDITION` | The count of a statement did not meet the condition of `assert` | Does not retry |
| `RECEIPT_INVALID` | `FAILED_PRECONDITION` | The `receipt` is not valid | Does not retry |
| `IDEMPOTENCY_KEY_REUSED` | `FAILED_PRECONDITION` | A request with different content came with an idempotency key that is already recorded | Does not retry |
| `CHECK_VIOLATION` | `FAILED_PRECONDITION` | A `CHECK` constraint was violated | Does not retry |
| `NOT_NULL_VIOLATION` | `FAILED_PRECONDITION` | A statement tried to put `NULL` in a column that does not allow `NULL` | Does not retry |
| `REFERENCE_VIOLATION` | `FAILED_PRECONDITION` | A value of a `REF` column names a row that does not exist | Does not retry |
| `DEPENDENTS_EXIST` | `FAILED_PRECONDITION` | Something that depends on the object still exists | Does not retry |
| `JOB_IN_PROGRESS` | `FAILED_PRECONDITION` | The slots for jobs are full | Does not retry |
| `INVALID_STATE` | `FAILED_PRECONDITION` | The operation cannot run in the current state. Examples: the use of a feature before finalize, an operation that leaves no credential with `admin`, the removal of nodes that leaves less than a majority, an operation on a job that the state of the job does not allow | Does not retry |
| `UNIQUE_VIOLATION` | `ALREADY_EXISTS` | A primary key or a unique constraint was violated | Does not retry |
| `NAMED_EVENT_EXISTS` | `ALREADY_EXISTS` | An event with the same name that is not visible yet already exists | Does not retry |
| `OBJECT_ALREADY_EXISTS` | `ALREADY_EXISTS` | An object with the same name already exists | Does not retry |
| `OBJECT_NOT_FOUND` | `NOT_FOUND` | The object that the request names does not exist | Does not retry |
| `SQL_SYNTAX` | `INVALID_ARGUMENT` | The SQL does not follow the grammar | Does not retry |
| `TYPE_MISMATCH` | `INVALID_ARGUMENT` | The types do not match | Does not retry |
| `TENANT_MISMATCH` | `INVALID_ARGUMENT` | A value in the request differs from the tenant ID of the transaction | Does not retry |
| `INVALID_REQUEST` | `INVALID_ARGUMENT` | The form of a statement or a request breaks a rule. Examples: the definition of a table with no primary key, an unknown setting, a write statement in `Query` | Does not retry |
| `INVALID_VALUE` | `INVALID_ARGUMENT` | A value does not match the format of its type, the rules for names, or a limit of a format. Examples: a wrong format of a `UUID`, JSON that is not valid, a date that does not exist, a name that is too long | Does not retry |
| `VALUE_OUT_OF_RANGE` | `OUT_OF_RANGE` | The result of an operation or a conversion does not fit in the range or the digits of the type | Does not retry |
| `DIVISION_BY_ZERO` | `OUT_OF_RANGE` | A value was divided by 0 | Does not retry |
| `STREAM_FULL` | `RESOURCE_EXHAUSTED` | The stream reached its `max_size` | Does not retry |
| `TENANT_QUOTA_EXCEEDED` | `RESOURCE_EXHAUSTED` | The tenant reached the `max_size_per_tenant` of the stream | Does not retry |
| `DISK_FULL` | `RESOURCE_EXHAUSTED` | The disk does not have enough free space | Does not retry |
| `TX_TOO_LARGE` | `RESOURCE_EXHAUSTED` | The writes of the transaction, or the record of the ranges that it read, exceeded the limit | Does not retry |
| `SNAPSHOT_EXPIRED` | `RESOURCE_EXHAUSTED` | The snapshot was held longer than the time that the server can hold a snapshot | Does not retry |
| `SIZE_LIMIT_EXCEEDED` | `RESOURCE_EXHAUSTED` | A row, a request, a response, an event, the working memory of a statement, a value that an expression computes, a definition, or the catalog exceeded its size limit | Does not retry |
| `SERVER_BUSY` | `RESOURCE_EXHAUSTED` | The server already has the largest number of transactions and `Query` calls in progress. The request did not run | Retries automatically |
| — | `DEADLINE_EXCEEDED` | The deadline of the client passed. The result is not known | Retries when the request has an `idempotency_key`. Otherwise, returns the error to the application |
| — | `CANCELLED` | The client canceled the request. If the server had already handed the commit to the Journal, the result is not known | Does not retry |
| — | `PERMISSION_DENIED` | The caller does not have the privilege | Does not retry |
| — | `UNAUTHENTICATED` | The authentication failed | Retries with a new token when the application gives a callback that gets a token |
| — | `UNIMPLEMENTED` | The request uses a feature that this version does not build | Does not retry |
| — | `INTERNAL` | A defect in the DB | Does not retry |
<!-- defgen end: defs/reasons.txtpb#errors -->

* `CANCELLED` の結果が分からない場合があるのは、Journal がエントリを受け取った後は、リクエストを止めてもエントリの確定は止まらないためである（[責務と、その境界](architecture.ja.md#責務とその境界)）。

表の行の詳しい規則は、次の節にある。

* `TX_CONFLICT`：[一括トランザクションのやり直し](transactions.ja.md#一括トランザクションのやり直し)
* `QUERY_KILLED`：[`KILL QUERY`](system-views.ja.md#systemqueries-と-kill-query)
* `ASSERTION_FAILED`：[`assert`](sql.ja.md#assert)
* `RECEIPT_INVALID`：[`ACK` / `NAK` / `TERM`](consumers.ja.md#ack--nak--term)
* `IDEMPOTENCY_KEY_REUSED`：[冪等キー](transactions.ja.md#冪等キーidempotency_key)
* `REFERENCE_VIOLATION`：[リンクの検査](tables.ja.md#リンクの検査)、[リンクとテナント](tenants.ja.md#リンクとテナント)
* `DEPENDENTS_EXIST`：[削除](schema-changes.ja.md#削除)、[参照されている列](schema-changes.ja.md#参照されている列)、[リンクの検査](tables.ja.md#リンクの検査)、[`TRUNCATE` と `PURGE`](tenants.ja.md#truncate-と-purge)、[認証情報の管理](security.ja.md#認証情報の管理)
* `JOB_IN_PROGRESS`：[枠](jobs.ja.md#枠)
* `NAMED_EVENT_EXISTS`：[時刻指定のイベント](streams.ja.md#時刻指定のイベント)
* `TYPE_MISMATCH`：[暗黙の型変換の禁止](types.ja.md#暗黙の型変換の禁止)
* `TENANT_MISMATCH`：[トランザクションとテナント](tenants.ja.md#トランザクションとテナント)
* `STREAM_FULL`、`TENANT_QUOTA_EXCEEDED`：[`CREATE STREAM`](streams.ja.md#create-stream)
* `DISK_FULL`：[ディスクの空きと書き込みの失敗](operations.ja.md#ディスクの空きと書き込みの失敗)
* `TX_TOO_LARGE`、`SNAPSHOT_EXPIRED`、`SIZE_LIMIT_EXCEEDED`：[大きさと時間の上限](limits.ja.md#大きさと時間の上限)
* `SERVER_BUSY`：[上限を超えたときのエラー](limits.ja.md#上限を超えたときのエラー)
* `UNAUTHENTICATED` のやり直し：[接続・認証・機能レベル](sdk.ja.md#接続認証機能レベル)
* `UNIMPLEMENTED`：[途中の版の規則](../roadmap.ja.md#途中の版の規則)

表にない gRPC コードと `reason` の組を、公式 SDK がやり直すかどうかは、[自動やり直しと冪等性](sdk.ja.md#自動やり直しと冪等性)にある。

`metadata` の項目は次のとおりである。値はすべて文字列で、番号は 10 進数で書く。当てはまらない項目は付けない。

<!-- defgen begin: defs/reasons.txtpb#metadata_fields -->
| 項目 | 内容 | 付く `reason` |
| --- | --- | --- |
| `stepIndex` | The number of the statement that failed. It is the position in the `statements` of `ExecuteTx`, counted from 0 | Errors of a statement of `ExecuteTx`, also errors in its parsing and its parameters. `TX_CONFLICT` of `ExecuteTx`, for the statement of the read that conflicted |
| `appendIndex` | The number of the structured `AppendBatch` that failed. It is the position in `appends` of `ExecuteTx`, counted from 0 | Errors in a structured `AppendBatch` |
| `rowIndex` | The number of the row that failed in the batch. It is the position in `rows` of the `AppendBatch`, counted from 0 | Errors in the check or the write of one row, such as `TYPE_MISMATCH`, `NOT_NULL_VIOLATION`, `CHECK_VIOLATION`, `TENANT_MISMATCH`, `INVALID_VALUE`, and `SIZE_LIMIT_EXCEEDED` |
| `emitIndex` | The number of the structured `Emit` that failed. It is the position in `emits`, counted from 0 | Errors in a structured `Emit` |
| `settlementIndex` | The number of the settlement that failed. It is the position in `settlements`, counted from 0 | Errors in a settlement |
| `objectType` | The kind of the object. One of `schema`, `table`, `column`, `index`, `constraint`, `stream`, `consumer`, `role`, `token`, `token_issuer`, `job`, `query`, `node` | `OBJECT_NOT_FOUND`, `OBJECT_ALREADY_EXISTS`, `DEPENDENTS_EXIST`, `TX_CONFLICT` |
| `objectName` | The name of the object, with its namespace. The name of a column, an index, or a constraint is `<table>.<name>`, without the namespace | `OBJECT_NOT_FOUND`, `OBJECT_ALREADY_EXISTS`, `DEPENDENTS_EXIST`, `TX_CONFLICT` |
| `table` | The name of the table, with its namespace | `UNIQUE_VIOLATION`, `CHECK_VIOLATION`, `NOT_NULL_VIOLATION`, `REFERENCE_VIOLATION` |
| `constraint` | The name of the constraint | `UNIQUE_VIOLATION`, `CHECK_VIOLATION` |
| `column` | The name of the column | `NOT_NULL_VIOLATION`, `REFERENCE_VIOLATION` |
| `limit` | The limit that was exceeded. One of `row`, `request`, `response`, `event`, `statement_memory`, `computed_value`, `definition`, `catalog`, `writes`, `read_record`, `transactions_in_progress` | `SIZE_LIMIT_EXCEEDED`, `TX_TOO_LARGE`, `SERVER_BUSY` |
| `jobId` | The ID of the job that holds the slot | `JOB_IN_PROGRESS` |
| `sqlOffset` | The position of the error in the SQL text of the statement. It is the byte offset in the UTF-8 text, counted from 0 | `SQL_SYNTAX`, `TYPE_MISMATCH` |
| `keyType` | The kind of the key that the read that conflicted used, as the column `key_type` of `EXPLAIN` shows it. One of `PRIMARY KEY`, `UNIQUE`, `INDEX`, `REF`, `TIME INDEX` | `TX_CONFLICT` |
| `keyName` | The name of the unique constraint, the index, or the `REF` column whose key the read that conflicted used, as the column `key_name` of `EXPLAIN` shows it | `TX_CONFLICT` |
| `rangeColumns` | The columns that narrow the range of the read that conflicted, in order, separated by `,`, as the column `range_columns` of `EXPLAIN` shows them. It is empty when no condition narrows the range | `TX_CONFLICT` |
| `path` | Which read of the statement conflicted, as the column `path` of `EXPLAIN` shows it | `TX_CONFLICT` |
<!-- defgen end: defs/reasons.txtpb#metadata_fields -->

* 列、索引、制約の `objectName` に名前空間を付けないのは、どれもテーブルの中で一意な名前であり、文の中で列を `<テーブル>.<列>` の形で指すのと同じ形にするためである。
* 対話型トランザクションでは、`stepIndex` を付けない。文を 1 つずつ送るためである。
* `stepIndex` を文の構文解析とパラメータのエラーにも付けるのは、どちらも位置が 1 つの文に決まるためである。
* 削除されたテーブルに書き込んだトランザクションが、コミットで受け取る `OBJECT_NOT_FOUND`（[実行中のトランザクションへの影響](schema-changes.ja.md#実行中のトランザクションへの影響)）には、`stepIndex` を付けない。このエラーは、文を実行したときではなく、すべての文を実行した後のコミットで起きるためである。そのテーブルに書いた文が、2 つ以上あることもある。
* `sqlOffset` は、エラーの位置がその文の中で分かる場合に付ける。バイト数で数えるのは、文が UTF-8 のバイト列として届き、どのクライアントでも同じ位置を指すためである。行と列の組は、タブと行の終わりの規則が要るため、使わない。
* `SQL_SYNTAX` の `message` は、位置にあるトークンの種類を書き、トークンの文字列は書かない（[エラーとログに書かないもの](errors-and-logs.ja.md#エラーとログに書かないもの)）。CLI と公式 SDK は、自分が持つ文の写しと `sqlOffset` から、位置を示す。
* `TX_CONFLICT` の `metadata` は、競合した読み取りを名指しする。サーバーと公式 SDK がやり直すため、競合は時間としてしか見えず、開発者はどの読み取りを直せばよいか分からないためである。
* 読み取りは、[`EXPLAIN`](sql.ja.md#explain) の行と同じ項目で名指しする。対象（`objectType`、`objectName`）、使ったキー（`keyType`、`keyName`）、範囲を狭めた列（`rangeColumns`）、パス（`path`）である。開発者が、エラーの項目と、その文の `EXPLAIN` の行を、同じ名前で突き合わせられるようにするためである。キーの値は書かない（[エラーとログに書かないもの](errors-and-logs.ja.md#エラーとログに書かないもの)）。
* 競合した読み取りが 2 つ以上ある場合は、そのうち最初の文の読み取りを 1 つだけ名指しする。文の順は、トランザクションが文を実行した順である。すべてを書くと、エラーの大きさの上限を超えることがあるためである。その文を直した後も競合すれば、次の読み取りが分かる。
* 一括トランザクションでは、`stepIndex` で、競合した読み取りの文を示す。対話型トランザクションの `TX_CONFLICT` には、他のエラーと同じく `stepIndex` を付けない。アプリは途中の結果を見て次の文を選ぶので、文の番号からは、コードのどの文かが分からないためである。読み取りの項目で、文が分かる。
* `EXPLAIN` が行を返す読み取り（走査、パス、リンクの検査）では、項目の値は、その行の値と同じである。`EXPLAIN` が `NULL` を返す項目は、付けない。
* 文が書く行のキーの読み取りは、`EXPLAIN` が行を返さないが、名指しする。`INSERT` が、キーがまだないことを読んだとみなす読み取り（[競合の条件](transactions.ja.md#競合の条件)）などである。`keyType` は `PRIMARY KEY` か `UNIQUE` で、`rangeColumns` はキーのすべての列である。`path` は付けない。同じキーの行を、2 つのトランザクションが同時に書いたことが分かる。
* 文が使った定義を、後からコミットした DDL が変えたために競合した場合は、`objectType` と `objectName` だけを付ける。キーを読んでいないためである。項目がそれだけであることで、行の取り合いではなく、スキーマの変更が原因だと分かる。
* DDL と認証・権限の文の読み取り（[競合の条件](transactions.ja.md#競合の条件)の、変える定義と条件）と、冪等キーの記録の読み取りは、名指ししない。DDL は一括トランザクションでしか送れず、サーバーがやり直すため、`TX_CONFLICT` が届くことはまれだからである。一括トランザクションでは、`stepIndex` は付ける。
* conflict history が上限のためにエントリを捨てたなど、読んだ範囲への書き込みを確かめられずに競合とした場合は、読み取りの項目を付けない。競合した読み取りがないためである。
* `rangeColumns` は、列の名前を `,` でつないだ 1 つの文字列である。`metadata` の値は、すべて文字列だからである。列の名前は `,` を含まない（[名前の規則](limits.ja.md#名前の規則)）。条件が範囲を狭めない読み取りでは、空の文字列を付ける。項目がないことと区別し、全件の走査であることを示すためである。
* `ErrorInfo` の `domain` は、常に `osmiadb` とする。
* サーバーは、実行していないことが確実な場合にだけ `UNAVAILABLE` を返す。
* 公式 SDK は、利用者が `idempotency_key` を付けていなければ自動で付ける。これにより、結果が分からない場合でも安全にやり直せる。
* HTTP/JSON の補助口では、Connect の標準の対応表に従って HTTP のステータスに変換する。
