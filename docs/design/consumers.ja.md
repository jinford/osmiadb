# Consumer

Stream と Consumer の関係およびイベントの流れは[オブジェクトと名前空間](objects.ja.md#stream-と-consumer)にある。DDL の設定項目の書き方は[スキーマの変更](schema-changes.ja.md#ddl-の設定項目の書き方)に、配信用の gRPC ストリームは[API](api.ja.md)にある。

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
| `start_at` | `'LATEST'` | どこから受け取り始めるか。`'EARLIEST'` は保持されている最初から、`'LATEST'` は作成後のイベントから、時刻を書けばその時刻以降から。`'LIMITS'` の Stream でだけ意味を持つ |
| `max_inflight_per_tenant` | `16` | 1 つのテナントについて、同時に処理中にできるイベントの数。上限を設けたくない場合は `'UNLIMITED'` を指定する |
| `ack_wait` | `'30 seconds'` | 配信してから ACK を待つ時間。過ぎたら再配信する。公式 SDK は `ack_wait` の 1/3 ごとに `EXTEND` を送る |
| `max_deliver` | `20` | 配信の最大回数。超えたら DLQ へ移す |
| `retry_delay_min` | `'1 second'` | 遅延を指定しない `NAK` の後、最初に再配信するまでの待ち時間 |
| `retry_delay_max` | `'5 minutes'` | 遅延を指定しない `NAK` の後の待ち時間の上限 |
| `dead_letter_max_age` | `'14 days'` | DLQ に移したイベントを保持する期間 |
| `dead_letter_max_size` | `'1 GiB'` | DLQ に保持する容量の上限。超えたら古いイベントから削除する |

* 一時的な Consumer は持たない。その場で中身を見るときは、[Stream を読む](streams.ja.md#stream-を読む)を使う。
* `ALTER CONSUMER` で変更できるのは、`ack_wait`、`max_deliver`、`retry_delay_min`、`retry_delay_max`、`max_inflight_per_tenant`、`dead_letter_max_age`、`dead_letter_max_size` とする。`filter` を変更したい場合は Consumer を作り直す。`start_at` は作成時にだけ意味を持つ。
* 既定値は、無設定で安全に運用できることを基準に決める（[既定値を有用かつ安全にする](../principles.ja.md#既定値を有用かつ安全にする)）。
  * `start_at = 'LATEST'`：既存の Stream へ新しく Consumer を追加したときに、過去のイベントが一気に配信されるのを防ぐ。
  * `max_deliver = 20`（既定のバックオフと合わせて約 1 時間）：依存先の短時間障害や対応開始までの間にイベントを DLQ へ落とさず自動回復させる。回復見込みのない失敗はワーカーが `TERM` で明示的に DLQ へ送る。
  * `dead_letter_max_age = '14 days'` / `dead_letter_max_size = '1 GiB'`：長期休暇をまたいでも調査前に消えず、かつ障害時の大量退避でディスクや本来の配信を止めない上限とする。

### フィルタ

* フィルタのワイルドカードは、`*` がちょうど 1 階層に、`#` が 0 階層以上に一致する（AMQP トピックの記法）。たとえば `email.#` は、`email` と `email.send.welcome` の両方に一致する。
* `'WORKQUEUE'` の Stream では、ワイルドカードを含めてフィルタが重なる Consumer を作れない。

## 配信と順序

* 1 つの Consumer には何本でも `Consume` ストリームをつなげる。接続したワーカーは 1 つの Consumer として配信を分け合い、各ワーカーが出したクレジットに応じて振り分けられる。
* テナントの間では、ラウンドロビンで公平に配信する。
* `NAK` されて再配信を待っているイベントも、処理中のイベントとして `max_inflight_per_tenant` に数える。
* 共有データのイベントには、`max_inflight_per_tenant` を適用しない。
* `max_inflight_per_tenant = 1` を指定すると、同じテナントのイベントは同時に処理されず、見えるようになった順に 1 件ずつ処理される。`NAK` されたイベントが決着するまで、そのテナントの後続イベントは配信しない。
* 遅延を指定しない `NAK` の後は、`retry_delay_min` から倍々に待ち時間を延ばし、`retry_delay_max` で頭打ちにする（ゆらぎを加える）。`NAK` で遅延を指定した場合は、その時間だけ待つ。`ack_wait` を過ぎた場合は、すぐに再配信する。
* ワーカーとの `Consume` 接続が切れても、処理中のイベントは即座には再配信せず、`ack_wait` の期限切れを待ってから再配信する。一時的な通信断でワーカー側の処理が継続している場合に外部副作用が二重に起きるのを防ぐためである（[性能より整合性と安全性](../principles.ja.md#性能より整合性と安全性)）。

### 順序キーによる直列配信

* 同じ順序キー（[順序キー](streams.ja.md#順序キー)）を持つイベントは、Consumer ごとに 1 件ずつ、見えるようになった順に配信する。前のイベントが決着する（`ACK` されるか DLQ に移る）まで、次のイベントは配信しない。
* 異なる順序キーのイベントは並行して配信する。`max_inflight_per_tenant` とテナント間の公平な配信はそのまま適用し、テナント内では順序キーに止められていないイベントのうち最も古いものから配信する。
* `NAK` されたイベントは、再配信されて決着するまでその順序キーだけを止める。
* イベントが DLQ に移ったら、その順序キーの後続イベントの配信を再開する。1 件の不正なイベントでその順序キーの配信全体が止まり続けるのを防ぐためであり、後続を止める設定は持たない。
  * 1 件を飛ばすと後続を正しく処理できない場合は、業務更新および決着と同じトランザクション内で `dead_letters()` に同じ順序キーのイベントがあるかを確認し、あれば後続も `TERM` で DLQ に移す。原因の修正後に `REDRIVE ... WHERE ordering_key = ?` でまとめて戻すと、元の `seq` 順で処理し直される。
* 時刻指定のイベントは、見えるようになった時点でその順序キーの待ち行列に並ぶ。再投入したイベントは、その順序キーの待ち行列の最後に並ぶ。
* `SEEK` すると、巻き戻した範囲のイベントを順序キーごとに再び順番に配信する。
* テナントのすべてのイベントを一列に処理したい場合は、順序キーではなく `max_inflight_per_tenant = 1` を使う。

## `ACK` / `NAK` / `TERM`

```sql
ACK ?;
NAK ? DELAY '10 minutes';
NAK ? REASON 'payment API timeout';
TERM ? REASON 'invalid order';
```

* 受け取ったイベントの決着を、テーブルの更新や `EMIT` と同じトランザクションで確定できる。構造化フィールド（`Settlement`）でも同じ操作を行える（[API](api.ja.md#設計方針)）。
* `NAK` の遅延はコミットした時点から数える。
* `NAK` と `TERM` には `REASON` で任意の理由を付けられる。長さの上限は[大きさと時間の上限](limits.ja.md#大きさと時間の上限)にある。理由は DLQ 移行時に `last_error` として残る。
* `TERM` したイベントは DLQ へ移す。
* 決着はコミットしたときにだけ効く。トランザクションがアボートした場合、イベントは処理中のまま残り、`ack_wait` を過ぎると再配信される。
* コミットのときに `receipt` が有効であることを確かめる。リース期限切れや古い `epoch` の場合は、トランザクション全体をアボートする（`RECEIPT_INVALID`）。
* 1 つのトランザクションに同じ `receipt` を 2 回書いた場合はエラーとする。
* `EXTEND` はトランザクションに含めない（`Settle` RPC で送る）。公式 SDK はハンドラの実行中に自動で `EXTEND` を送り続ける。

## DLQ

* Consumer を作ると、その Consumer 専用の DLQ が自動で用意される。Consumer を削除すると、その DLQ も削除される。
* 配信回数が `max_deliver` を超えたイベントと、`TERM` されたイベントを DLQ へ移す。移行したイベントは元のテナント ID を引き継ぐ。
* DLQ は `dead_letter_max_age` と `dead_letter_max_size` の範囲で保持し、上限に達した場合は古いイベントから削除する。
  * **原則の例外（[既定値を有用かつ安全にする](../principles.ja.md#既定値を有用かつ安全にする)）：** DLQ が詰まって本来の配信やディスク容量を圧迫するのを防ぐため、既定でデータを失わない原則の例外とする。
* DLQ は SQL の `dead_letters(<consumer>)` で読める。元のテナント ID を引き継ぐため、業務テーブルと直接 `JOIN` してテナント別・エラー別に調査できる。

### DLQ のイベントの列

DLQ に移したイベントには次の値を `_` で始まる予約ヘッダとして付け、`dead_letters(<consumer>)` は[Stream を読む](streams.ja.md#stream-を読む)の列に加えてこれらを返す。

| 列 | 型 | 内容 |
| --- | --- | --- |
| `origin_stream` | `STRING` | 元のイベントの Stream |
| `origin_type` | `STRING` | 元のイベントの `TYPE` |
| `origin_seq` | `UINT64` | 元のイベントの `seq` |
| `dead_lettered_at` | `TIMESTAMP` | DLQ に移った時刻 |
| `dead_letter_reason` | `STRING` | `'MAX_DELIVER'`（配信回数が `max_deliver` を超えた）または `'TERM'` |
| `last_error` | `Nullable(STRING)` | 最後に `NAK` または `TERM` で付けた理由。一度も付いていなければ `NULL` |
| `deliver_count` | `UINT64` | DLQ に移るまでに配信した回数 |
| `redrive_count` | `UINT64` | これまでに再投入した回数 |

### 再投入

```sql
REDRIVE CONSUMER <consumer>
  [FOR TENANT <式>]
  [WHERE <条件>]
  [LIMIT <n>];
```

```sql
-- 条件と件数を絞って再投入する
REDRIVE CONSUMER email_worker
  WHERE origin_type = 'email.send.welcome'
    AND dead_letter_reason = 'MAX_DELIVER'
    AND dead_lettered_at > ?
  LIMIT 10;

-- データを修正してから同じトランザクションで再投入する
BEGIN FOR TENANT 'tenant_42';
  UPDATE customers SET email = ? WHERE id = 7;
  REDRIVE CONSUMER email_worker WHERE dead_letter_reason = 'MAX_DELIVER';
COMMIT;
```

* **対象の選択：** `WHERE` には `dead_letters()` と同じ列を使った条件（サブクエリを含む）を書く。`WHERE` を省略すると全件を対象とする。`LIMIT` を指定すると `dead_lettered_at` の古い順にその件数までを戻す。戻した件数を返し、`assert` で検証できる。事前の確認には同じ条件で `SELECT count(*) FROM dead_letters(<consumer>) WHERE ...` を使う。
* **移動と状態のリセット：** コミット時に DLQ から待ち行列へ移動する（コピーではなく移動。アボート時は DLQ に残る）。その Consumer にだけ配信され、`'LIMITS'` Stream の他 Consumer には配信されない。`deliver_count` は 0 に戻し、`redrive_count` は数え続ける。`event_id` と `seq` は変わらず、`receipt` は配信のたびに新しくなる。DLQ ヘッダは `_redrive_count` を除いて外す。
* **並び順と保持：** コミット時点で見えるようになったものとして、そのテナントの待ち行列（順序キーがあればその待ち行列）の末尾に並べる。同じ文で戻したイベントどうしは、テナントごとに `seq` 順に並べる。再投入したイベントは `max_inflight_per_tenant` に数え、決着するまで保持する（Stream の `max_age` を過ぎたイベントや `'WORKQUEUE'` の Consumer でも再投入できる）。
* **テナントとトランザクション：** `FOR TENANT` 句の規則は [`SEEK`](#seek) と同じであり、テナント未指定のトランザクションでテナントのイベントを戻すには `CROSS TENANT` 権限が必要である（[トランザクションとテナント](tenants.ja.md#トランザクションとテナント)）。他の DML や `EMIT` と原子的に確定できる。トランザクションの上限を超える場合は `TX_TOO_LARGE` となり、`LIMIT` 付きで戻した件数が 0 になるまで繰り返す。
* **配信の速さ：** 再投入に専用のレート制限は設けない。再投入したイベントの配信速度は、通常の配信と同じくワーカーのクレジットと `max_inflight_per_tenant` で制御する。
* **CLI：** `osmia dlq redrive <consumer> [--where <条件>] [--dry-run]` で、対象件数の内訳を確認し、`LIMIT` 付きで分割しながら安全に再投入できる。

## `SEEK`

```sql
SEEK CONSUMER billing_projector TO EARLIEST;
SEEK CONSUMER billing_projector TO LATEST;
SEEK CONSUMER billing_projector TO TIMESTAMP NOW() - INTERVAL '2 hours';
SEEK CONSUMER billing_projector FOR TENANT 'tenant_42' TO SEQ 12345;
```

| 指定 | 意味 |
| --- | --- |
| `TO EARLIEST` | 保持されている最初のイベントから受け取り直す |
| `TO LATEST` | 今あるイベントを飛ばし、これから来るイベントだけを受け取る |
| `TO TIMESTAMP` | その時刻以降のイベントから受け取り直す |
| `TO SEQ` | 指定したテナントで、`seq` がその値以上のイベントから受け取り直す |

* `FOR TENANT` 句を指定すると、そのテナントのイベントだけを巻き戻す。他のテナントの配信には影響しない。
* テナント ID を指定したトランザクションでは、`FOR TENANT` 句を省略するとトランザクションの値が使われ、別の値を書くとエラーとする。
* `TO SEQ` を使う場合は、テナント ID の指定（`FOR TENANT` 句またはテナント指定トランザクション）を必須とする。異なるテナント間では `seq` の大小がコミット順を表さないためである。
* `SEEK` を実行すると、巻き戻した範囲の世代番号（`epoch`、Consumer とテナントの組ごとに保持）が進み、古い `receipt` は即座に無効になる。`receipt` が無効になった処理中のイベントは、`max_inflight_per_tenant` のカウントから即座に外れる。
* `SEEK` は既存の DLQ のイベントには影響しない。
* `'WORKQUEUE'` の Stream の Consumer に対する `SEEK` はエラーとする。
* `SEEK` は DDL ではなく DML と同じトランザクションに入れられる。たとえば Read モデルのテーブルの初期化と `SEEK` を同一トランザクションで確定すれば、ワーカーを止めずに再構築できる。

```sql
DELETE FROM hourly_sales;
SEEK CONSUMER billing_projector TO TIMESTAMP NOW() - INTERVAL '2 hours';
```
