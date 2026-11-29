# ロードマップ

ロードマップは実装の順番であり、リリースの番号（[バージョンの付け方](design/operations.ja.md#バージョンの付け方)）とは関係しない。本番で使えるかどうかとも関係せず、それは安定版の宣言（[互換性](design/operations.ja.md#互換性)）で示す。

## Milestone 1：単一WAL・グループコミット・決定論的境界

* WALバイナリフォーマット、CRC検証、グループコミット（同期 `fsync`）、クラッシュリカバリ、スナップショット基盤。

## Milestone 2：リレーショナルState（KV投影）＋ 最小SQL ＋ Stream追記セグメント

* OSS SQLパーサの拡張、型の体系、PK・複合セカンダリ索引・ユニーク制約・`CHECK` 制約、オンラインのスキーマ変更（トランザクションの中の DDL を含む）とジョブ（DML のジョブを含む）、upsert、名前空間、`TENANT BY`、自動採番・`last_insert_value`・ID生成関数。
* `CREATE STREAM` / `CONSUMER`、`EMIT` 文、gRPC `ExecuteTx`（一括トランザクション＋構造化 `EMIT`＋冪等キー＋テナント ID の指定）、gRPC `Control`（運用制御の文）。

## Milestone 3：Consumerランタイム・公平スケジューラ・運用基盤

* Radix Tree ルーティング、gRPC `Consume`（Pull / クレジット制）、テナントごとの公平配信と `max_inflight_per_tenant`、`Transactional ACK`（`ACK` / `NAK` / `TERM`）、`receipt` の検証、DLQ退避と `REDRIVE`、`DELETE FROM dead_letters()`、順不同の `ACK` に対応したセグメントの回収とブロック単位コンパクション。
* 時刻指定の `EMIT`（`VISIBLE AT` / `NAMED`）と `CANCEL`、`scheduled_events()`。
* cron による合図（`cron` / `cron_time_zone`）と、Consumer の一時停止（`PAUSE CONSUMER` / `RESUME CONSUMER`）。
* `SEEK`、`TRUNCATE ... FOR TENANT`、`PURGE TENANT`。
* システムビュー＋最小CLI、認証と権限。

## Milestone 4：`SIGKILL` 耐性＆不変条件検証ハーネス

* 並列の更新・`EMIT`・公平消費・`SEEK` を回しながらプロセスをランダムに強制終了させ、[不変条件](design/architecture.ja.md#不変条件)が1件も破られないことを自動で検証する。
* このハーネスは以降の Milestone でも使い続け、新しく作った機能の不変条件を加えていく。

## Milestone 5：対話型トランザクション

* 対話型gRPCストリームトランザクション（`Transaction` RPC）、公式 SDK の `db.Transaction` と自動やり直し、公式ドライバ整備（Go `database/sql` ラッパー等）、`osmia migrate` と `osmia schema inspect`（[マイグレーション](design/migrations.ja.md)）。
* MVCC とコミット時の競合検証は、一括トランザクションのために Milestone 2 で作るので、ここで新しく作るのは主に対話型の RPC と SDK である。

## Milestone 6：バックアップと運用の道具

* S3 / R2 継続WALアーカイブ＆PITRリストア、DLQ CLI（`osmia dlq redrive`、`osmia dlq delete`、`--dry-run`）。

## Milestone 7：高可用性

* Log Layer の分散Raft化（3 台または 5 台のHA、自動フェイルオーバー、`InstallSnapshot` 統合、1台ずつのアップグレード）。

## 将来の検討事項

* 書き込み性能を水平に拡張するため、テナントを配置の最小単位として、複数の Raft グループに分割する。この場合、複数のテナントにまたがるトランザクションと、テナントなしのデータへの書き込みは、グループをまたぐ操作になる。
* クライアント証明書による認証（mTLS）。
* 依存先のレート制限に合わせて、Consumer ごとに配信の速さの上限を設ける。再投入に限らず、通常の配信にも必要になる（[再投入](design/consumers.ja.md#再投入)）。
* 期限を過ぎた行を、バックグラウンドで自動的に削除する（CockroachDB の行単位の TTL に当たる）。大量の削除の主な用途である、古いデータの削除に応える。
