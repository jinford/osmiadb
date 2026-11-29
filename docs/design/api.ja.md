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
   * `Query` RPC で実行できるのは読み取り専用文（`SELECT` と `EXPLAIN`）のみとする。書き込みや DDL を渡した場合はエラーとする。
   * HTTP/JSON 補助口は単一 RPC（`ExecuteTx`、`Settle`、`GetServerInfo`）とサーバーストリーミングの `Query` に対応する。双方向ストリーム（`Transaction`、`Consume`）は gRPC 専用とする。
   * 認証トークンは gRPC メタデータまたは HTTP ヘッダの `Authorization: Bearer <token>` で渡す（[認証の方式](security.ja.md#認証の方式)）。

## gRPC サービス定義

```protobuf
syntax = "proto3";
package osmia.v1;

import "google/protobuf/duration.proto";
import "google/protobuf/struct.proto";
import "google/protobuf/timestamp.proto";
import "google/type/date.proto";

service DatabaseService {
  // 読み取り専用クエリ（スナップショット読み取り）
  rpc Query(QueryRequest) returns (stream QueryResponse);   // 結果は分割して返す

  // 一括トランザクション（SQL + EMIT + Transactional ACK を単一WALで確定）
  rpc ExecuteTx(ExecuteTxRequest) returns (ExecuteTxResponse);

  // 対話型トランザクション（スナップショット読み取り＋コミット時の競合検証）
  rpc Transaction(stream TransactionRequest) returns (stream TransactionResponse);

  // Consumer 購読（クレジット制 Pull / バックプレッシャー付き配信）
  rpc Consume(stream ConsumeRequest) returns (stream ConsumeResponse);

  // トランザクション外の決着（1件または複数件の Ack / Nak / Term / Extend）
  rpc Settle(SettleRequest) returns (SettleResponse);

  // サーバーのバージョンと、使える機能のレベル（operations.ja.md の「アップグレード」）
  rpc GetServerInfo(GetServerInfoRequest) returns (GetServerInfoResponse);
}

message GetServerInfoRequest {}

message GetServerInfoResponse {
  string version = 1;            // 例: "26.2"
  uint32 feature_level = 2;      // finalize 済みの機能のレベル。互換モードの間は古いレベルのまま
}

message Value {
  oneof kind {
    google.protobuf.NullValue null = 1;  // 型を付けずに、どの Nullable の列にも渡せる
    bool bool_value = 2;
    int64 int64_value = 3;
    uint64 uint64_value = 4;
    double float64_value = 5;
    string decimal_value = 6;
    string string_value = 7;
    bytes bytes_value = 8;
    string uuid_value = 9;               // 小文字でハイフン付きの標準形式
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

// パラメータは型と値の組で渡す。型が列や式と合わなければエラーとする（暗黙の型変換はしない）

message QueryRequest {
  string sql = 1;
  repeated Value params = 2;
  string tenant = 3;          // 省略すると、テナント ID を指定しない読み取りになる
}

message QueryResponse {
  repeated Column columns = 1; // 最初の応答フレームにのみ含める
  repeated Row rows = 2;
}

message TransactionRequest {
  oneof action {
    BeginTx begin = 1;         // ストリームの最初に 1 回だけ送る
    SqlStep execute = 2;       // SQL 文（EMIT・ACK・CANCEL 等を含む）
    CommitTx commit = 3;
    RollbackTx rollback = 4;
  }
}

message BeginTx {
  string tenant = 1;           // 省略すると、テナント ID を指定しないトランザクションになる
}

message CommitTx {
  string idempotency_key = 1;
  google.protobuf.Duration idempotency_ttl = 2;   // 省略すると 1 時間。上限は 7 日
}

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
  repeated EmitResult emits = 1; // コミット時に確定した seq を含む EMIT の結果
  bool replayed = 2;             // idempotency_key により最初の応答を返した
}

message ExecuteTxRequest {
  string idempotency_key = 1;
  google.protobuf.Duration idempotency_ttl = 2;   // 省略すると1時間。上限は7日

  // 順次実行する SQL ステップ（条件ガード付き）
  repeated SqlStep statements = 3;

  // 構造化 EMIT（SQL更新と完全にアトミックに確定）
  repeated EmitMutation emits = 4;

  // Transactional ACK / NAK / TERM（DB更新と同時に確定。receipt が無効ならTx全体をアボート）
  repeated Settlement settlements = 5;

  // テナント ID。省略すると、テナント ID を指定しないトランザクションになる
  string tenant = 6;
}

message SqlStep {
  string sql = 1;
  repeated Value params = 2;
  // 満たさなければ Tx 全体をアボートする（楽観ロック / CAS / CANCEL の確認用途）
  Assertion assert = 3;
}

// 「行」は、DML・EMIT・CANCEL では影響した件数、SELECT では返した行数を指す
message Assertion {
  oneof condition {
    uint64 rows_eq = 1;          // ちょうど n 行
    uint64 rows_min = 2;         // n 行以上
    uint64 rows_max = 3;         // n 行以下
  }
}

message ExecuteTxResponse {
  repeated StepResult results = 1;   // statements と同じ順に1つずつ
  repeated EmitResult emits = 2;     // emits と同じ順に1つずつ
  bool replayed = 3;                 // idempotency_key により、最初の応答を返した
}

message StepResult {
  uint64 affected_rows = 1;      // DML は変更した行数、EMIT は出した件数、CANCEL は取り消した件数
  ResultSet rows = 2;            // SELECT または RETURNING の結果。なければ空
}

message ResultSet {
  repeated Column columns = 1;   // 列の名前と型
  repeated Row rows = 2;
}

message Column {
  string name = 1;
  string type = 2;               // SQL の型名（例: "INT64", "Nullable(STRING)"）
}

message Row {
  repeated Value values = 1;
}

message EmitResult {
  string event_id = 1;
  uint64 seq = 2;
}

message EmitMutation {
  enum OnConflict {
    ON_CONFLICT_REJECT = 0;      // 既定値
    ON_CONFLICT_IGNORE = 1;
  }

  string stream = 1;
  string type = 2;
  string tenant = 3;             // 例: "tenant_42"
  map<string, string> headers = 4;
  bytes payload = 5;             // 不透明バイト列（DBはパースしない）

  oneof visibility {             // 任意：見えるようになる時刻
    google.protobuf.Timestamp visible_at = 6;
    google.protobuf.Duration visible_after = 7;
  }
  string name = 8;               // visibility を指定したときだけ指定できる
  OnConflict on_conflict = 9;    // name を指定したときだけ意味を持つ
  string ordering_key = 10;      // 任意：順序キー
}

message Ack {}

message Nak {
  google.protobuf.Duration delay = 1;  // 省略すると retry_delay_min からの指数バックオフ
  string reason = 2;                   // 任意
}

message Term {
  string reason = 1;                   // 任意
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
    Extend extend = 5;           // 処理期限（ack_wait）を延長する
  }
}

message SettleRequest {
  repeated SettleAction actions = 1;
}

message SettleResponse {
  repeated SettleResult results = 1;   // actions と同じ順に1つずつ
}

message SettleResult {
  string receipt = 1;
  string error_reason = 2;             // 成功なら空。失敗時は RECEIPT_INVALID 等
}

message ConsumeRequest {
  oneof action {
    SubscribeInit init = 1;      // ストリームの最初に 1 回だけ送る
    PullCredit credit = 2;       // 追加で受け取り可能な件数（バックプレッシャー）
  }
}

message SubscribeInit {
  string consumer = 1;           // 名前空間付き、または既定の名前空間の Consumer 名
}

message PullCredit {
  uint32 count = 1;
}

message ConsumeResponse {
  DeliveredMessage message = 1;
}

message DeliveredMessage {
  string receipt = 1;            // epoch・consumer・テナント・seq を内包するフェンシングトークン
  string event_id = 2;
  uint64 seq = 3;
  google.protobuf.Timestamp emitted_at = 4;
  string type = 5;
  string tenant = 6;
  uint64 deliver_count = 7;
  map<string, string> headers = 8;
  bytes payload = 9;
  string ordering_key = 10;      // 順序キー。付けていなければ空
}
```

## テスト用サービス

`--in-memory` で起動したインスタンスでのみ有効になるテスト専用サービスを提供する（[開発とテスト](operations.ja.md#開発とテスト)）。通常起動のサーバーでは拒否する（`FAILED_PRECONDITION`）。

```protobuf
service TestService {
  // 仮想時計を指定時間だけ進める
  rpc AdvanceClock(AdvanceClockRequest) returns (AdvanceClockResponse);
}

message AdvanceClockRequest {
  google.protobuf.Duration delta = 1; // 正の期間を指定する
}

message AdvanceClockResponse {
  google.protobuf.Timestamp now = 1;  // 進めた後の仮想時刻
}
```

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

gRPC の標準のステータスコードに `google.rpc.ErrorInfo` を添えて返す（Google AIP-193 の方式）。`reason` は、利用者がプログラムで分岐に使える、変わらない文字列とする。`metadata` には、失敗した文の番号（`step_index`）、構造化 `Emit` の番号、`receipt` の番号、制約の名前などを入れる。

| gRPC コード | `reason` の例 | 内容 | 公式 SDK のやり直し |
| --- | --- | --- | --- |
| `ABORTED` | `TX_CONFLICT` | 対話型トランザクションの競合。または、実行時間の長い一括トランザクションが競合し続けた（[一括トランザクションのやり直し](transactions.ja.md#一括トランザクションのやり直し)） | 自動でやり直す |
| `UNAVAILABLE` | `LEADER_UNAVAILABLE`、`NOT_LEADER` | 実行されていないことが確実（起動中、停止中、リーダー不在、フォロワーへの到達など）。`NOT_LEADER` の場合は `metadata` にリーダーのアドレスを含める | 自動でやり直す |
| `UNKNOWN` | `COMMIT_RESULT_UNKNOWN` | コミットされたかどうか分からない | `idempotency_key` があればやり直す。なければアプリに返す |
| `DEADLINE_EXCEEDED` | — | クライアントの期限切れ。結果は分からない | 同上 |
| `CANCELLED` | `QUERY_CANCELLED` | クライアントまたは [`CANCEL QUERY`](system-views.ja.md#systemqueries-と-cancel-query) により中断された | やり直さない |
| `FAILED_PRECONDITION` | `ASSERTION_FAILED`、`RECEIPT_INVALID`、`EVENT_ALREADY_VISIBLE`、`IDEMPOTENCY_KEY_REUSED` | 前提条件を満たしていない | やり直さない |
| `ALREADY_EXISTS` | `UNIQUE_VIOLATION`、`NAMED_EVENT_EXISTS` | 一意性の違反 | やり直さない |
| `NOT_FOUND` | `TABLE_NOT_FOUND`、`COLUMN_NOT_FOUND`、`STREAM_NOT_FOUND` | オブジェクトが存在しない | やり直さない |
| `INVALID_ARGUMENT` | `SQL_SYNTAX`、`TYPE_MISMATCH`、`TENANT_MISMATCH` | 書き方の誤り | やり直さない |
| `OUT_OF_RANGE` | `NUMERIC_OVERFLOW` | 数値の演算範囲を超えた | やり直さない |
| `RESOURCE_EXHAUSTED` | `STREAM_FULL`、`TENANT_QUOTA_EXCEEDED`、`TX_TOO_LARGE`、`DISK_FULL` | 上限に達した | やり直さない |
| `PERMISSION_DENIED`、`UNAUTHENTICATED` | — | 権限がない、認証に失敗した | やり直さない |
| `INTERNAL` | — | DB の不具合 | やり直さない |

* サーバーは、実行していないことが確実な場合にだけ `UNAVAILABLE` を返す。
* 公式 SDK は、利用者が `idempotency_key` を付けていなければ自動で付ける。これにより、結果が分からない場合でも安全にやり直せる。
* HTTP/JSON の補助口では、Connect の標準の対応表に従って HTTP のステータスに変換する。
