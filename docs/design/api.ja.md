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

サービスの定義は [`proto/osmia/v1/database_service.proto`](../../proto/osmia/v1/database_service.proto) にある。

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

サービスの定義は [`proto/osmia/v1/test_service.proto`](../../proto/osmia/v1/test_service.proto) にある。

* `delta` が 0 以下の場合、ない場合、`google.protobuf.Duration` として正しくない場合、仮想時計を timestamp の範囲の外まで進める場合は、エラー（`INVALID_VALUE`）とする。

## 型の Protobuf 表現

SQL の型と `Value` のフィールドの対応は [`defs/sqltypes.txtpb`](../../defs/sqltypes.txtpb) にある。各型の意味と制約は[型](types.ja.md)にある。

* `UUID` の標準形式は、[`UUID`](types.ja.md#uuid) にある。
* `StructValue` は、フィールドの名前を持たない。フィールドの名前と型は、結果の `Column.type` の型の名前で送る。例：`Struct(id INT64, name Nullable(STRING))`。型の名前は、SQL で型を書く形と同じである。値ごとに名前を送らないのは、型に一度書けば足りるためである。
* `StructValue` の値の数が、フィールドの数と違う場合は、エラー（`TYPE_MISMATCH`）とする。
* サーバーが返す `MapValue` の要素は、キーの昇順に並ぶ（[`Map`](types.ja.md#map)）。サーバーは、どの順に並んだ `MapValue` も受け付ける。

HTTP/JSON の補助口では、Protobuf の標準の JSON 変換規則に従う。この規則では、`INT64` と `UINT64` の値は JSON の文字列（例：`"42"`）になる。JavaScript の数値では 2⁵³ を超える整数を正確に表せないためである。

## エラー

gRPC の標準のステータスコードに `google.rpc.ErrorInfo` を添えて返す（Google AIP-193 の方式）。

* サーバーが返すエラーは、[`defs/reasons.txtpb`](../../defs/reasons.txtpb) にある `reason`（`reasons`）または `reason` を持たない gRPC コード（`without_reason`）のどれかである。`reason` を持たないエラーには、`google.rpc.ErrorInfo` を添えない。
* 1 つの `reason` は、常に同じ gRPC コードで返す。対応と公式 SDK のやり直しの分類は [`defs/reasons.txtpb`](../../defs/reasons.txtpb) だけに書く。他の仕様書は、エラーを `reason` で示す。
* `reason` は、呼び出し側の対処が変わる単位で分ける。プログラムを直すしかない誤り（書き方、型、定義）は少数の `reason` にまとめ、細目は `message` と `metadata` で伝える。
* `reason` と `metadata` の項目は、利用者がプログラムで分岐に使える。追加はするが、意味の変更、削除、分割はしない（[互換性](operations.ja.md#互換性)）。`message` は人が読むための文であり、変わることがある。
* `message` の規則と、エラーの大きさの上限は、[エラーの規則](errors-and-logs.ja.md#エラーの規則)にある。
* 各仕様書が「できない」「使えない」「書けない」と定めたことを、文やリクエストに書いた場合は、`INVALID_REQUEST` を返す。別の `reason` を返す場合は、その場所に書く。
* 各仕様書が「持たない」と定めた構文、型、関数を文に書いた場合は、`SQL_SYNTAX` を返す。文法にないためである。仕様書にない型の名前と、関数の名前を書いた場合も、同じである。別の `reason` を返す場合は、その場所に書く。


* `CANCELLED` の結果が分からない場合があるのは、Journal がエントリを受け取った後は、リクエストを止めてもエントリの確定は止まらないためである（[責務と、その境界](architecture.ja.md#責務とその境界)）。

各エラーの詳しい規則は、次の節にある。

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

一覧にない gRPC コードと `reason` の組を、公式 SDK がやり直すかどうかは、[自動やり直しと冪等性](sdk.ja.md#自動やり直しと冪等性)にある。

`metadata` の項目の一覧は [`defs/reasons.txtpb`](../../defs/reasons.txtpb)（`metadata_fields`）にある。値はすべて文字列で、番号は 10 進数で書く。当てはまらない項目は付けない。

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
