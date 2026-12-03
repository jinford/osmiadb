# システムビュー

システムビューは、予約された読み取り専用の名前空間 `system` に配置する仮想テーブルである。標準の `SELECT` クエリで参照でき、主要な監視指標は `/metrics`（Prometheus 形式）からも取得できる（[監視指標](operations.ja.md#監視指標)）。

* `system` 名前空間はシステムが予約しており、オブジェクトの作成・変更・削除や `DROP SCHEMA system` はできない（[オブジェクトと名前空間](objects.ja.md#インスタンスと名前空間)）。
* 全体集計のビューとテナント別のビューを分けることで、`SUM()` による二重計上を防ぐ。
* 認証情報ごとの閲覧権限と見える行の範囲は、[システムビューの閲覧範囲](security.ja.md#システムビューの閲覧範囲)にある。

## サーバー・クラスタ

### `system.server`

常に 1 行を返す。

<!-- defgen begin: defs/systemviews.txtpb#server -->
| 列 | 型 | 内容 |
| --- | --- | --- |
| `version` | `STRING` | The version of the server (for example `'26.2'`) |
| `format_version` | `UINT64` | The version of the disk format that the server writes now |
| `feature_level` | `UINT64` | The finalized feature level |
| `finalized` | `BOOL` | Whether the server has switched to the format of the current binary |
| `min_downgrade_version` | `STRING` | The oldest release that the server can go back to |
| `tzdata_version` | `STRING` | The version of the rules of the time zones (for example `'2026a'`) |
| `unicode_version` | `STRING` | The version of the Unicode data (for example `'16.0'`) |
| `disk_free_bytes` | `Nullable(UINT64)` | The free space of the data directory, in bytes. `NULL` for a server that started with `--in-memory`, which has no data directory |
| `disk_write_stop_bytes` | `UINT64` | The threshold at which the server refuses writes, in bytes |
| `disk_space_low` | `BOOL` | Whether the free space will reach the threshold at which the server refuses writes within 72 hours, if the use keeps growing at the current rate |
| `backup_pending_wal_bytes` | `UINT64` | The amount of WAL that the backup has not sent, in bytes |
| `backup_lag` | `Nullable(INTERVAL)` | The delay since the last send of the backup completed. `NULL` when no backup is set |
| `in_memory` | `BOOL` | Whether the server started with `--in-memory` |
| `memory_limit_bytes` | `Nullable(UINT64)` | The memory limit of the Go runtime, in bytes. `NULL` when there is no limit |
<!-- defgen end: defs/systemviews.txtpb#server -->

* `tzdata_version` のタイムゾーンの規則と、`unicode_version` の Unicode のデータは、[組み込みのデータ](operations.ja.md#組み込みのデータ)にある。
* `disk_space_low` の見込みは、[ディスクの空きと書き込みの失敗](operations.ja.md#ディスクの空きと書き込みの失敗)にある。
* `--in-memory` での起動は、[開発とテスト](operations.ja.md#開発とテスト)にある。
* `memory_limit_bytes` の上限は、[メモリの上限](operations.ja.md#メモリの上限)にある。

### `system.cluster`

クラスタの各ノードにつき 1 行を返す。単一ノード構成では自ノードの 1 行を返す（[高可用性構成](high-availability.ja.md)）。

<!-- defgen begin: defs/systemviews.txtpb#cluster -->
| 列 | 型 | 内容 |
| --- | --- | --- |
| `node_id` | `STRING` | The ID of the node |
| `raft_address` | `STRING` | The address for the communication between the nodes |
| `client_address` | `STRING` | The address for clients |
| `role` | `STRING` | `'LEADER'` or `'FOLLOWER'` |
| `healthy` | `BOOL` | Whether the node gave a recent response |
| `last_contact_at` | `Nullable(TIMESTAMP)` | The last time at which a response from the leader was confirmed |
| `log_lag_entries` | `UINT64` | The lag behind the log of the leader, in entries |
| `disk_free_bytes` | `UINT64` | The free space of the data directory of the node, in bytes |
<!-- defgen end: defs/systemviews.txtpb#cluster -->

* 各ノードの `disk_free_bytes` は、[ディスクの空き](high-availability.ja.md#ディスクの空き)にある。

### `system.shards`

クラスタ内の各シャード（Meta、Shard 0、および各 Data Shard）の配置ごとに 1 行を返す（[シャードとテナント配置](high-availability.ja.md#シャードとテナント配置)）。

このビューは、`admin` と `monitor` ロールだけが閲覧できる（[システムビューの閲覧範囲](security.ja.md#システムビューの閲覧範囲)）。`pinned_tenant` が、専用のシャードを持つテナントの ID を示すので、他の認証情報に、テナントの存在が分からないようにするためである。

<!-- defgen begin: defs/systemviews.txtpb#shards -->
| 列 | 型 | 内容 |
| --- | --- | --- |
| `shard_id` | `STRING` | The ID of the shard (`'meta'`, `'shard_0'`, `'shard_1'`, and so on) |
| `epoch` | `UINT64` | The `epoch` of the current `ShardMap` |
| `bucket_start` | `Nullable(UINT64)` | The start of the range of the virtual buckets that the shard serves, included. `NULL` for Meta, Shard 0, and a shard dedicated to a pinned tenant |
| `bucket_end` | `Nullable(UINT64)` | The end of the range of the virtual buckets that the shard serves, not included. `NULL` for the same shards as `bucket_start` |
| `pinned_tenant` | `Nullable(STRING)` | The tenant ID that the shard is dedicated to. `NULL` for any other shard |
| `leader_node_id` | `Nullable(STRING)` | The node ID of the current leader. `NULL` when the shard has no leader |
| `replicas` | `Array(STRING)` | The node IDs of the nodes that have a replica |
| `learners` | `Array(STRING)` | The node IDs of the read-only learners |
| `splitting` | `BOOL` | Whether a split of the shard is in progress |
<!-- defgen end: defs/systemviews.txtpb#shards -->

### `system.settings`

答えたノードの、有効なサーバーの設定項目ごとに 1 行を返す（[起動と設定](operations.ja.md#起動と設定)）。高可用性構成では、リーダーの設定である。

<!-- defgen begin: defs/systemviews.txtpb#settings -->
| 列 | 型 | 内容 |
| --- | --- | --- |
| `name` | `STRING` | The name of the flag without `--` (for example `'data-dir'`) |
| `value` | `Nullable(STRING)` | The value in effect. `NULL` when there is no value |
| `source` | `STRING` | Where the value came from: `'DEFAULT'`, `'FLAG'`, `'ENV'`, or `'FILE'` |
<!-- defgen end: defs/systemviews.txtpb#settings -->

* `--admin-token` は、含めない。秘密の値だからである（[エラーとログに書かないもの](errors-and-logs.ja.md#エラーとログに書かないもの)）。

## テーブル・スキーマ

### `system.schemas`

名前空間ごとに 1 行を返す。`public` と `system` も含む。

<!-- defgen begin: defs/systemviews.txtpb#schemas -->
| 列 | 型 | 内容 |
| --- | --- | --- |
| `schema_name` | `STRING` | The namespace |
| `built_in` | `BOOL` | Whether the namespace is built in (`public`, `system`) |
<!-- defgen end: defs/systemviews.txtpb#schemas -->

### `system.tables`

テーブルごとに 1 行を返す。

<!-- defgen begin: defs/systemviews.txtpb#tables -->
| 列 | 型 | 内容 |
| --- | --- | --- |
| `schema_name` | `STRING` | The namespace |
| `table_name` | `STRING` | The name of the table |
| `tenant_column` | `Nullable(STRING)` | The name of the column that `TENANT BY` declares. `NULL` for a table that does not declare `TENANT BY` |
| `row_count` | `UINT64` | The number of the rows (an estimate) |
| `size_bytes` | `UINT64` | The total size of the table and its indexes, in bytes |
| `table_kind` | `STRING` | `'STANDARD'` (a standard table) or `'APPEND_ONLY'` (an Append-Only table) |
| `time_index_column` | `Nullable(STRING)` | The `TIME INDEX` column of an Append-Only table. `NULL` for a standard table |
| `ttl_interval` | `Nullable(INTERVAL)` | The period of the `TTL` of an Append-Only table. `NULL` when it has no `TTL`, and for a standard table |
<!-- defgen end: defs/systemviews.txtpb#tables -->

### `system.table_tenants`

`TENANT BY` を宣言したテーブルとテナントの組ごとに 1 行を返す。

<!-- defgen begin: defs/systemviews.txtpb#table_tenants -->
| 列 | 型 | 内容 |
| --- | --- | --- |
| `schema_name` | `STRING` | The namespace |
| `table_name` | `STRING` | The name of the table |
| `tenant` | `STRING` | The tenant ID |
| `row_count` | `UINT64` | The number of the rows (an estimate) |
| `size_bytes` | `UINT64` | The size, in bytes |
<!-- defgen end: defs/systemviews.txtpb#table_tenants -->

### `system.columns`

テーブルの列ごとに 1 行を返す。

<!-- defgen begin: defs/systemviews.txtpb#columns -->
| 列 | 型 | 内容 |
| --- | --- | --- |
| `schema_name` | `STRING` | The namespace |
| `table_name` | `STRING` | The name of the table |
| `column_name` | `STRING` | The name of the column |
| `ordinal_position` | `UINT64` | The position of the column (counted from 1) |
| `data_type` | `STRING` | The name of the type (for example `'INT64'`, `'Nullable(STRING)'`, `'DECIMAL(12, 2)'`) |
| `default_expr` | `Nullable(STRING)` | The `DEFAULT` expression. `NULL` when none is given |
| `generated_expr` | `Nullable(STRING)` | The expression of a generated column. `NULL` for an ordinary column |
| `auto_increment` | `BOOL` | Whether `AUTO_INCREMENT` is declared |
<!-- defgen end: defs/systemviews.txtpb#columns -->

### `system.indexes`

テーブルのセカンダリ索引ごとに 1 行を返す。

<!-- defgen begin: defs/systemviews.txtpb#indexes -->
| 列 | 型 | 内容 |
| --- | --- | --- |
| `schema_name` | `STRING` | The namespace |
| `table_name` | `STRING` | The name of the table |
| `index_name` | `STRING` | The name of the index |
| `columns` | `Array(STRING)` | The columns of the index, in order (a descending column has `DESC`) |
| `multi_valued` | `BOOL` | Whether it is a multi-valued index of an `Array(T)` |
| `key_encoding_version` | `UINT64` | The version of the encoding of the keys of the entries of the index |
<!-- defgen end: defs/systemviews.txtpb#indexes -->

* `key_encoding_version` の版は、[キーの符号化の版](architecture.ja.md#キーの符号化の版)にある。

### `system.constraints`

テーブルの制約（主キー・ユニーク制約・`CHECK` 制約）ごとに 1 行を返す。

<!-- defgen begin: defs/systemviews.txtpb#constraints -->
| 列 | 型 | 内容 |
| --- | --- | --- |
| `schema_name` | `STRING` | The namespace |
| `table_name` | `STRING` | The name of the table |
| `constraint_name` | `STRING` | The name of the constraint |
| `constraint_type` | `STRING` | `'PRIMARY_KEY'`, `'UNIQUE'`, or `'CHECK'` |
| `definition` | `STRING` | The columns of the constraint in order, or the condition of `CHECK` |
| `key_encoding_version` | `Nullable(UINT64)` | The version of the encoding of the keys. For a primary key, the version of the rows of the table. For a unique constraint, the version of its entries. `NULL` for a `CHECK` constraint |
<!-- defgen end: defs/systemviews.txtpb#constraints -->

* `key_encoding_version` の版は、[キーの符号化の版](architecture.ja.md#キーの符号化の版)にある。

### `system.columnar_parts`

Columnar Store が保持する有効な `.cpart` ファイルごとに 1 行を返す（[列指向ストレージ](columnar-storage.ja.md)）。

<!-- defgen begin: defs/systemviews.txtpb#columnar_parts -->
| 列 | 型 | 内容 |
| --- | --- | --- |
| `shard_id` | `STRING` | The ID of the shard |
| `schema_name` | `STRING` | The namespace |
| `table_name` | `STRING` | The name of the Append-Only table |
| `partition_date` | `DATE` | The day of the time partition, in UTC |
| `part_name` | `STRING` | The name of the `.cpart` file (its SHA-256) |
| `row_count` | `UINT64` | The number of the rows in the part |
| `size_bytes` | `UINT64` | The size of the file of the part, in bytes |
| `min_time` | `TIMESTAMP` | The smallest `TIME INDEX` value in the part |
| `max_time` | `TIMESTAMP` | The largest `TIME INDEX` value in the part |
| `has_deleted_data` | `BOOL` | Whether the part holds data that `PURGE TENANT` or `DROP COLUMN` left for a rewrite |
<!-- defgen end: defs/systemviews.txtpb#columnar_parts -->

## Stream・Consumer

### `system.streams`

Stream ごとに 1 行を返す。

<!-- defgen begin: defs/systemviews.txtpb#streams -->
| 列 | 型 | 内容 |
| --- | --- | --- |
| `schema_name` | `STRING` | The namespace |
| `stream_name` | `STRING` | The name of the Stream |
| `retention` | `STRING` | `'LIMITS'` or `'WORKQUEUE'` |
| `max_age` | `Nullable(INTERVAL)` | The setting `max_age`. `NULL` when there is no limit |
| `max_size_bytes` | `Nullable(UINT64)` | The setting `max_size`, in bytes. `NULL` when there is no limit |
| `max_size_per_tenant_bytes` | `Nullable(UINT64)` | The setting `max_size_per_tenant`, in bytes. `NULL` when there is no limit |
| `on_full` | `STRING` | `'REJECT'` or `'DROP_OLDEST'` |
| `cron` | `Nullable(STRING)` | The setting `cron`. `NULL` when it is not set |
| `cron_time_zone` | `STRING` | The setting `cron_time_zone` |
| `cron_next_at` | `Nullable(TIMESTAMP)` | The time at which the next tick is due. A time in the past means that the tick waits, because it cannot be emitted. `NULL` when `cron` is not set |
| `cron_blocked_reason` | `Nullable(STRING)` | Why the tick waits without being emitted: `'STREAM_FULL'` or `'DISK_FULL'`. `NULL` when it does not wait |
| `cron_last_scheduled_at` | `Nullable(TIMESTAMP)` | The scheduled time of the last tick that was emitted. `NULL` when none has been emitted |
| `cron_skipped_count` | `UINT64` | The total number of the ticks that were not emitted |
| `event_count` | `UINT64` | The number of the events that it holds |
| `size_bytes` | `UINT64` | The size of what it holds, in bytes |
| `utilization_pct` | `Nullable(FLOAT64)` | The use relative to `max_size` (0 to 100). `NULL` when there is no limit |
| `unmatched_count` | `UINT64` | The number of the events of a `'WORKQUEUE'` Stream that match the filter of no Consumer |
| `oldest_unmatched_age` | `Nullable(INTERVAL)` | The age of the oldest of those events. `NULL` when there is none |
<!-- defgen end: defs/systemviews.txtpb#streams -->

* `cron_skipped_count` が数える、出さなかった回は、[出す規則](streams.ja.md#出す規則)にある。

### `system.stream_tenants`

Stream とテナントの組ごとに 1 行を返す。テナントなしのイベントは `tenant IS NULL` となる。

<!-- defgen begin: defs/systemviews.txtpb#stream_tenants -->
| 列 | 型 | 内容 |
| --- | --- | --- |
| `schema_name` | `STRING` | The namespace |
| `stream_name` | `STRING` | The name of the Stream |
| `tenant` | `Nullable(STRING)` | The tenant ID. `NULL` for the events with no tenant |
| `event_count` | `UINT64` | The number of the events that it holds |
| `size_bytes` | `UINT64` | The size of what it holds, in bytes |
| `utilization_pct` | `Nullable(FLOAT64)` | The use relative to `max_size_per_tenant`. `NULL` for the row of the events with no tenant, and when there is no limit |
| `unmatched_count` | `UINT64` | The number of the events of a `'WORKQUEUE'` Stream that match no filter |
| `oldest_unmatched_age` | `Nullable(INTERVAL)` | The age of the oldest of those events |
<!-- defgen end: defs/systemviews.txtpb#stream_tenants -->

### `system.consumers`

Consumer ごとに 1 行を返す。

<!-- defgen begin: defs/systemviews.txtpb#consumers -->
| 列 | 型 | 内容 |
| --- | --- | --- |
| `schema_name` | `STRING` | The namespace |
| `consumer_name` | `STRING` | The name of the Consumer |
| `stream_schema` | `STRING` | The namespace of the Stream that it reads |
| `stream_name` | `STRING` | The name of the Stream that it reads |
| `filter` | `STRING` | The setting `filter` |
| `max_inflight_per_tenant` | `UINT64` | The setting `max_inflight_per_tenant` |
| `ack_wait` | `INTERVAL` | The setting `ack_wait` |
| `max_deliver` | `UINT64` | The setting `max_deliver` |
| `retry_delay_min` | `INTERVAL` | The setting `retry_delay_min` |
| `retry_delay_max` | `INTERVAL` | The setting `retry_delay_max` |
| `dead_letter_max_age` | `Nullable(INTERVAL)` | The setting `dead_letter_max_age`. `NULL` when there is no limit |
| `dead_letter_max_size_bytes` | `Nullable(UINT64)` | The setting `dead_letter_max_size`, in bytes. `NULL` when there is no limit |
| `worker_count` | `UINT64` | The number of the connected `Consume` streams |
| `lag_count` | `UINT64` | The number of the pending events |
| `inflight_count` | `UINT64` | The number of the events in process |
| `oldest_pending_age` | `Nullable(INTERVAL)` | How long the oldest pending event has waited. `NULL` when no event is pending |
| `blocked_ordering_keys` | `UINT64` | The number of the ordering keys that are stopped until the event before is settled |
| `dropped_unconsumed_count` | `UINT64` | The total number of the events that `max_age` or `DROP_OLDEST` removed before they were consumed |
| `dead_letter_count` | `UINT64` | The number of the events in the DLQ now |
| `dead_letter_size_bytes` | `UINT64` | The size of the DLQ now, in bytes |
| `dead_letter_dropped_count` | `UINT64` | The total number of the events that `dead_letter_max_age` or `dead_letter_max_size` removed from the DLQ |
| `state` | `STRING` | `'ACTIVE'` (delivering) or `'PAUSED'` (paused) |
| `paused_at` | `Nullable(TIMESTAMP)` | The time at which it was paused. `NULL` when it is not paused |
<!-- defgen end: defs/systemviews.txtpb#consumers -->

* `state` の `'PAUSED'` は、[一時停止](consumers.ja.md#一時停止)にある。

* 設定項目の意味は、[`CREATE CONSUMER`](consumers.ja.md#create-consumer)にある。`start_at` は、作成のときにだけ働くので、列を持たない。

### `system.consumer_tenants`

Consumer とテナントの組ごとに 1 行を返す。テナントなしのイベントは `tenant IS NULL` となる。

<!-- defgen begin: defs/systemviews.txtpb#consumer_tenants -->
| 列 | 型 | 内容 |
| --- | --- | --- |
| `schema_name` | `STRING` | The namespace |
| `consumer_name` | `STRING` | The name of the Consumer |
| `tenant` | `Nullable(STRING)` | The tenant ID. `NULL` for the events with no tenant |
| `lag_count` | `UINT64` | The number of the pending events |
| `inflight_count` | `UINT64` | The number of the events in process |
| `oldest_pending_age` | `Nullable(INTERVAL)` | How long the oldest pending event has waited |
| `blocked_ordering_keys` | `UINT64` | The number of the ordering keys that are stopped until an event is settled |
| `dead_letter_count` | `UINT64` | The number of the events in the DLQ now |
| `dead_letter_size_bytes` | `UINT64` | The size of the DLQ now, in bytes |
<!-- defgen end: defs/systemviews.txtpb#consumer_tenants -->

### `system.inflight`

処理中のイベントごとに 1 行を返す（[イベントの状態](consumers.ja.md#イベントの状態)）。

<!-- defgen begin: defs/systemviews.txtpb#inflight -->
| 列 | 型 | 内容 |
| --- | --- | --- |
| `schema_name` | `STRING` | The namespace of the Consumer |
| `consumer_name` | `STRING` | The name of the Consumer |
| `event_id` | `UUID` | The ID of the event |
| `seq` | `UINT64` | The `seq` in the Stream |
| `tenant` | `Nullable(STRING)` | The tenant ID. `NULL` for an event with no tenant |
| `ordering_key` | `Nullable(STRING)` | The ordering key |
| `deliver_count` | `UINT64` | The number of the deliveries so far |
| `delivered_at` | `TIMESTAMP` | The time of the last delivery |
| `ack_deadline_at` | `TIMESTAMP` | The deadline of the processing. While the event waits for redelivery, the time at which it is redelivered |
| `state` | `STRING` | `'INFLIGHT'` (delivered) or `'RETRY_WAITING'` (waiting for redelivery) |
<!-- defgen end: defs/systemviews.txtpb#inflight -->

## ジョブ・実行中クエリ

### `system.jobs`

ジョブごとに 1 行を返す（[ジョブ](jobs.ja.md)）。

<!-- defgen begin: defs/systemviews.txtpb#jobs -->
| 列 | 型 | 内容 |
| --- | --- | --- |
| `id` | `UUID` | The ID of the job |
| `kind` | `STRING` | `'DDL'` or `'DML'` |
| `tenant` | `Nullable(STRING)` | The tenant ID of the transaction that registered it. `NULL` when none was given |
| `statement` | `STRING` | The statement that registered it. For a DML job, the form with each literal replaced by `?`. The values of the parameters are not included |
| `state` | `STRING` | `'RUNNING'`, `'PAUSED'`, `'SUCCEEDED'`, `'FAILED'`, or `'KILLED'` |
| `processed_rows` | `UINT64` | The number of the processed rows. For a DML job, the number of the rows that the committed chunks updated, deleted, or inserted |
| `started_at` | `TIMESTAMP` | The time at which it started |
| `finished_at` | `Nullable(TIMESTAMP)` | The time at which it finished |
| `error` | `Nullable(STRING)` | The error when it failed |
| `role_names` | `Array(STRING)` | The roles of the credential that registered it |
| `token_name` | `Nullable(STRING)` | The name of the token issued by the DB that registered it. `NULL` for a JWT and without authentication |
| `token_issuer_name` | `Nullable(STRING)` | The name of the issuer of the JWT that registered it. `NULL` when it is not a JWT |
| `subject` | `Nullable(STRING)` | The `sub` of the JWT that registered it. `NULL` when it is not a JWT |
<!-- defgen end: defs/systemviews.txtpb#jobs -->

* DML のジョブの `statement` の形は、[文の形](#文の形)にある。

### `system.queries` と `KILL QUERY`

現在実行中の `Query`・一括トランザクション・対話型トランザクションごとに 1 行を返す。

<!-- defgen begin: defs/systemviews.txtpb#queries -->
| 列 | 型 | 内容 |
| --- | --- | --- |
| `id` | `UUID` | The ID of the run |
| `kind` | `STRING` | `'QUERY'`, `'BATCH_TX'`, or `'INTERACTIVE_TX'` |
| `tenant` | `Nullable(STRING)` | The tenant ID of the transaction or the query |
| `tag` | `Nullable(STRING)` | The `tag` of the request. `NULL` when it has none |
| `role_names` | `Array(STRING)` | The roles of the credential that runs it. For a JWT, only the roles that the DB has |
| `token_name` | `Nullable(STRING)` | The name of the token issued by the DB. `NULL` for a JWT and without authentication |
| `token_issuer_name` | `Nullable(STRING)` | The name of the issuer of the JWT (the `name` of `system.token_issuers`). `NULL` when it is not a JWT |
| `subject` | `Nullable(STRING)` | The `sub` of the JWT. `NULL` when it is not a JWT |
| `started_at` | `TIMESTAMP` | The time at which it started |
| `sql` | `STRING` | The SQL statement that runs (the first statement for a batch) |
<!-- defgen end: defs/systemviews.txtpb#queries -->

* `tag` は、[`tag`](api.ja.md#tag)にある。
* `token_issuer_name` の発行元は、[`system.token_issuers`](#systemtoken_issuers)にある。

```sql
KILL QUERY <式>;
```

```sql
SELECT * FROM system.queries;
KILL QUERY ?;
```

* `<式>` は、実行 ID を表す `UUID` の式である。
* `KILL QUERY` は、運用制御の文であり、`Control` RPC で送る（[文の送り方](sql.ja.md#文の送り方)）。
* `KILL QUERY` で、実行中の `Query` またはトランザクションを強制終了できる。終了されたクライアントには `QUERY_KILLED` を返し、トランザクションはアボートする。
* 同じ認証情報（[認証情報の見分け方](security.ja.md#認証情報の見分け方)）が開始したものだけが見えて強制終了できる。`admin` はすべてを見て強制終了でき、`monitor` はすべてを閲覧できる。見えないものを名指しした場合のエラーは、[トランザクションの外の RPC](tenants.ja.md#トランザクションの外の-rpc)にある。

## 文の統計

### `system.statement_stats`

実行した SQL 文を集計して返す。`tag`、文の形、10 分の区切り、結果（`grpc_code` と `reason`）の組ごとに 1 行を返す。SQL の文ごとの記録をログに出さない理由は、[伝える手段](errors-and-logs.ja.md#伝える手段)にある。

このビューは、`admin` と `monitor` ロールだけが閲覧できる（[システムビューの閲覧範囲](security.ja.md#システムビューの閲覧範囲)）。

<!-- defgen begin: defs/systemviews.txtpb#statement_stats -->
| 列 | 型 | 内容 |
| --- | --- | --- |
| `period_start` | `TIMESTAMP` | The start of the period |
| `tag` | `Nullable(STRING)` | The `tag` of the request. `NULL` when it has none |
| `fingerprint` | `Nullable(STRING)` | The ID of the form of the statement |
| `statement` | `Nullable(STRING)` | The normalized statement |
| `statement_truncated` | `BOOL` | Whether `statement` was truncated |
| `grpc_code` | `STRING` | The name of the gRPC code of the result of the runs. `'OK'` for the rows of the runs that succeeded |
| `reason` | `Nullable(STRING)` | The `reason` of the failure. `NULL` for the rows of the runs that succeeded, and for the rows of the failures with no `reason` |
| `execution_count` | `UINT64` | The number of the runs |
| `total_time_us` | `UINT64` | The total time of the runs (microseconds) |
| `max_time_us` | `UINT64` | The longest time of a run (microseconds) |
| `max_time_trace_id` | `STRING` | The trace ID of the run that took the longest |
| `total_count` | `UINT64` | The total of the counts of the statements |
| `max_value_bytes` | `UINT64` | The size of the largest value that an expression computed in one run, in bytes |
| `max_memory_bytes` | `UINT64` | The largest working memory that the statement used in one run, in bytes |
<!-- defgen end: defs/systemviews.txtpb#statement_stats -->

* `tag` は、[`tag`](api.ja.md#tag)にある。
* `reason` は、[エラー](api.ja.md#エラー)にある。
* `max_time_trace_id` で、ログと突き合わせる（[エラーとログの突き合わせ](errors-and-logs.ja.md#エラーとログの突き合わせ)）。
* `total_count` が足し合わせる件数は、[文の結果](sql.ja.md#文の結果)にある。
* `max_value_bytes` と `max_memory_bytes` を比べる上限は、[大きさと時間の上限](limits.ja.md#大きさと時間の上限)にある。

```sql
-- 直近 1 時間で、実行時間の合計が大きい文
SELECT tag, statement, sum(execution_count), sum(total_time_us)
FROM system.statement_stats
WHERE period_start >= NOW() - INTERVAL '1 hour'
GROUP BY tag, fingerprint, statement
ORDER BY sum(total_time_us) DESC
LIMIT 20;

-- 1 つの処理が実行した文と、その失敗
SELECT statement, reason, sum(execution_count)
FROM system.statement_stats
WHERE tag = 'checkout.create_order' AND period_start >= NOW() - INTERVAL '1 day'
GROUP BY fingerprint, statement, reason;
```

### 数え方

* 対象は、`Query`、一括トランザクション、対話型トランザクションで実行した SQL 文である。構造化 `EmitMutation` と `Settlement` は、文ではないので数えない。`Control` で送った文も、数えない。
* 一括トランザクションをサーバーが自動でやり直した場合は、やり直した実行も数える（[一括トランザクションのやり直し](transactions.ja.md#一括トランザクションのやり直し)）。競合の多い文が、回数と時間に表れるようにするためである。
* 実行時間は、サーバーが文の実行を始めてから終えるまでの時間である。コミットの時間は含まない。`Query` では、結果を返し終えるまでを含む。
* 失敗として数えるのは、文の実行で起きた失敗だけである。コミットのときの失敗（`TX_CONFLICT` など）は、1 つの文に結び付かないので数えない。
* `grpc_code` と `reason` の値は、[`osmia_rpc_requests_total`](operations.ja.md#監視指標) のラベルと同じ意味である。

### 文の形

文の形は、文を次のように正規化したものである。

* リテラルを `?` に置き換える。型付きリテラル（`DATE '...'` など）は、全体を `?` に置き換える。`TRUE`、`FALSE`、`NULL` は置き換えない。
* 要素がリテラルとパラメータだけのリスト（`IN (...)`、`ARRAY[...]`）は、要素の数にかかわらず `?, ...` と書く。`VALUES` に同じ形の行が続く場合は、2 行目からを `...` と書く。
* キーワード、組み込み関数の名前、型の名前を、大文字にそろえる。
* コメントと、文の終わりの `;` を除く。字句の間の空白を 1 つにする。

正規化した文は、次のように列に入れる。

* `fingerprint` は、正規化した文のハッシュである。
* `statement` には、正規化した文の先頭を、上限（[大きさと時間の上限](limits.ja.md#大きさと時間の上限)）まで入れる。切り詰めた場合は、`statement_truncated` を `TRUE` にする。

### 区切りと上限

* 区切りは 10 分で、UTC の時刻に合わせる。進行中の区切りも返す。
* 1 つの区切りで記録する `tag` と文の形の組の数には、上限がある（[大きさと時間の上限](limits.ja.md#大きさと時間の上限)）。上限を超えてから初めて現れた組の実行は、「その他」の行にまとめる。黙って捨てない（[明示的であり、驚かせない](../principles.ja.md#明示的であり驚かせない)）。
* 「その他」の行は、`tag`、`fingerprint`、`statement` が `NULL` である。
* 保持する期間と容量には、上限がある（[大きさと時間の上限](limits.ja.md#大きさと時間の上限)）。容量の上限を超えた場合は、期間に満たなくても、古い区切りから消す。

### 保存

* 集計は、リーダーが 1 分ごとに確定エントリとして保存する（[責務と、その境界](architecture.ja.md#責務とその境界)）。再起動のあとも、リーダーが替わったあとも残る。
* リーダーのプロセスが突然止まった場合は、保存していない最大 1 分ぶんが失われる。
* `DISK_FULL` で書き込みを断っている間は、保存しない（[ディスクの空きと書き込みの失敗](operations.ja.md#ディスクの空きと書き込みの失敗)）。その間に終わった区切りは残らない。進行中の区切りは、ビューで見える。

## 認証・権限

以下のビューは、`admin` と `monitor` ロールだけが閲覧できる（[システムビューの閲覧範囲](security.ja.md#システムビューの閲覧範囲)）。

### `system.tokens`

DB が発行したトークンごとに 1 行を返す（[DB が発行するトークン](security.ja.md#db-が発行するトークン)）。トークンの値自体は表示しない。

<!-- defgen begin: defs/systemviews.txtpb#tokens -->
| 列 | 型 | 内容 |
| --- | --- | --- |
| `name` | `STRING` | The name of the token |
| `role_name` | `STRING` | The role that it is bound to |
| `created_at` | `TIMESTAMP` | The time at which it was created |
| `expires_at` | `Nullable(TIMESTAMP)` | The time at which it expires |
| `last_used_at` | `Nullable(TIMESTAMP)` | The time at which it was last used |
<!-- defgen end: defs/systemviews.txtpb#tokens -->

### `system.token_issuers`

登録済みの外部 JWT 発行元ごとに 1 行を返す（[外部の認証基盤が発行する JWT](security.ja.md#外部の認証基盤が発行する-jwt)）。

<!-- defgen begin: defs/systemviews.txtpb#token_issuers -->
| 列 | 型 | 内容 |
| --- | --- | --- |
| `name` | `STRING` | The name of the issuer |
| `issuer` | `STRING` | The value of the claim `iss` that the server checks |
| `jwks_url` | `STRING` | The URL from which the server fetches the public keys (JWKS) |
| `audience` | `STRING` | The value of the claim `aud` that the server checks |
| `role_claim` | `STRING` | The name of the claim from which the server takes the role |
| `tenant_claim` | `STRING` | The name of the claim from which the server takes the tenant ID |
| `jwks_fetch_failing` | `BOOL` | Whether the last fetch of the public keys (JWKS) failed. The server goes on checking with the keys that it has |
| `jwks_fetched_at` | `Nullable(TIMESTAMP)` | The last time at which a fetch of the public keys succeeded. `NULL` when none has succeeded yet |
<!-- defgen end: defs/systemviews.txtpb#token_issuers -->

### `system.roles`

ロールごとに 1 行を返す（[権限](security.ja.md#権限)）。

<!-- defgen begin: defs/systemviews.txtpb#roles -->
| 列 | 型 | 内容 |
| --- | --- | --- |
| `name` | `STRING` | The name of the role |
| `built_in` | `BOOL` | Whether it is a built-in role |
| `member_of` | `Array(STRING)` | The roles that `GRANT <role> TO <this role>` made this role a member of. This role also has the privileges of these roles |
| `inherited_roles` | `Array(STRING)` | Every role that `member_of` reaches |
<!-- defgen end: defs/systemviews.txtpb#roles -->

### `system.grants`

`GRANT` で与えた権限ごとに 1 行を返す（[権限](security.ja.md#権限)）。

<!-- defgen begin: defs/systemviews.txtpb#grants -->
| 列 | 型 | 内容 |
| --- | --- | --- |
| `role_name` | `STRING` | The role that has the privilege |
| `privilege` | `STRING` | The privilege, as `GRANT` writes it (for example `'SELECT'`, `'CREATE SCHEMA'`, `'CROSS TENANT SELECT'`) |
| `object_type` | `Nullable(STRING)` | `'SCHEMA'`, `'TABLE'`, `'STREAM'`, or `'CONSUMER'`. `NULL` for a privilege with no `ON` |
| `schema_name` | `Nullable(STRING)` | The namespace of the object. `NULL` for a privilege with no `ON` |
| `object_name` | `Nullable(STRING)` | The name of the table, the Stream, or the Consumer. `NULL` when `object_type` is `'SCHEMA'`, and for a privilege with no `ON` |
<!-- defgen end: defs/systemviews.txtpb#grants -->

* 1 つの `GRANT` に複数の権限を書いた場合は、権限ごとに 1 行になる。
* 組み込みのロールが持つ権限は、このビューに現れない。内容は[組み込みのロール](security.ja.md#組み込みのロール)にある。
* ロールに含めた別のロール（`GRANT <ロール> TO <ロール>`）は、このビューに現れない。[`system.roles`](#systemroles) に現れる。
* ロールが実際に使える権限は、そのロールの行と、`system.roles` の `inherited_roles` にあるロールの行を、合わせたものである。
