# Stream と Consumer

Stream と Table の関係、`TYPE` とフィルタの記法は[データモデル](data-model.ja.md#table-と-stream)にある。ここでは、Stream と Consumer の作り方と、イベントを出してから決着するまでを扱う。DDL の設定項目の書き方は[スキーマの変更](schema-changes.ja.md#ddl-の設定項目の書き方)にある。

## `CREATE STREAM`

```sql
-- すべての項目に既定値があるので、これだけで作れる
CREATE STREAM events;

-- 1対多のイベント配信用 Stream（期間・容量保持、Seek/Replay対応）
CREATE STREAM domain_events (
  retention              = 'LIMITS',
  max_age                = '7 days',
  max_size               = '10 GiB',
  max_size_per_tenant = '100 MiB',
  on_full                = 'REJECT'
);

-- 1対1のジョブ実行用 Stream（消費後に破棄、Seek不可）
CREATE STREAM async_jobs (
  retention = 'WORKQUEUE',
  max_size  = '2 GiB'
);
```

| 項目 | 既定値 | 内容 |
| --- | --- | --- |
| `retention` | `'LIMITS'` | `'LIMITS'` は期間と容量の範囲で保持し、Seek や Replay ができる。`'WORKQUEUE'` は、消費されたら破棄する |
| `max_age` | 上限なし | 保持する期間。イベントが見えるようになった時点から数える。過ぎたイベントは、未消費であっても削除する |
| `max_size` | 上限なし | Stream 全体の容量の上限 |
| `max_size_per_tenant` | 上限なし | テナントごとの容量の上限 |
| `on_full` | `'REJECT'` | 上限に達したときの挙動。`'REJECT'` はその `EMIT` を含むトランザクションをアボートする。`'DROP_OLDEST'` は古いイベントから削除する |

* 保持の考え方は NATS JetStream に合わせる。保持方式が何であっても、期間と容量の上限は適用される。`'WORKQUEUE'` でも `'DROP_OLDEST'` を選べる。
* `on_full` の既定値は、NATS と異なり `'REJECT'` とする。コミットしたイベントの永続化を保証するためである。古いイベントが消えてもよい Stream では、利用者が明示的に `'DROP_OLDEST'` を選ぶ。
* 1つのテナントが `max_size_per_tenant` に達した場合は、そのテナントの `EMIT` だけが `on_full` の対象になる。
* まだ見えていないイベントも、容量の上限に数える。`'DROP_OLDEST'` は、見えるようになった順に古いものから削除し、まだ見えていないイベントは最後まで削除しない。
* `WORKQUEUE` の Stream では、どの Consumer のフィルタにも一致しないイベントも保持し、一致する Consumer ができるまで待たせる。後から作った Consumer は、一致する既存のイベントをすべて受け取る。期間と容量の上限は、このイベントにも適用する。
* `ALTER STREAM` で変更できるのは、`max_age`、`max_size`、`max_size_per_tenant`、`on_full` とする。`retention` は作成後に変更できない。

## `CREATE CONSUMER`

```sql
CREATE CONSUMER email_worker ON async_jobs (
  filter                  = 'email.send.*',
  max_inflight_per_tenant = 4,
  ack_wait                = '30 seconds',
  max_deliver             = 5,
  dead_letter_max_age     = '30 days',
  dead_letter_max_size    = '1 GiB'
);
```

| 項目 | 既定値 | 内容 |
| --- | --- | --- |
| `filter` | `'#'`（すべての `TYPE`） | 受け取る `TYPE` のパターン |
| `start_at` | `'LATEST'` | どこから受け取り始めるか。`'EARLIEST'` は保持されている最初から、`'LATEST'` は作成後のイベントから、時刻を書けばその時刻以降から。`LIMITS` の Stream でだけ意味を持つ |
| `max_inflight_per_tenant` | `16` | 1つのテナントについて、同時に処理中にできるイベントの数。上限を設けたくない場合は `'UNLIMITED'` を指定する |
| `ack_wait` | `'30 seconds'` | 配信してから ACK を待つ時間。過ぎたら再配信する。公式 SDK は `ack_wait` の 1/3 ごとに `EXTEND` を送るので、過ぎるのはワーカーが死んだ場合だけである |
| `max_deliver` | `20` | 配信の最大回数。超えたら DLQ へ移す |
| `retry_delay_min` | `'1 second'` | 遅延を指定しない `NAK` の後、最初に再配信するまでの待ち時間 |
| `retry_delay_max` | `'5 minutes'` | 遅延を指定しない `NAK` の後の待ち時間の上限 |
| `dead_letter_max_age` | `'14 days'` | DLQ に移したイベントを保持する期間 |
| `dead_letter_max_size` | `'1 GiB'` | DLQ に保持する容量の上限。超えたら古いイベントから削除する |

* テナントの間では、ラウンドロビンで公平に配る。将来、重み付き公平化（DRR）を導入するときは、既定値 `'ROUND_ROBIN'` の設定項目として追加する。
* 1つの Consumer には、何本の `Consume` ストリームでもつなげる。つないだワーカーたちは、1つの Consumer として配信を分け合う。配信は、各ワーカーが出したクレジットに応じて振り分ける。
* 一時的な Consumer は持たない。その場で中身を見るときは、`SELECT ... FROM <stream>` で読む（[Stream を読む](#stream-を読む)）。
* `NAK` されて再配信を待っているイベントも、処理中のイベントとして `max_inflight_per_tenant` に数える。
* `max_inflight_per_tenant = 1` を指定すると、同じテナントのイベントは同時に処理されない。イベントは、見えるようになった順に処理される。`NAK` されたイベントが `ACK` されるか DLQ に移るまで、そのテナントの後続のイベントは配信しない。テナントの中の一部のイベントだけを順番に処理したい場合は、[順序キー](#順序キー)を使う。
* 共有データのイベントには、`max_inflight_per_tenant` を適用しない。
* 遅延を指定しない `NAK` の後は、`retry_delay_min` から倍々に待ち時間を延ばし、`retry_delay_max` で頭打ちにする。待ち時間にはゆらぎを加える。`NAK(delay)` は、指定した時間だけ待つ。`ack_wait` を過ぎた場合は、すぐに再配信する。
* 既定値の根拠は次のとおりとする。
  * `max_inflight_per_tenant`：1つのテナントの大量または低速なイベントがワーカーの全クレジットを占有して他のテナントの配信を止めるのを防ぎつつ、単一テナントでも十分な並列度を保てる値にする。
  * `ack_wait`：誤った再配信は DB の外の副作用を二重に起こすので、数十秒の通信の途切れには耐え、ワーカーが死んだ場合は1分以内に回復できる値にする。
  * `retry_delay_min` / `retry_delay_max`：瞬間的な失敗からはすぐに回復させ、依存先が回復してから処理が再開するまでの遅れは、障害の長さに比べて小さく抑える。
  * `max_deliver`：既定の待ち時間では、20回の配信で約1時間やり直し続ける（1 + 2 + … + 256 秒の約8.5分に、5分 × 10回を足す）。呼び出しを受けた当番が対応を始めて（15〜30分程度）、短い障害を直すまで、イベントを DLQ に移さずに済む。回復の見込みのない失敗は、ワーカーが `TERM` で明示的に DLQ に送る。
  * `dead_letter_max_age`：長期休暇（年末年始やゴールデンウィークは最長で9〜10日）をまたいでも、調べる前に消えないようにする。
  * `dead_letter_max_size`：障害で大量のイベントが DLQ に移ってもディスクを圧迫せず、本来の配信を止めないための上限とする。
  * `start_at`：既存の Stream に後から Consumer を作ったときに、過去のイベントが新しいサービスに一気に押し寄せないようにする。
* `WORKQUEUE` の Stream では、フィルタが重なる Consumer を作れない。重なりの判定にはワイルドカードも含める。
* `ALTER CONSUMER` で変更できるのは、`ack_wait`、`max_deliver`、`retry_delay_min`、`retry_delay_max`、`max_inflight_per_tenant`、`dead_letter_max_age`、`dead_letter_max_size` とする。`filter` を変更したい場合は、Consumer を作り直す。`start_at` は作成時にだけ意味を持つ。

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
| `TYPE` | 必須 | 出来事の種類。Consumer がフィルタに使う |
| `TENANT` | 任意 | テナント ID。テナント ID を指定したトランザクションでは、省略するとその値が使われる。書いた場合は、トランザクションの値と一致しなければエラーとする。値を指定していないトランザクションで省略すると、イベントは共有データに属する |
| `ORDERING KEY` | 任意 | 順序キー。同じ順序キーのイベントは、一件ずつ順番に処理される（[順序キー](#順序キー)） |
| `HEADERS` | 任意 | ヘッダ。名前は文字列リテラルで書き、値は `STRING` の式で書く |
| `PAYLOAD` | 必須 | イベントの本体。`BYTES` の式。`STRING` や `JSON` を渡す場合は `CAST(... AS BYTES)` で明示的に変換する |
| `VISIBLE AT` | 任意 | イベントが見えるようになる時刻 |
| `NAMED` | 任意 | イベントの名前。`VISIBLE AT` の中にだけ書ける |
| `ON CONFLICT` | 任意 | 同じ名前のイベントがすでにある場合の挙動。`NAMED` があるときだけ書ける。既定値は `REJECT` |
| `FROM` | 任意 | 指定すると、行ごとに1件のイベントを出す |
| `RETURNING` | 任意 | `event_id` や `seq` など、DB が付けた値を返す |

* 句の値はすべて式なので、パラメータも関数も使える。
* `EMIT` は、実際に出したイベントの件数を返す。`ON CONFLICT IGNORE` で捨てたものは数えない。
* `FROM` で複数のイベントを出す場合の順序は、`ORDER BY` で決める。`ORDER BY` がなければ順序は不定とする。

`FROM` を使うと、テーブルの行ごとにイベントを出せる。

```sql
EMIT INTO domain_events
  TYPE 'invoice.overdue'
  TENANT tenant_id
  PAYLOAD CAST(json_object('invoice_id', id, 'amount', amount) AS BYTES)
  FROM invoices
  WHERE due_date < NOW() AND status = 'UNPAID'
  ORDER BY due_date;
```

## 順序キー

```sql
EMIT INTO order_events
  TYPE 'order.shipped'
  ORDERING KEY 'order:7'
  PAYLOAD ?;
```

順序キーは、テナントの中で、順番に処理したいイベントをまとめるための値である。たとえば、同じ注文のイベントは順番に処理し、別の注文のイベントは並行して処理したい場合に使う。Google Pub/Sub の ordering key、Amazon SQS FIFO の message group ID、Kafka の message key に当たる。

* 順序キーは、付けなくてもよい。順序キーのないイベントは、他のイベントを待たずに配信する。
* 順序キーの範囲は、Stream とテナントの組の中とする。別のテナントの同じ値は、別の順序キーとして扱う。共有データのイベントにも付けられる。
* 同じ順序キーのイベントは、Consumer ごとに、一件ずつ、見えるようになった順に配信する。前のイベントが決着する（`ACK` されるか、DLQ に移る）まで、次のイベントは配信しない。
* 違う順序キーのイベントは、並行して配信する。`max_inflight_per_tenant` と、テナントの間の公平な配信は、そのまま適用する。テナントの中では、順序キーに止められていないイベントのうち、最も古いものから配信する。
* `NAK` されたイベントは、再配信されて決着するまで、その順序キーを止める。止まるのは、その順序キーだけである。
* イベントが DLQ に移ったら、その順序キーの後続のイベントの配信を再開する。1件の不正なイベントでその順序キーの配信全体が止まり続けるのを防ぐためであり、後続を止める設定は持たない。一件を飛ばすと後続を正しく処理できない場合は、ワーカーが業務の更新および決着（`ACK` / `TERM`）と同じトランザクションの中で、次のように処理する。
  1. 受け取ったイベントと同じ順序キーのイベントが、`dead_letters()` にあるかを確かめる。
  2. あれば、受け取ったイベントも `TERM` で DLQ に移す。DLQ には、元の順番のまま溜まる。
  3. 原因を直したら、`REDRIVE ... WHERE ordering_key = ?` で、その順序キーのイベントをまとめて戻す。同じ文で戻したイベントは `seq` の順に並ぶので、元の順番で処理し直される。
* 時刻を指定したイベントは、見えるようになった時点で、その順序キーの待ち行列に並ぶ。
* 再投入したイベントは、その順序キーの待ち行列の最後に並ぶ（[再投入](#再投入)）。
* `SEEK` すると、巻き戻した範囲のイベントを、順序キーごとに、もう一度順番に配信する。
* テナントのすべてのイベントを一列に処理したい場合は、順序キーではなく `max_inflight_per_tenant = 1` を使う。
* 使える文字と長さは、[名前の規則](limits.ja.md#名前の規則)に従う。

## イベントの識別子

* `event_id` は、リーダーが生成する UUIDv7 で、インスタンス全体で一意である。
* `seq` は、Stream の中で一意である。同じテナントのイベントの中では、コミット順に増える。
* `seq` が連番であることは保証しない。異なるテナントのイベントの間で、`seq` の大小がコミット順を表すことも保証しない。
* DLQ に移したイベントや、再投入したイベントの `event_id` は変わらない。`receipt` は配信のたびに新しくなる。

## ヘッダ

ヘッダは、ペイロードを解析せずに読みたいメタデータ（分散トレースの `traceparent`、相関 ID、ペイロードの形式など）を置く場所である。

```sql
EMIT INTO domain_events
  TYPE 'invoice.paid'
  HEADERS ('traceparent' = ?, 'source' = 'billing')
  PAYLOAD ?;
```

* ヘッダは、文字列のキーと文字列の値の組からなる平らなマップである。一つのキーには一つの値だけを持つ。
* キーに使える文字は、小文字の英字、数字、`-`、`_` に限る。
* 値は `STRING` でなければならない。他の型の値を入れる場合は、`CAST` で明示的に変換する。
* DB が付けるヘッダの名前は、`_` で始まる（例：`_origin_type`）。利用者が、`_` で始まるヘッダを `EMIT` しようとした場合はエラーとする。
* SQL から読む場合、ヘッダは `JSON` 型の値（文字列の値だけを持つオブジェクト）として返す。
* ヘッダの名前や数が実行時まで決まらない場合は、Protobuf の構造化 `Emit` を使う。

## 時刻指定のイベント

```sql
EMIT INTO payment_timers
  TYPE 'order.expire'
  PAYLOAD ?
  VISIBLE AT NOW() + INTERVAL '30 minutes'
    NAMED 'order:123:expire'
    ON CONFLICT IGNORE;
```

* 保証するのは、「マイクロ秒に切り捨てた指定時刻より前には見えない」ことである。指定時刻ちょうどに見えることは保証しない。
* `VISIBLE AT` に過去の時刻や `NOW()` を指定した場合は、コミットと同時に見える。
* 名前は、Stream ごと、かつテナント ID ごとに一意とする。
* 名前の衝突を判定する対象は、まだ見えていないイベントだけである。
* 時刻を指定して見えるようになったイベントは、そのテナントの待ち行列に並ぶ。`EMIT` した順番ではなく、見えるようになった順に処理される。

## `CANCEL`

```sql
CANCEL payment_timers NAMED 'order:123:expire';
```

* `CANCEL` は、名前を指定して、まだ見えていないイベントを消す DML である。
* 取り消せるのは、時刻を指定して `EMIT` し、まだ見えていないイベントだけである。
* 取り消した件数を返す。件数を条件にアボートしたい場合は、`assert` を使う。
* 取り消しと、イベントが見えるようになることの前後関係は、ログの順序で決まる。
* 時刻の変更は、同じトランザクションで `CANCEL` と `EMIT` を行うことで表す。
* 対話型トランザクションでは、`CANCEL` したイベントがコミットまでに見える時刻を迎えた場合、`assert` の有無にかかわらずトランザクション全体をアボートする。

## `ACK` / `NAK` / `TERM`

```sql
ACK ?;
NAK ? DELAY '10 minutes';
NAK ? REASON 'payment API timeout';
TERM ? REASON 'invalid order';
```

* 受け取ったイベントの決着を、業務テーブルの更新や `EMIT` と同じトランザクションで確定できる。構造化フィールド（`Settlement`）でも同じことができる。
* `NAK` の `DELAY` を省略すると、Consumer の `retry_delay_min` から倍々に延ばした時間だけ待つ（[`CREATE CONSUMER`](#create-consumer)）。遅延はコミットした時点から数える。
* `NAK` と `TERM` には、`REASON` で理由を付けられる。理由は任意である。理由の長さの上限は、[大きさと時間の上限](limits.ja.md#大きさと時間の上限)に従う。
* 理由は、イベントが DLQ に移ったときに `last_error` として残る（[DLQ のイベントの列](#dlq-のイベントの列)）。
* `TERM` したイベントは、DLQ に移す。
* 決着は、コミットしたときにだけ効く。トランザクションがアボートした場合、イベントは処理中のまま残り、`ack_wait` を過ぎると再配信される。
* コミットのときに `receipt` が有効であることを確かめる。リースが切れていたり、`epoch` が古かったりした場合は、トランザクション全体をアボートする（`RECEIPT_INVALID`）。
* 1つのトランザクションに同じ `receipt` を2回書いた場合はエラーとする。
* `EXTEND` はトランザクションに含めない。公式 SDK は、ハンドラの実行中に自動で `EXTEND` を送り続ける。

## DLQ

* Consumer を作ると、その Consumer 専用の DLQ が自動で用意される。DLQ を別に定義する必要はない。
* 配信の回数が `max_deliver` を超えたイベントと、`TERM` されたイベントは、その Consumer の DLQ へ移す。
* DLQ に移したイベントは、元のイベントのテナント ID を引き継ぐ。
* DLQ は `dead_letter_max_age` の期間と `dead_letter_max_size` の容量の範囲で保持する。期限や容量の上限に達した場合は、古いイベントから削除する。既定ではデータを失わない原則（[既定値を有用かつ安全にする](../principles.ja.md#既定値を有用かつ安全にする)）の例外とする。DLQ が詰まって本来の配信が止まるのを防ぐためである。
* DLQ は SQL の `dead_letters(<consumer>)` で読める（[DLQ のイベントの列](#dlq-のイベントの列)）。
* DLQ のイベントは、`REDRIVE` で Consumer に戻せる（[再投入](#再投入)）。
* Consumer を削除すると、その DLQ も削除する。

### DLQ のイベントの列

DLQ に移したイベントには、次の値を、`_` で始まる予約されたヘッダとして付ける。`dead_letters()` は、[Stream を読む](#stream-を読む)の列に加えて、これらを列として返す。

| 列 | 型 | 内容 |
| --- | --- | --- |
| `origin_stream` | `STRING` | 元のイベントの Stream |
| `origin_type` | `STRING` | 元のイベントの `TYPE` |
| `origin_seq` | `UINT64` | 元のイベントの `seq` |
| `dead_lettered_at` | `TIMESTAMP` | DLQ に移った時刻 |
| `dead_letter_reason` | `STRING` | DLQ に移った理由。`'MAX_DELIVER'`（配信の回数が `max_deliver` を超えた）か `'TERM'` |
| `last_error` | `Nullable(STRING)` | 最後に `NAK` か `TERM` で付けた理由。理由が一度も付いていなければ `NULL` |
| `deliver_count` | `UINT64` | DLQ に移るまでに配信した回数 |
| `redrive_count` | `UINT64` | これまでに再投入した回数 |

* DLQ に移したイベントは、元のイベントのテナント ID を引き継ぐ。`dead_letters(email_worker)` を業務テーブルと直接 `JOIN` して、テナント別・エラー別に原因を調査できる。

### 再投入

```sql
-- すべてを戻す
REDRIVE CONSUMER email_worker;

-- 条件で選んで戻す
REDRIVE CONSUMER email_worker
  WHERE origin_type = 'email.send.welcome'
    AND dead_letter_reason = 'MAX_DELIVER'
    AND dead_lettered_at > ?;

-- event_id を指定して戻す
REDRIVE CONSUMER email_worker WHERE event_id IN (?, ?);

-- まず少しだけ戻して、成功するのを確かめる
REDRIVE CONSUMER email_worker WHERE dead_letter_reason = 'MAX_DELIVER' LIMIT 10;
```

```sql
REDRIVE CONSUMER <consumer>
  [TENANT <式>]
  [WHERE <条件>]
  [LIMIT <n>];
```

#### 選び方

* `WHERE` には、`dead_letters()` と同じ列を使った条件を書く。サブクエリも使える。`event_id` を指定する専用の構文は持たず、`WHERE event_id = ?` で書く。
* `WHERE` を省略すると、DLQ のすべてのイベントを戻す。
* `LIMIT` を書くと、`dead_lettered_at` の古い順に、その件数までを戻す。
* 戻した件数を返す。件数を条件にアボートしたい場合は、`assert` を使う。
* 同じ条件で `SELECT count(*) FROM dead_letters(<consumer>) WHERE ...` を実行すれば、戻す前に対象を確かめられる。CLI の `--dry-run` はこの方法で対象を示す。

#### 戻したイベントの扱い

* 戻したイベントは、その DLQ を持つ Consumer にだけ配信する。`LIMITS` の Stream の他の Consumer に二重に配信されることはない。
* DLQ から移すのは、`REDRIVE` を含むトランザクションがコミットしたときとする。コピーではなく移動であり、同じイベントが DLQ と待ち行列の両方にあることはない。トランザクションがアボートした場合は、DLQ に残る。
* 配信の回数は 0 に戻す。戻さないと、1回失敗しただけで DLQ に戻ってしまうためである。再投入した回数は `redrive_count` として数え続けるので、再投入を繰り返しているイベントを見つけられる。
* `event_id` と `seq` は変わらない。`receipt` は配信のたびに新しくなる。
* DLQ のヘッダは、`_redrive_count` を除いて外してから配信する。もう一度 DLQ に移った場合は、そのときの値を付け直す。
* 戻したイベントは、コミットした時点で見えるようになったものとして、そのテナントの待ち行列の最後に並べる。順序キーを持つイベントは、その順序キーの待ち行列の最後に並べる。同じ文で戻したイベントどうしは、テナントごとに `seq` の順に並べる。元の位置には戻さない。イベントが DLQ に移った時点で、同じテナントの後続のイベントはすでに配信されているので、元の位置に戻しても順序は回復しないためである。時刻指定のイベントの「見えるようになった順に処理する」と同じ規則でもある。
* 戻したイベントも、処理中のイベントとして `max_inflight_per_tenant` に数える。
* 戻したイベントは、Consumer が決着させるまで保持する。Stream の `max_age` を過ぎたイベントも戻せる。DLQ は Stream とは別に `dead_letter_max_age` の間イベントを保持しており、長期休暇の後でも戻せるようにするための仕組みだからである。
* `WORKQUEUE` の Stream の Consumer でも使える。

#### テナント

* `TENANT` 句を指定すると、そのテナントのイベントだけを戻す。
* テナント ID を指定したトランザクションでは、そのテナントの DLQ だけが対象になる。`TENANT` 句を省略するとトランザクションの値が使われ、別の値を書いた場合はエラーとする。`SEEK` と同じ規則である。
* テナント ID を指定していないトランザクションで、テナント ID を持つイベントを戻すには、`CROSS TENANT` の権限が必要である。テーブルへの書き込みと同じ規則である（[トランザクションとテナント](tenants.ja.md#トランザクションとテナント)）。

#### トランザクション

* `REDRIVE` は、原子的に戻す。DML や `ACK`、`EMIT` と同じトランザクションに入れられる。
* [トランザクションの上限](limits.ja.md#大きさと時間の上限)を超えた場合は、`TX_TOO_LARGE` とする。
* 大量に戻す場合は、`LIMIT` を付けた同じ文を、戻した件数が 0 になるまで繰り返す。戻したイベントは DLQ から消えるので、途中で止めても、同じ文を流し直せば残りから続きを処理できる。
* データを直してから戻す場合は、同じトランザクションで確定できる。

```sql
BEGIN TENANT 'tenant_42';
  UPDATE customers SET email = ? WHERE id = 7;
  REDRIVE CONSUMER email_worker WHERE dead_letter_reason = 'MAX_DELIVER';
COMMIT;
```

#### 速さの制限

再投入には、速さの制限を設けない。

* 再投入は、イベントを待ち行列に戻すだけである。実際に配信される速さは、ワーカーが出すクレジットと `max_inflight_per_tenant` で決まる。Consumer が止まっている間に溜まったイベントと同じ扱いであり、それにも速さの制限は要らない。
* DB への負荷は、1回の文で戻す件数を `LIMIT` で抑えれば、通常のトランザクションと変わらない。
* 配信はテナントごとに公平に行うので、大量に戻しても、他のテナントの配信は遅れない。遅れるのは、戻したテナントの新しいイベントだけである。
* 依存先が持つレート制限（メールの送信サービスの「毎秒 n 件まで」など）は、再投入に限らず通常の配信にも必要なものであり、再投入の機能では解決しない。
* 様子を見ながら戻す場合は、`LIMIT` で少しだけ戻して、成功するのを確かめてから残りを戻す。

#### CLI

```sh
osmia dlq redrive email_worker --where "dead_letter_reason = 'MAX_DELIVER'" --dry-run
osmia dlq redrive email_worker --where "dead_letter_reason = 'MAX_DELIVER'"
```

* 同じ条件で、対象の件数を `origin_type` と `dead_letter_reason` ごとに示し、確認を求める。`--dry-run` を付けた場合は、ここで終わる。
* 確認されたら、`LIMIT` を付けた `REDRIVE` を、戻した件数が 0 になるまで繰り返し、進み具合を表示する。1回で戻す件数は、トランザクションの上限に十分収まるように CLI が決める。
* CLI を止めると、実行中の文を終えたところで止まる。同じコマンドを流し直せば、残りから続きを処理する。

## `SEEK`

```sql
SEEK CONSUMER billing_projector TO EARLIEST;
SEEK CONSUMER billing_projector TO LATEST;
SEEK CONSUMER billing_projector TO TIMESTAMP NOW() - INTERVAL '2 hours';
SEEK CONSUMER billing_projector TENANT 'tenant_42' TO SEQ 12345;
SEEK CONSUMER sales_projector TENANT 'tenant_42' TO EARLIEST;
```

| 指定 | 意味 |
| --- | --- |
| `TO EARLIEST` | 保持されている最初のイベントから受け取り直す |
| `TO LATEST` | 今あるイベントを飛ばし、これから来るイベントだけを受け取る |
| `TO TIMESTAMP` | その時刻以降のイベントから受け取り直す |
| `TO SEQ` | 指定したテナントで、`seq` がその値以上のイベントから受け取り直す |

* `TENANT` 句を指定すると、そのテナントのイベントだけを巻き戻す。他のテナントの配信には影響しない。
* テナント ID を指定したトランザクションでは、`TENANT` 句を省略するとトランザクションの値が使われる。別の値を書いた場合はエラーとする。
* `TO SEQ` を使う場合は、テナント ID の指定（`TENANT` 句、またはテナント ID を指定したトランザクション）を必須とする。テナント ID を指定していない場合はエラーとする。異なるテナントの間では `seq` の大小がコミット順を表さないためである。全テナントをまとめて巻き戻す場合は、`TO EARLIEST`、`TO LATEST`、`TO TIMESTAMP` を使う。
* Seek を実行すると、巻き戻した範囲の古い `receipt` は無効になる。世代番号（`epoch`）は、Consumer とテナントの組ごとに持つ。
* `WORKQUEUE` の Stream の Consumer に対する Seek はエラーとする。

### 使い方：Read モデルの作り直し

`LIMITS` Stream の Consumer に対して `SEEK` を実行すると、巻き戻した範囲の世代番号（`epoch`）をインクリメントし、旧 `receipt` を即座に無効化する。業務テーブルの初期化と同一トランザクションでコミットできるため、ワーカーを停止せずに Read モデルを再構築できる。

```sql
-- 集計テーブルの初期化と2時間前からの再処理を1トランザクションで確定
DELETE FROM hourly_sales;
SEEK CONSUMER billing_projector TO TIMESTAMP NOW() - INTERVAL '2 hours';
```

テナント ID を指定したトランザクションで実行すれば、特定のテナントの Read モデルだけを再構築できる。

```sql
BEGIN TENANT 'tenant_42';
  DELETE FROM tenant_sales;
  SEEK CONSUMER sales_projector TO EARLIEST;
COMMIT;
```

## Stream を読む

```sql
SELECT e.seq, e.type, CAST(e.payload AS JSON) AS body, i.status
FROM billing.domain_events AS e
JOIN billing.invoices AS i ON i.id = CAST(json_value(CAST(e.payload AS JSON), '$.invoice_id') AS INT64)
WHERE e.emitted_at > NOW() - INTERVAL '1 hour'
ORDER BY e.seq;
```

| 読みたいもの | 書き方 |
| --- | --- |
| Stream の、見えているイベント | `FROM <stream>` |
| Consumer の DLQ | `FROM dead_letters(<consumer>)` |
| まだ見えていない、時刻を指定したイベント | `FROM scheduled_events(<stream>)` |

| 列 | 型 | 内容 |
| --- | --- | --- |
| `event_id` | `UUID` | |
| `seq` | `UINT64` | |
| `emitted_at` | `TIMESTAMP` | |
| `visible_at` | `TIMESTAMP` | 見えるようになる時刻。時刻を指定していなければコミットの時刻 |
| `type` | `STRING` | |
| `tenant` | `Nullable(STRING)` | 共有データなら `NULL` |
| `ordering_key` | `Nullable(STRING)` | 順序キー。付けていなければ `NULL` |
| `name` | `Nullable(STRING)` | `NAMED` で付けた名前 |
| `headers` | `JSON` | |
| `payload` | `BYTES` | 文字列や JSON として扱うときは、`CAST` で明示的に変換する |

* `SELECT` は読むだけで、配信や ACK の状態には影響しない。
* `dead_letters()` は、上の列に加えて、DLQ のヘッダの内容を列として返す（[DLQ のイベントの列](#dlq-のイベントの列)）。
* テナント ID を指定したトランザクションでは、その値のイベントだけが見える。指定していない場合は、すべてのイベントが見える（`CROSS TENANT SELECT` の権限が必要）。テーブルと同じ規則である（[トランザクションとテナント](tenants.ja.md#トランザクションとテナント)）。
* 並び順は保証しない。順番に読むときは `ORDER BY seq` を書く。
* `seq`、`emitted_at`、`tenant` の範囲で絞り込むと、ストレージで直接絞り込む。それ以外の条件では全件を走査する。
* `WORKQUEUE` の Stream では、まだ消費されていないイベントだけが見える。
* 過去のイベントを大量に読む場合は、業務テーブルのキャッシュを守る仕組み（[ストレージ投影の2系統](architecture.ja.md#ストレージ投影の2系統)）を適用する。

## Stream のデータを消す

`TRUNCATE STREAM` と `PURGE TENANT` は、[`TRUNCATE` と `PURGE`](tenants.ja.md#truncate-と-purge)にある。
