# システムビュー

システムビューは、予約された読み取り専用の名前空間 `system` に配置する仮想テーブルである。標準の `SELECT` クエリで参照でき、主要な監視指標は `/metrics`（Prometheus 形式）からも取得できる（[監視指標](operations.ja.md#監視指標)）。

* `system` 名前空間はシステムが予約しており、オブジェクトの作成・変更・削除や `DROP SCHEMA system` はできない（[オブジェクトと名前空間](objects.ja.md#インスタンスと名前空間)）。
* 全体集計のビューとテナント別のビューを分けることで、`SUM()` による二重計上を防ぐ。
* 認証情報ごとの閲覧権限と見える行の範囲は、[システムビューの閲覧範囲](security.ja.md#システムビューの閲覧範囲)にある。

## サーバー・クラスタ

### `system.server`

常に 1 行を返す。

| 列 | 型 | 内容 |
| --- | --- | --- |
| `version` | `STRING` | サーバーのバージョン（例：`'26.2'`） |
| `format_version` | `UINT64` | 現在書き込んでいるディスクフォーマットの版 |
| `feature_level` | `UINT64` | finalize 済みの機能レベル |
| `finalized` | `BOOL` | 現在のバイナリのフォーマットへ切り替え済みか |
| `min_downgrade_version` | `STRING` | 戻せる最も古いリリース番号 |
| `tzdata_version` | `STRING` | タイムゾーンの規則の版（例：`'2026a'`）（[組み込みのデータ](operations.ja.md#組み込みのデータ)） |
| `unicode_version` | `STRING` | Unicode のデータの版（例：`'16.0'`） |
| `disk_free_bytes` | `UINT64` | データディレクトリの空き容量（バイト） |
| `disk_write_stop_bytes` | `UINT64` | 書き込みを断る閾値（バイト） |
| `backup_pending_wal_bytes` | `UINT64` | バックアップ未送信の WAL の量（バイト） |
| `backup_lag` | `Nullable(INTERVAL)` | 最後にバックアップ送信が完了してからの遅れ。バックアップ未設定なら `NULL` |

### `system.cluster`

クラスタの各ノードにつき 1 行を返す。単一ノード構成では自ノードの 1 行を返す（[高可用性構成](high-availability.ja.md)）。

| 列 | 型 | 内容 |
| --- | --- | --- |
| `node_id` | `STRING` | ノード ID |
| `raft_address` | `STRING` | ノード間通信のアドレス |
| `client_address` | `STRING` | クライアント向けアドレス |
| `role` | `STRING` | `'LEADER'` または `'FOLLOWER'` |
| `healthy` | `BOOL` | 直近の応答があるか |
| `last_contact_at` | `Nullable(TIMESTAMP)` | リーダーから最後に応答を確認した時刻 |
| `log_lag_entries` | `UINT64` | リーダーのログからの遅れ（エントリ数） |

## テーブル・スキーマ

### `system.schemas`

名前空間ごとに 1 行を返す。`public` と `system` も含む。

| 列 | 型 | 内容 |
| --- | --- | --- |
| `schema_name` | `STRING` | 名前空間 |
| `built_in` | `BOOL` | 組み込みの名前空間（`public`、`system`）か |

### `system.tables`

テーブルごとに 1 行を返す。

| 列 | 型 | 内容 |
| --- | --- | --- |
| `schema_name` | `STRING` | 名前空間 |
| `table_name` | `STRING` | テーブル名 |
| `tenant_column` | `Nullable(STRING)` | `TENANT BY` で宣言した列名。`TENANT BY` を宣言していないテーブルなら `NULL` |
| `row_count` | `UINT64` | 行数（概算） |
| `size_bytes` | `UINT64` | テーブルと索引の合計容量（バイト） |

### `system.table_tenants`

`TENANT BY` を宣言したテーブルとテナントの組ごとに 1 行を返す。

| 列 | 型 | 内容 |
| --- | --- | --- |
| `schema_name` | `STRING` | 名前空間 |
| `table_name` | `STRING` | テーブル名 |
| `tenant` | `STRING` | テナント ID |
| `row_count` | `UINT64` | 行数（概算） |
| `size_bytes` | `UINT64` | 容量（バイト） |

### `system.columns`

テーブルの列ごとに 1 行を返す。

| 列 | 型 | 内容 |
| --- | --- | --- |
| `schema_name` | `STRING` | 名前空間 |
| `table_name` | `STRING` | テーブル名 |
| `column_name` | `STRING` | 列名 |
| `ordinal_position` | `UINT64` | 列の位置（1 から数える） |
| `data_type` | `STRING` | 型名（例：`'INT64'`、`'Nullable(STRING)'`、`'DECIMAL(12, 2)'`） |
| `default_expr` | `Nullable(STRING)` | `DEFAULT` 式。指定がなければ `NULL` |
| `generated_expr` | `Nullable(STRING)` | 生成列の式。通常列なら `NULL` |
| `auto_increment` | `BOOL` | `AUTO_INCREMENT` が宣言されているか |

### `system.indexes`

テーブルのセカンダリ索引ごとに 1 行を返す。

| 列 | 型 | 内容 |
| --- | --- | --- |
| `schema_name` | `STRING` | 名前空間 |
| `table_name` | `STRING` | テーブル名 |
| `index_name` | `STRING` | 索引名 |
| `columns` | `Array(STRING)` | 索引の列の並び（降順列には `DESC` を含む） |
| `multi_valued` | `BOOL` | `Array(T)` の multi-valued index か |

### `system.constraints`

テーブルの制約（主キー・ユニーク制約・`CHECK` 制約）ごとに 1 行を返す。

| 列 | 型 | 内容 |
| --- | --- | --- |
| `schema_name` | `STRING` | 名前空間 |
| `table_name` | `STRING` | テーブル名 |
| `constraint_name` | `STRING` | 制約名 |
| `constraint_type` | `STRING` | `'PRIMARY_KEY'`、`'UNIQUE'`、または `'CHECK'` |
| `definition` | `STRING` | 対象の列の並び、または `CHECK` の条件式 |

## Stream・Consumer

### `system.streams`

Stream ごとに 1 行を返す。

| 列 | 型 | 内容 |
| --- | --- | --- |
| `schema_name` | `STRING` | 名前空間 |
| `stream_name` | `STRING` | Stream 名 |
| `retention` | `STRING` | `'LIMITS'` または `'WORKQUEUE'` |
| `max_age` | `Nullable(INTERVAL)` | `max_age` の設定値。上限なしなら `NULL` |
| `max_size_bytes` | `Nullable(UINT64)` | `max_size` の設定値（バイト）。上限なしなら `NULL` |
| `max_size_per_tenant_bytes` | `Nullable(UINT64)` | `max_size_per_tenant` の設定値（バイト）。上限なしなら `NULL` |
| `on_full` | `STRING` | `'REJECT'` または `'DROP_OLDEST'` |
| `event_count` | `UINT64` | 保持しているイベント数 |
| `size_bytes` | `UINT64` | 保持している容量（バイト） |
| `utilization_pct` | `Nullable(FLOAT64)` | `max_size` に対する使用率（0〜100）。上限なしなら `NULL` |
| `unmatched_count` | `UINT64` | `'WORKQUEUE'` でどの Consumer のフィルタにも一致していないイベント件数 |
| `oldest_unmatched_age` | `Nullable(INTERVAL)` | 上記のうち最も古いイベントの経過時間。なければ `NULL` |

### `system.stream_tenants`

Stream とテナントの組ごとに 1 行を返す。テナントなしのイベントは `tenant IS NULL` となる。

| 列 | 型 | 内容 |
| --- | --- | --- |
| `schema_name` | `STRING` | 名前空間 |
| `stream_name` | `STRING` | Stream 名 |
| `tenant` | `Nullable(STRING)` | テナント ID。テナントなしのイベントなら `NULL` |
| `event_count` | `UINT64` | 保持しているイベント数 |
| `size_bytes` | `UINT64` | 保持している容量（バイト） |
| `utilization_pct` | `Nullable(FLOAT64)` | `max_size_per_tenant` に対する使用率。テナントなしのイベントの行と、上限なしの場合は `NULL` |
| `unmatched_count` | `UINT64` | `'WORKQUEUE'` で未一致のイベント件数 |
| `oldest_unmatched_age` | `Nullable(INTERVAL)` | 上記のうち最も古いイベントの経過時間 |

### `system.consumers`

Consumer ごとに 1 行を返す。

| 列 | 型 | 内容 |
| --- | --- | --- |
| `schema_name` | `STRING` | 名前空間 |
| `consumer_name` | `STRING` | Consumer 名 |
| `stream_schema` | `STRING` | 購読する Stream の名前空間 |
| `stream_name` | `STRING` | 購読する Stream 名 |
| `filter` | `STRING` | `filter` の設定値 |
| `max_inflight_per_tenant` | `UINT64` | `max_inflight_per_tenant` の設定値 |
| `ack_wait` | `INTERVAL` | `ack_wait` の設定値 |
| `max_deliver` | `UINT64` | `max_deliver` の設定値 |
| `retry_delay_min` | `INTERVAL` | `retry_delay_min` の設定値 |
| `retry_delay_max` | `INTERVAL` | `retry_delay_max` の設定値 |
| `dead_letter_max_age` | `Nullable(INTERVAL)` | `dead_letter_max_age` の設定値。上限なしなら `NULL` |
| `dead_letter_max_size_bytes` | `Nullable(UINT64)` | `dead_letter_max_size` の設定値（バイト）。上限なしなら `NULL` |
| `worker_count` | `UINT64` | 接続している `Consume` ストリームの数 |
| `lag_count` | `UINT64` | 未処理イベントの件数 |
| `inflight_count` | `UINT64` | 処理中のイベント件数 |
| `oldest_pending_age` | `Nullable(INTERVAL)` | 最古の未処理イベントの滞留時間。未処理がなければ `NULL` |
| `blocked_ordering_keys` | `UINT64` | 前のイベントの決着を待って止まっている順序キーの数 |
| `dropped_unconsumed_count` | `UINT64` | `max_age` や `DROP_OLDEST` により未消費のまま削除された累計件数 |
| `dead_letter_count` | `UINT64` | 現在の DLQ のイベント件数 |
| `dead_letter_size_bytes` | `UINT64` | 現在の DLQ の容量（バイト） |
| `dead_letter_dropped_count` | `UINT64` | `dead_letter_max_age` や `dead_letter_max_size` により DLQ から自動削除された累計件数 |

* 設定項目の意味は、[`CREATE CONSUMER`](consumers.ja.md#create-consumer)にある。`start_at` は、作成のときにだけ働くので、列を持たない。

### `system.consumer_tenants`

Consumer とテナントの組ごとに 1 行を返す。テナントなしのイベントは `tenant IS NULL` となる。

| 列 | 型 | 内容 |
| --- | --- | --- |
| `schema_name` | `STRING` | 名前空間 |
| `consumer_name` | `STRING` | Consumer 名 |
| `tenant` | `Nullable(STRING)` | テナント ID。テナントなしのイベントなら `NULL` |
| `lag_count` | `UINT64` | 未処理イベントの件数 |
| `inflight_count` | `UINT64` | 処理中のイベント件数 |
| `oldest_pending_age` | `Nullable(INTERVAL)` | 最古の未処理イベントの滞留時間 |
| `blocked_ordering_keys` | `UINT64` | 決着待ちで止まっている順序キーの数 |
| `dead_letter_count` | `UINT64` | 現在の DLQ のイベント件数 |
| `dead_letter_size_bytes` | `UINT64` | 現在の DLQ の容量（バイト） |

### `system.inflight`

処理中のイベントごとに 1 行を返す（[イベントの状態](consumers.ja.md#イベントの状態)）。

| 列 | 型 | 内容 |
| --- | --- | --- |
| `schema_name` | `STRING` | Consumer の名前空間 |
| `consumer_name` | `STRING` | Consumer 名 |
| `event_id` | `UUID` | イベント ID |
| `seq` | `UINT64` | Stream 内の `seq` |
| `tenant` | `Nullable(STRING)` | テナント ID。テナントなしのイベントなら `NULL` |
| `ordering_key` | `Nullable(STRING)` | 順序キー |
| `deliver_count` | `UINT64` | これまでの配信回数 |
| `delivered_at` | `TIMESTAMP` | 直近に配信した時刻 |
| `ack_deadline_at` | `TIMESTAMP` | 処理期限。再配信待ちの間は、再配信の予定時刻 |
| `state` | `STRING` | `'INFLIGHT'`（配信中）または `'RETRY_WAITING'`（再配信待ち） |

## ジョブ・実行中クエリ

### `system.jobs`

バックグラウンド DDL ジョブごとに 1 行を返す（[ジョブ](schema-changes.ja.md#ジョブ)）。

| 列 | 型 | 内容 |
| --- | --- | --- |
| `id` | `UUID` | ジョブ ID |
| `statement` | `STRING` | 実行した DDL 文 |
| `state` | `STRING` | `'RUNNING'`、`'PAUSED'`、`'SUCCEEDED'`、`'FAILED'`、`'CANCELLED'` |
| `processed_rows` | `UINT64` | 処理済みの行数 |
| `started_at` | `TIMESTAMP` | 開始日時 |
| `finished_at` | `Nullable(TIMESTAMP)` | 終了日時 |
| `error` | `Nullable(STRING)` | 失敗時のエラー内容 |
| `role_name` | `STRING` | 登録したロール |

### `system.queries` と `CANCEL QUERY`

現在実行中の `Query`・一括トランザクション・対話型トランザクションごとに 1 行を返す。

| 列 | 型 | 内容 |
| --- | --- | --- |
| `id` | `UUID` | 実行 ID |
| `kind` | `STRING` | `'QUERY'`、`'BATCH_TX'`、`'INTERACTIVE_TX'` |
| `tenant` | `Nullable(STRING)` | トランザクションまたはクエリのテナント ID |
| `role_name` | `STRING` | 実行しているロール |
| `token_name` | `Nullable(STRING)` | DB 発行トークン名。JWT や認証なしなら `NULL` |
| `started_at` | `TIMESTAMP` | 開始日時 |
| `sql` | `STRING` | 実行中の SQL 文（一括の場合は先頭の文） |

```sql
CANCEL QUERY <式>;
```

```sql
SELECT * FROM system.queries;
CANCEL QUERY ?;
```

* `<式>` は、実行 ID を表す `UUID` の式である。
* `CANCEL QUERY` で、実行中の `Query` またはトランザクションを強制終了できる。終了されたクライアントには `QUERY_CANCELLED` を返し、トランザクションはアボートする。
* 自分が開始したものだけが見えて強制終了できる。`admin` はすべてを見て強制終了でき、`monitor` はすべてを閲覧できる。

## 認証・権限

以下のビューは、`admin` と `monitor` ロールだけが閲覧できる（[システムビューの閲覧範囲](security.ja.md#システムビューの閲覧範囲)）。

### `system.tokens`

DB が発行したトークンごとに 1 行を返す（[DB が発行するトークン](security.ja.md#db-が発行するトークン)）。トークンの値自体は表示しない。

| 列 | 型 | 内容 |
| --- | --- | --- |
| `name` | `STRING` | トークン名 |
| `role_name` | `STRING` | 結び付けられたロール |
| `created_at` | `TIMESTAMP` | 作成日時 |
| `expires_at` | `Nullable(TIMESTAMP)` | 有効期限 |
| `last_used_at` | `Nullable(TIMESTAMP)` | 最後に使われた日時 |

### `system.token_issuers`

登録済みの外部 JWT 発行元ごとに 1 行を返す（[外部の認証基盤が発行する JWT](security.ja.md#外部の認証基盤が発行する-jwt)）。

| 列 | 型 | 内容 |
| --- | --- | --- |
| `name` | `STRING` | 発行元の名前 |
| `issuer` | `STRING` | 検証する `iss` クレームの値 |
| `jwks_url` | `STRING` | 公開鍵（JWKS）の取得先 URL |
| `audience` | `STRING` | 検証する `aud` クレームの値 |
| `role_claim` | `STRING` | ロールを取り出すクレーム名 |
| `tenant_claim` | `STRING` | テナント ID を取り出すクレーム名 |

### `system.roles`

ロールごとに 1 行を返す（[権限](security.ja.md#権限)）。

| 列 | 型 | 内容 |
| --- | --- | --- |
| `name` | `STRING` | ロール名 |
| `built_in` | `BOOL` | 組み込みロールか |
| `member_of` | `Array(STRING)` | `GRANT <ロール> TO <このロール>` で、このロールに含めたロールの並び。このロールは、並びにあるロールの権限も持つ |
| `inherited_roles` | `Array(STRING)` | `member_of` をたどって届く、すべてのロールの並び |

### `system.grants`

`GRANT` で与えた権限ごとに 1 行を返す（[権限](security.ja.md#権限)）。

| 列 | 型 | 内容 |
| --- | --- | --- |
| `role_name` | `STRING` | 権限を与えられたロール |
| `privilege` | `STRING` | 権限。`GRANT` に書く形で表す（例：`'SELECT'`、`'CREATE SCHEMA'`、`'CROSS TENANT SELECT'`） |
| `object_type` | `Nullable(STRING)` | `'SCHEMA'`、`'TABLE'`、`'STREAM'`、`'CONSUMER'` のどれか。`ON` のない権限なら `NULL` |
| `schema_name` | `Nullable(STRING)` | 対象の名前空間。`ON` のない権限なら `NULL` |
| `object_name` | `Nullable(STRING)` | 対象のテーブル、Stream、Consumer の名前。`object_type` が `'SCHEMA'` の場合と、`ON` のない権限の場合は `NULL` |

* 1 つの `GRANT` に複数の権限を書いた場合は、権限ごとに 1 行になる。
* 組み込みのロールが持つ権限は、このビューに現れない。内容は[組み込みのロール](security.ja.md#組み込みのロール)にある。
* ロールに含めた別のロール（`GRANT <ロール> TO <ロール>`）は、このビューに現れない。[`system.roles`](#systemroles) に現れる。
* ロールが実際に使える権限は、そのロールの行と、`system.roles` の `inherited_roles` にあるロールの行を、合わせたものである。
