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
| `max_size` | `NULL`（上限なし） | Stream 全体の容量の上限 |
| `max_size_per_tenant` | `NULL`（上限なし） | テナントごとの容量の上限 |
| `on_full` | `'REJECT'` | 上限に達したときの挙動。`'REJECT'` はその `EMIT` を含むトランザクションをアボートする（`STREAM_FULL`。テナントごとの上限では `TENANT_QUOTA_EXCEEDED`）。`'DROP_OLDEST'` は古いイベントから削除する |

* 値の範囲は、[設定値の範囲](limits.ja.md#設定値の範囲)にある。
* 保持方式（`retention`）と、期間・容量の上限（`max_age`、`max_size`、`max_size_per_tenant`）は独立に働く。`'WORKQUEUE'` でも `on_full = 'DROP_OLDEST'` を選べる。
* `on_full` の既定値は `'REJECT'` とする。コミットしたイベントを既定で失わないためである（[既定値を有用かつ安全にする](../principles.ja.md#既定値を有用かつ安全にする)）。古いイベントが消えてもよい Stream では、利用者が明示的に `'DROP_OLDEST'` を選ぶ。
* 1 つのテナントが `max_size_per_tenant` に達した場合は、そのテナントの `EMIT` だけが `on_full` の対象になる。
* まだ見えていない時刻指定のイベントも容量の上限に数える。`'DROP_OLDEST'` は見えるようになった順に古いものから削除し、まだ見えていないイベントは最後まで削除しない。
* `'WORKQUEUE'` の Stream では、どの Consumer のフィルタにも一致しないイベントも保持し、一致する Consumer が作られるまで待つ。後から作った Consumer は、一致する既存のイベントを受け取る。期間と容量の上限は、このイベントにも適用する。
* `ALTER STREAM` で変更できるのは `max_age`、`max_size`、`max_size_per_tenant`、`on_full` とする。`retention` は作成後に変更できない。

## イベントの構造

イベント 1 件の大きさの上限は[大きさと時間の上限](limits.ja.md#大きさと時間の上限)に、各属性に使える文字と長さは[名前の規則](limits.ja.md#名前の規則)にある。

### 識別子

* `event_id` はリーダーが生成する UUIDv7 で、インスタンス全体で一意である。
* `seq` は Stream の中で一意である。同じテナントのイベントの中では、コミット順に増える。テナントなしのイベントの中でも、コミット順に増える。
* `seq` が連番であることは保証しない。異なるテナントのイベントの間で、`seq` の大小がコミット順を表すことも保証しない。
* DLQ に移したイベントや再投入したイベントでも、`event_id` と `seq` は変わらない。

### `TYPE`

* 各イベントは、出来事の種類を表す `TYPE` を持つ。
* `TYPE` は `invoice.paid` のように `.` で区切った階層で表し、Consumer のフィルタに使う（[フィルタ](consumers.ja.md#フィルタ)）。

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
  [VISIBLE AT <式> [NAMED <式> [ON CONFLICT {IGNORE | REJECT}]]]
  [FROM ... [WHERE ...] [ORDER BY ...]]
  [RETURNING <列>, ...];
```

| 句 | 必須か | 内容 |
| --- | --- | --- |
| `TYPE` | 必須 | 出来事の種類 |
| `TENANT` | 任意 | テナント ID。テナント ID を指定したトランザクションでは、省略するとその値が使われ、別の値を書くとエラー（`TENANT_MISMATCH`）とする。指定していないトランザクションで省略すると、イベントはテナントなしになる |
| `ORDERING KEY` | 任意 | 順序キー |
| `HEADERS` | 任意 | ヘッダ。名前は文字列リテラルで書き、値は `STRING` の式で書く |
| `PAYLOAD` | 必須 | イベントの本体。`BYTES` の式。`STRING` や `JSON` を渡す場合は `CAST(... AS BYTES)` で明示的に変換する |
| `VISIBLE AT` | 任意 | イベントが見えるようになる時刻 |
| `NAMED` | 任意 | イベントの名前。`VISIBLE AT` と一緒にだけ書ける |
| `ON CONFLICT` | 任意 | 同じ名前の未可視イベントがすでにある場合の挙動。`NAMED` があるときだけ書ける。`REJECT` はエラー（`NAMED_EVENT_EXISTS`）とし、`IGNORE` はそのイベントを出さない。既定値は `REJECT` |
| `FROM` | 任意 | 指定すると、結果の行ごとに 1 件のイベントを出す |
| `RETURNING` | 任意 | 出したイベントの列を返す（下記） |

* 句の値はすべて式であり、パラメータも関数も使える。
* 必須句（`TYPE`、`PAYLOAD`）および `HEADERS` の値、`VISIBLE AT`、`NAMED` に `NULL` が渡った場合はエラー（`INVALID_VALUE`）とする。任意句の `TENANT` と `ORDERING KEY` に `NULL` が渡った場合は、指定なしとして扱う。
* `EMIT` は、出したイベントの件数を返す（[文の結果](sql.ja.md#文の結果)）。
* `RETURNING` には、[Stream を読む](#stream-を読む)の表にある列を書ける。出したイベントごとに 1 行を返す。`ON CONFLICT IGNORE` で出さなかったイベントの行は返さない。
* `seq`、`emitted_at`、`visible_at` は、コミットのときに決まる。一括トランザクションでは、`RETURNING` はコミットのときの値を返す。対話型トランザクションでは、この 3 つの列を `RETURNING` に書けない。値はコミットの応答で返す（[対話型トランザクションの結果](transactions.ja.md#対話型トランザクションの結果)）。
* `FROM` で複数のイベントを出す場合の順序は `ORDER BY` で決める。`ORDER BY` がなければ順序は不定とする。

```sql
EMIT INTO domain_events
  TYPE 'invoice.overdue'
  TENANT tenant_id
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
  VISIBLE AT NOW() + INTERVAL '30 minutes'
    NAMED 'order:123:expire'
    ON CONFLICT IGNORE;
```

* 保証するのは「マイクロ秒に切り捨てた指定時刻より前には見えない」ことである。指定時刻ちょうどに見えることは保証しない。
* `VISIBLE AT` に過去の時刻や `NOW()` を指定した場合は、コミットと同時に見える。
* `NAMED` の名前は、Stream ごと、かつテナント ID ごとに一意とする。衝突を判定する対象は、まだ見えていないイベントだけである。
* 「見えるようになった順」は、`visible_at` の早い順であり、`visible_at` が同じ場合は `seq` の小さい順である。同じテナントのイベントは、この順で待ち行列に並ぶ。時刻指定のイベントは、`EMIT` した順ではなく、この順で並ぶ。

## `CANCEL`

```sql
CANCEL FROM <stream> [FOR TENANT <式>] NAMED <式>;
```

```sql
CANCEL FROM payment_timers NAMED 'order:123:expire';
CANCEL FROM payment_timers FOR TENANT 'tenant_42' NAMED 'order:123:expire';
```

* `CANCEL` は、名前を指定して、まだ見えていないイベントを取り消す DML である。
* 取り消せるのは、`VISIBLE AT` と `NAMED` を指定して `EMIT` し、まだ見えていないイベントだけである。
* `FOR TENANT` の値が `NULL` の場合は、エラー（`INVALID_VALUE`）とする。句を省略した場合と同じには扱わない。
* テナント ID を指定したトランザクションでは、`FOR TENANT` 句を省略するとトランザクションの値が使われ、別の値を書くとエラー（`TENANT_MISMATCH`）とする。テナント ID を指定していないトランザクションで `FOR TENANT` 句を指定するには、`CROSS TENANT` の権限が必要である（[トランザクションとテナント](tenants.ja.md#トランザクションとテナント)）。
* 取り消した件数を返す（[文の結果](sql.ja.md#文の結果)）。件数を条件にアボートしたい場合は [`assert`](sql.ja.md#assert) を使う。
* 取り消せるのは、イベントの `visible_at` が、`CANCEL` したトランザクションのコミット時刻より後の場合である。`visible_at` がコミット時刻以前の場合は、イベントはすでに見えており、取り消せない。
* 時刻の変更は、同じトランザクションで `CANCEL` と `EMIT` を行うことで表す。
* `CANCEL` したイベントが、コミットまでに見えるようになった場合は、競合として扱う（[競合の条件](transactions.ja.md#競合の条件)）。一括トランザクションは、サーバーがやり直す。対話型トランザクションは、`TX_CONFLICT` を返す。やり直すと、`CANCEL` は 0 件を返す。

## Stream を読む

```sql
SELECT e.seq, e.type, CAST(e.payload AS JSON) AS body, i.status
FROM billing.domain_events AS e
JOIN billing.invoices AS i
  ON i.id = CAST(json_value(CAST(e.payload AS JSON), '$.invoice_id') AS INT64)
WHERE e.emitted_at > NOW() - INTERVAL '1 hour'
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
| `emitted_at` | `TIMESTAMP` | `EMIT` したトランザクションのコミット時刻（[トランザクションの時刻](transactions.ja.md#トランザクションの時刻)） |
| `visible_at` | `TIMESTAMP` | 見えるようになる時刻。`VISIBLE AT` の時刻とコミット時刻の、遅いほう。`VISIBLE AT` がなければコミット時刻 |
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
* テナント ID を指定したトランザクションでは、そのテナントのイベントだけが見える。指定していない場合は、すべてのイベントが見える（`CROSS TENANT SELECT` の権限が必要。[トランザクションとテナント](tenants.ja.md#トランザクションとテナント)）。
* 並び順は保証しない。順番に読むときは `ORDER BY seq` を書く。
* `seq`、`emitted_at`、`tenant` の範囲を条件に書くと、読む範囲が、その範囲に狭まる。それ以外の条件だけでは、Stream の全体が読む範囲になる。読む範囲は、競合の判定にも使う（[競合の条件](transactions.ja.md#競合の条件)）。
* `'WORKQUEUE'` の Stream では、まだ消費されていないイベントだけが見える。

## Stream のデータを消す

`TRUNCATE STREAM` と `PURGE TENANT` は、[`TRUNCATE` と `PURGE`](tenants.ja.md#truncate-と-purge)にある。Stream 自体の削除は、[削除](schema-changes.ja.md#削除)にある。
