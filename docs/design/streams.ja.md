# Stream

Table と Stream の関係および Stream と Consumer の概念は[オブジェクトと名前空間](objects.ja.md#stream-と-consumer)に、イベントの購読・配信・DLQ は[Consumer](consumers.ja.md)に、DDL の設定項目の書き方は[スキーマの変更](schema-changes.ja.md#ddl-の設定項目の書き方)にある。

## `CREATE STREAM`

```sql
CREATE STREAM [IF NOT EXISTS] <stream> [(<項目> = <値>, ...)];
ALTER STREAM <stream> SET (<項目> = <値>, ...);
```

```sql
-- すべての項目に既定値があるので、これだけで作れる
CREATE STREAM events;

-- 1 対多のイベント配信用 Stream（期間・容量保持、Seek / Replay 対応）
CREATE STREAM domain_events (
  retention           = 'LIMITS',
  max_age             = '7 days',
  max_size            = '10 GiB',
  max_size_per_tenant = '100 MiB',
  on_full             = 'REJECT'
);

-- 1 対 1 のジョブ実行用 Stream（消費後に破棄、Seek 不可）
CREATE STREAM async_jobs (
  retention = 'WORKQUEUE',
  max_size  = '2 GiB'
);
```

| 項目 | 既定値 | 内容 |
| --- | --- | --- |
| `retention` | `'LIMITS'` | `'LIMITS'` は期間と容量の範囲で保持し、`SEEK` ができる。`'WORKQUEUE'` は消費されたら破棄する |
| `max_age` | `NULL`（上限なし） | 保持する期間。イベントが見えるようになった時点から数える。過ぎたイベントは未消費であっても削除する |
| `max_size` | `NULL`（上限なし） | 1 シャードあたりの Stream の容量の上限 |
| `max_size_per_tenant` | `NULL`（上限なし） | テナントごとの容量の上限 |
| `on_full` | `'REJECT'` | 上限に達したときの挙動。`'REJECT'` はその `EMIT` を含むトランザクションをアボートする（`STREAM_FULL`。テナントごとの上限では `TENANT_QUOTA_EXCEEDED`）。`'DROP_OLDEST'` はそのシャード内の古いイベントから削除する |
| `cron` | `NULL`（出さない） | DB が合図を出す時刻を表す cron 式（[cron による合図](#cron-による合図)） |
| `cron_time_zone` | `'UTC'` | `cron` を解釈するタイムゾーン |

* 値の範囲は、[設定値の範囲](limits.ja.md#設定値の範囲)にある。
* 保持方式（`retention`）と、期間・容量の上限（`max_age`、`max_size`、`max_size_per_tenant`）は独立に働く。`'WORKQUEUE'` でも `on_full = 'DROP_OLDEST'` を選べる。
* `on_full` の既定値は `'REJECT'` とする。コミットしたイベントを既定で失わないためである（[既定値を有用かつ安全にする](../principles.ja.md#既定値を有用かつ安全にする)）。古いイベントが消えてもよい Stream では、利用者が明示的に `'DROP_OLDEST'` を選ぶ。
* 1 つのテナントが `max_size_per_tenant` に達した場合は、そのテナントの `EMIT` だけが `on_full` の対象になる。
* まだ見えていない時刻指定のイベントも容量の上限に数える。`'DROP_OLDEST'` は見えるようになった順に古いものから削除し、まだ見えていないイベントは最後まで削除しない。
* `'WORKQUEUE'` の Stream では、どの Consumer のフィルタにも一致しないイベントも保持し、一致する Consumer が作られるまで待つ。後から作った Consumer は、一致する既存のイベントを受け取る。期間と容量の上限は、このイベントにも適用する。
* `ALTER STREAM` で変更できるのは `max_age`、`max_size`、`max_size_per_tenant`、`on_full`、`cron`、`cron_time_zone` とする。`retention` は作成後に変更できない。

## イベントの構造

イベント 1 件の大きさの上限は[大きさと時間の上限](limits.ja.md#大きさと時間の上限)に、各属性に使える文字と長さは[名前の規則](limits.ja.md#名前の規則)にある。

### 識別子

* `event_id` はリーダーが生成する UUIDv7 で、インスタンス全体で一意である。
* `seq` は、同じ Stream かつ同じテナントのイベントの中、および同じ Stream のテナントなしのイベントの中で一意であり、コミット順に増える。異なるテナント（異なるシャード）の間で `seq` が一意であることや、大小がコミット順を表すことは保証しない。
* `seq` が連番であることは保証しない。
* DLQ に移したイベントや再投入したイベントでも、`event_id` と `seq` は変わらない。

### `TYPE`

* 各イベントは、出来事の種類を表す `TYPE` を持つ。
* `TYPE` は `invoice.paid` のように `.` で区切った階層で表し、Consumer のフィルタに使う（[フィルタ](consumers.ja.md#フィルタ)）。
* `_` で始まる `TYPE` は、DB が予約する。利用者が `_` で始まる `TYPE` を `EMIT` しようとした場合はエラー（`INVALID_VALUE`）とする。Consumer のフィルタには、書ける。

### ヘッダ

ヘッダは、ペイロードを解析せずに読みたいメタデータ（分散トレースの `traceparent`、相関 ID、ペイロードの形式など）を置く場所である。

```sql
EMIT INTO domain_events
  TYPE 'invoice.paid'
  HEADERS ('traceparent' = ?, 'source' = 'billing')
  PAYLOAD ?;
```

* ヘッダは、文字列のキーと文字列の値の組からなる平らなマップである。1 つのキーには 1 つの値だけを持つ。
* 値は `STRING` でなければならない。他の型の値を入れる場合は、`CAST` で明示的に変換する。
* `_` で始まるヘッダの名前は、DB が予約する。利用者が `_` で始まるヘッダを `EMIT` しようとした場合はエラー（`INVALID_VALUE`）とする。
* SQL から読む場合、ヘッダは `JSON` 型の値（文字列の値だけを持つオブジェクト）として返す。
* ヘッダの名前や数が実行時まで決まらない場合は、Protobuf の構造化 `Emit` を使う（[API](api.ja.md#設計方針)）。

### 順序キー

```sql
EMIT INTO order_events
  TYPE 'order.shipped'
  ORDERING KEY 'order:7'
  PAYLOAD ?;
```

* 順序キーは、テナントの中で順番に処理したいイベントをまとめるための値である。たとえば、同じ注文のイベントは順番に処理し、別の注文のイベントは並行して処理したい場合に使う。
* 順序キーの指定は任意である。順序キーのないイベントは、他のイベントを待たずに配信する。
* 順序キーの範囲は、Stream とテナントの組の中とする。別のテナントの同じ値は、別の順序キーとして扱う。テナントなしのイベントにも付けられる。
* 配信時の規則は[順序キーによる直列配信](consumers.ja.md#順序キーによる直列配信)にある。

## `EMIT`

```sql
EMIT INTO <stream>
  TYPE <式>
  [TENANT <式>]
  [ORDERING KEY <式>]
  [HEADERS ('<名前>' = <式>, ...)]
  PAYLOAD <式>
  [{ VISIBLE AT <式> | VISIBLE AFTER <式> } [NAMED <式> [ON CONFLICT {IGNORE | REJECT}]]]
  [FROM ... [WHERE ...] [ORDER BY ...]]
  [RETURNING <列>, ...];
```

| 句 | 必須か | 内容 |
| --- | --- | --- |
| `TYPE` | 必須 | 出来事の種類 |
| `TENANT` | 任意 | テナント ID。省略したときの値、別の値を書いたときのエラー、要る権限は、[トランザクションとテナント](tenants.ja.md#トランザクションとテナント)にある |
| `ORDERING KEY` | 任意 | 順序キー |
| `HEADERS` | 任意 | ヘッダ。名前は文字列リテラルで書き、値は `STRING` の式で書く |
| `PAYLOAD` | 必須 | イベントの本体。`BYTES` の式。`STRING` や `JSON` を渡す場合は `CAST(... AS BYTES)` で明示的に変換する |
| `VISIBLE AT` | 任意 | イベントが見えるようになる時刻（`TIMESTAMP` の式） |
| `VISIBLE AFTER` | 任意 | コミット時刻からイベントが見えるようになるまでの期間（`INTERVAL` の式） |
| `NAMED` | 任意 | イベントの名前。`VISIBLE AT` または `VISIBLE AFTER` と一緒にだけ書ける |
| `ON CONFLICT` | 任意 | 同じ名前の未可視イベントがすでにある場合の挙動。`NAMED` があるときだけ書ける。`REJECT` はエラー（`NAMED_EVENT_EXISTS`）とし、`IGNORE` はそのイベントを出さない。既定値は `REJECT` |
| `FROM` | 任意 | 指定すると、結果の行ごとに 1 件のイベントを出す |
| `RETURNING` | 任意 | 出したイベントの列を返す（下記） |

* 句の値はすべて式であり、パラメータも関数も使える。
* 必須句（`TYPE`、`PAYLOAD`）および `HEADERS` の値、`VISIBLE AT`、`VISIBLE AFTER`、`NAMED` に `NULL` が渡った場合はエラー（`INVALID_VALUE`）とする。任意句の `TENANT` と `ORDERING KEY` に `NULL` が渡った場合は、指定なしとして扱う。
* `EMIT` は、出したイベントの件数を返す（[文の結果](sql.ja.md#文の結果)）。
* `RETURNING` には、[Stream を読む](#stream-を読む)の表にある列と `receipt`（`Nullable(STRING)`）を書ける。出したイベントごとに 1 行を返す。`ON CONFLICT IGNORE` で出さなかったイベントの行は返さない。`receipt` は、`VISIBLE AT` または `VISIBLE AFTER` を指定したときに発行した文字列を返し、どちらも指定しないときは `NULL` を返す。
* `seq`、`emitted_at`、`visible_at` は、コミットのときに決まる。一括トランザクションでは、`RETURNING` はコミットのときの値を返す。対話型トランザクションでは、この 3 つの列を `RETURNING` に書けない。値はコミットの応答で返す（[対話型トランザクションの結果](transactions.ja.md#対話型トランザクションの結果)）。`event_id` と `receipt` は、対話型トランザクションの途中でも `RETURNING` に書ける。
* `FROM` で複数のイベントを出す場合の順序は `ORDER BY` で決める。`ORDER BY` がなければ順序は不定とする。

```sql
EMIT INTO domain_events
  TYPE 'invoice.overdue'
  PAYLOAD CAST(json_object('invoice_id', id, 'amount', amount) AS BYTES)
  FROM invoices
  WHERE due_date < NOW() AND status = 'UNPAID'
  ORDER BY due_date;
```

### 時刻指定のイベント

```sql
EMIT INTO payment_timers
  TYPE 'order.expire'
  PAYLOAD ?
  VISIBLE AFTER INTERVAL '30 minutes'
    NAMED 'order:123:expire'
    ON CONFLICT IGNORE
  RETURNING receipt;
```

* 保証するのは「マイクロ秒に切り捨てた指定時刻より前には見えない」ことである。指定時刻ちょうどに見えることは保証しない。
* `VISIBLE AFTER` を指定した場合、指定時刻はコミット時刻にその期間を足した時刻となる。計算した結果が `TIMESTAMP` の値域を超える場合は、エラー（`VALUE_OUT_OF_RANGE`）とする。
* `VISIBLE AT` に過去の時刻や `NOW()` を指定した場合、および `VISIBLE AFTER` に 0 以下の期間を指定した場合は、コミットと同時に見える。
* `NAMED` の名前は、Stream ごと、かつテナント ID ごとに一意とする。衝突を判定する対象は、まだ見えていないイベントだけである。
* 「見えるようになった順」は、`visible_at` の早い順であり、`visible_at` が同じ場合は `seq` の小さい順である。同じテナントのイベントは、この順で待ち行列に並ぶ。時刻指定のイベントは、`EMIT` した順ではなく、この順で並ぶ。

#### 未可視イベントの `receipt` と `EXTEND`

* `VISIBLE AT` または `VISIBLE AFTER` を指定した `EMIT`（および `visibility` を指定した構造化 `EmitMutation`）は、出したイベントごとに一意な `receipt` を発行する。中身に意味はなく、利用者は解釈しない。
* 未可視イベントの `receipt` は、そのイベントがコミットされ、まだ見えていない間だけ有効である。次のどれかが起きると、無効になる。
  * イベントが見えるようになった（コミットと同時に見えた場合を含む）。
  * `CANCEL` された。
  * イベントが削除された。
  * Stream が削除された。
* `VISIBLE AFTER` で出したまだ見えていないイベントの `receipt` は、`Settle` RPC の `EXTEND` で期限を延ばせる（[API](api.ja.md#grpc-サービス定義)）。`EXTEND` は、`visible_at` を、受け付けた時点からその `VISIBLE AFTER` の期間だけ後に延ばす。計算した結果が `TIMESTAMP` の値域を超える場合は、`VALUE_OUT_OF_RANGE` で失敗する。延長の回数に上限はない。`receipt` は変わらない。
* `VISIBLE AT` で出したイベントは期間を持たないため、その `receipt` に対する `EXTEND` は `RECEIPT_INVALID` で失敗する。無効になった `receipt` に対する `CANCEL` と `EXTEND` も、`RECEIPT_INVALID` で失敗する。
* 要る権限とテナントの規則は、[権限](security.ja.md#権限)および[トランザクションとテナント](tenants.ja.md#トランザクションとテナント)にある。

## `CANCEL`

```sql
CANCEL <receipt>;
```

```sql
CANCEL ?;
```

* `CANCEL` は、`receipt` を指定して、まだ見えていないイベントを取り消す。構造化フィールド（`Settlement`）およびトランザクションの外の `Settle` RPC でも同じ操作を行える（[API](api.ja.md#設計方針)）。
* `<receipt>` は `STRING` の式で書く。`<receipt>` に `NULL` が渡った場合はエラー（`INVALID_VALUE`）とする。
* トランザクションの中の `CANCEL` は、コミットしたときにだけ効く。トランザクションがアボートした場合、イベントは取り消されない。
* コミットのときに、その `receipt` がまだ見えていないイベントの有効な `receipt` であることを確かめる（[未可視イベントの `receipt` と `EXTEND`](#未可視イベントの-receipt-と-extend)）。無効な場合（コミットまでに見えるようになった場合や、Consumer の配信の `receipt` を渡した場合を含む）は、トランザクション全体をアボートする（`RECEIPT_INVALID`）。
* 1 つのトランザクションに同じ `receipt` を 2 回書いた場合は、エラー（`INVALID_REQUEST`）とする（[`ACK` / `NAK` / `TERM`](consumers.ja.md#ack--nak--term)）。
* 要る権限とテナントの規則は、[権限](security.ja.md#権限)および[トランザクションとテナント](tenants.ja.md#トランザクションとテナント)にある。

## cron による合図

Stream に `cron` を設定すると、cron 式が表す時刻ごとに、DB がその Stream へイベントを 1 件出す。このイベントを、合図と呼ぶ。定期的な処理は、合図を受け取る Consumer として書く。

```sql
CREATE STREAM nightly (cron = '0 3 * * *', cron_time_zone = 'Asia/Tokyo');
CREATE CONSUMER cleanup_worker ON nightly;
CREATE CONSUMER report_worker  ON nightly;
```

* DB がするのは、合図を出すことまでである。処理は、合図を受け取ったワーカーが行う（[データベース内での業務ロジックの実行](../non-goals.ja.md#データベース内での業務ロジックの実行)）。
* 合図は、普通のイベントである。保持、配信、再配信、DLQ、`SEEK` は、他のイベントと同じに働く。
* `cron` と `cron_time_zone` は、独立した設定である。保持の方式とも独立に働く。
* `cron` を設定した Stream にも、利用者は `EMIT` できる。

### 合図の中身

| 属性 | 値 |
| --- | --- |
| `type` | `_tick` |
| `tenant` | `NULL` |
| `ordering_key` | `_tick` |
| `headers` | `_scheduled_at` に、予定の時刻を持つ。形は、引数のない `TIMESTAMP` を文字列にした形である（[文字列との変換](types.ja.md#文字列との変換)） |
| `payload` | 空 |
| `emitted_at`、`visible_at` | 合図を出した時刻 |

* `_scheduled_at` を持つイベントは、合図だけである。
* 順序キーが同じなので、1 つの Consumer で、合図が同時に 2 件処理されることはない（[順序キーによる直列配信](consumers.ja.md#順序キーによる直列配信)）。
* テナントごとの処理が要る場合は、合図を受け取ったワーカーが `CROSS TENANT` の `Query` で対象テナントを取得し、テナントごとのトランザクションで `EMIT` する（[`EMIT`](#emit)）。

### 出す規則

* `cron` による合図はテナントなしイベントであり、Shard 0 が `stream_state` と合図の発行を担う（[シャードとテナント配置](high-availability.ja.md#シャードとテナント配置)）。
* DB は、Stream ごとに、最後に数えた予定の時刻を持つ。
* それより後の予定の時刻を過ぎたら、合図を 1 件出し、最後に数えた予定の時刻を進める。この 2 つは、同時に確定する。
* 保証するのは、「予定の時刻より前には出さない」ことと、「1 つの予定の時刻につき、合図は多くても 1 件である」ことである。予定の時刻ちょうどに出すことは、保証しない。
* 過ぎた予定の時刻が複数ある場合は、最新の 1 回だけを出す。残りは、出さなかった回として数える。サーバーが止まっていた場合も、仮想時計（[開発とテスト](operations.ja.md#開発とテスト)）を進めた場合も、同じである。
* 合図を書けない間は、出さずに待つ。書けないのは、Stream が満杯で `on_full = 'REJECT'` の場合と、ディスクの空きが足りない場合（[ディスクの空きと書き込みの失敗](operations.ja.md#ディスクの空きと書き込みの失敗)）である。書けるようになったら、上の規則で出す。
* `'DROP_OLDEST'` の Stream では、`EMIT` と同じく、古いイベントを削除して出す。
* 前の合図が未処理であっても、出す。
* `cron` または `cron_time_zone` を設定または変更した場合は、そのコミット時刻より後の、最初の予定の時刻から出す。
* リーダーが替わっても、同じ予定の時刻の合図が 2 件出ることはない。
* 予定の時刻を過ぎたかどうかは、リーダーの時刻で決める（[トランザクションの時刻](transactions.ja.md#トランザクションの時刻)）。OS の時計が誤って進んだ場合は、合図が早く出る。時計が戻っても、リーダーの時刻は戻らない。そのため、同じ予定の時刻の合図が 2 件出ることはなく、時計がリーダーの時刻に追いつくまで、次の合図は出ない。
* バックアップから復元した DB でも、同じ規則で出す。
* 次回の予定の時刻、待っている理由、出さなかった回数は、[`system.streams`](system-views.ja.md#systemstreams) で見られる。

### cron 式

| 欄 | 範囲 |
| --- | --- |
| 分 | 0〜59 |
| 時 | 0〜23 |
| 日 | 1〜31 |
| 月 | 1〜12 |
| 曜日 | 0〜6（0 が日曜） |

* 5 つの欄を、この順に、空白で区切って書く。
* 欄には、`*`、数、範囲（`a-b`）、リスト（`a,b`）、間隔（`*/n`、`a-b/n`）を書ける。
* 日と曜日の両方を絞った式は、書けない。片方を `*` にする。同じ式が、実装によって違う日を表すためである。
* 秒と年の欄、月と曜日の名前、`@daily` などの別名、`?`、`L`、`W`、`#`、曜日の `7` は、持たない。
* 予定の時刻が 1 つもない式（2 月 30 日など）は、書けない。
* `cron_time_zone` は、IANA Time Zone Database の名前で書く。規則は、バイナリに含めたものを使う（[組み込みのデータ](operations.ja.md#組み込みのデータ)）。
* 書けない式と、知らないタイムゾーンの名前は、エラー（`INVALID_VALUE`）とする。

### 夏時間

* 予定の時刻は、`cron_time_zone` の現地の時刻で決める。
* 現地の時刻が存在しない場合は、時計が進んだ直後の瞬間を、予定の時刻とする。
* 現地の時刻が 2 回ある場合は、1 回目だけを、予定の時刻とする。
* 同じ瞬間に重なった予定の時刻は、1 つとして数える。
* そのため、毎日 1 回の式は、どの日もちょうど 1 回になる。1 時間以下の間隔の式は、時計が戻る日に 1 時間あく。そうした式は、UTC で書く。

### 使うときの注意

* 同じ時刻に動かす処理は、1 つの Stream に Consumer を並べる。同じ Stream の Consumer は、時刻を共有する。
* 後から作った Consumer は、`'LIMITS'` では次の合図から受け取る。`'WORKQUEUE'` では、残っている合図をすべて受け取る（[`CREATE CONSUMER`](consumers.ja.md#create-consumer)）。
* 止めるには、Consumer を一時停止する（[一時停止](consumers.ja.md#一時停止)）。やり直すには、[`SEEK`](consumers.ja.md#seek) または [`REDRIVE`](consumers.ja.md#再投入)を使う。
* すぐに動かすには、利用者が `EMIT` する。`TYPE` は、`_` で始まらない名前にする。順序キーに `_tick` を書けば、合図と同時には処理されない。
* ワーカーが止まっていた間の合図は残り、再開の後に 1 件ずつ届く。残す量は `max_age` で決める。`max_age` は処理中の合図も削除するので、処理の時間より長くする。
* `cron` を既存の Stream に設定すると、フィルタが `'#'` の Consumer にも合図が届く。

## Stream を読む

```sql
SELECT e.seq, e.type, CAST(e.payload AS JSON) AS body,
       (SELECT i.status FROM billing.invoices AS i
        WHERE i.id = CAST(json_value(CAST(e.payload AS JSON), '$.invoice_id') AS INT64)) AS status
FROM billing.domain_events AS e
WHERE e.emitted_at > NOW() - INTERVAL '1 hour'
  AND EXISTS (SELECT 1 FROM billing.invoices AS i
              WHERE i.id = CAST(json_value(CAST(e.payload AS JSON), '$.invoice_id') AS INT64))
ORDER BY e.seq;
```

| 読みたいもの | 書き方 |
| --- | --- |
| Stream の、見えているイベント | `FROM <stream>` |
| Consumer の DLQ | `FROM dead_letters(<consumer>)` |
| まだ見えていない、時刻指定のイベント | `FROM scheduled_events(<stream>)` |

| 列 | 型 | 内容 |
| --- | --- | --- |
| `event_id` | `UUID` | イベントの ID（[識別子](#識別子)） |
| `seq` | `UINT64` | Stream の中の番号（[識別子](#識別子)） |
| `emitted_at` | `TIMESTAMP` | `EMIT` したトランザクションのコミット時刻（[トランザクションの時刻](transactions.ja.md#トランザクションの時刻)）。合図では、合図を出した時刻（[合図の中身](#合図の中身)） |
| `visible_at` | `TIMESTAMP` | 見えるようになる時刻。`VISIBLE AT` の時刻（`VISIBLE AFTER` ではコミット時刻にその期間を足した時刻）とコミット時刻の、遅いほう。どちらもなければコミット時刻 |
| `type` | `STRING` | [`TYPE`](#type) |
| `tenant` | `Nullable(STRING)` | テナントなしのイベントなら `NULL` |
| `ordering_key` | `Nullable(STRING)` | 順序キー。付けていなければ `NULL` |
| `name` | `Nullable(STRING)` | `NAMED` で付けた名前 |
| `headers` | `JSON` | [ヘッダ](#ヘッダ) |
| `payload` | `BYTES` | 文字列や JSON として扱うときは、`CAST` で明示的に変換する |

* `SELECT` は読むだけで、配信や ACK の状態には影響しない。
* トランザクションの中の `FROM <stream>`、`dead_letters()`、`scheduled_events()` は、スナップショットの時点の状態を読む。スナップショットの後に見えるようになったイベントは、`FROM <stream>` には現れない。
* Stream と Consumer への操作（`EMIT`、`CANCEL`、決着、`REDRIVE`、`DELETE FROM dead_letters()`、`SEEK`、`TRUNCATE STREAM`、`PURGE TENANT`）の結果は、コミットのときに効く。同じトランザクションの中の読み取りには現れない。イベントの `seq`、`emitted_at`、`visible_at` が、コミットのときに決まるためである。
* ただし、`NAMED` の衝突の判定と `CANCEL` の対象には、同じトランザクションで `EMIT` したイベントを含める。
* `dead_letters()` は上の列に加えて DLQ 固有の列を返す（[DLQ のイベントの列](consumers.ja.md#dlq-のイベントの列)）。
* テナント ID を指定したトランザクションでは、そのテナントのイベントだけが見える。指定していない場合は、すべてのイベントが対象になる。要る権限は、[テナント ID を指定していないトランザクションの文](tenants.ja.md#テナント-id-を指定していないトランザクションの文)にある。
* 並び順は、[行の順序](sql.ja.md#行の順序)に従う。順番に読むときは `ORDER BY seq` を書く。[ページング](api.ja.md#ページング)で補う一意なキーは、`FROM <stream>` では `seq`、`scheduled_events()` では `event_id` である。キーの順に読める `ORDER BY` は、`FROM <stream>` では `seq` だけのもの、`scheduled_events()` では `visible_at` だけのものである。
* `seq`、`emitted_at`、`tenant` の範囲を条件に書くと、読む範囲が、その範囲に狭まる。それ以外の条件だけでは、Stream の全体が読む範囲になる。読む範囲は、競合の判定にも使う（[競合の条件](transactions.ja.md#競合の条件)）。
* `'WORKQUEUE'` の Stream では、まだ消費されていないイベントだけが見える。

## Stream のデータを消す

`TRUNCATE STREAM` と `PURGE TENANT` は、[`TRUNCATE` と `PURGE`](tenants.ja.md#truncate-と-purge)にある。Stream 自体の削除は、[削除](schema-changes.ja.md#削除)にある。
