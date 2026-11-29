# SQL

この文書は、OsmiaDB の SQL で書ける文の全体像、標準 SQL のスコープ、実行規則、および `upsert` を定める。各機能の構文の詳細は、それぞれの仕様書にある。

## 文の一覧

OsmiaDB は、標準 SQL のクエリ・DML・DDL に加えて、Stream・Consumer・テナント・認証・運用を操作する独自の SQL 文を持つ。

| 区分 | 主な文 | トランザクションでの扱い | 仕様の正本 |
| --- | --- | --- | --- |
| **クエリ** | `SELECT`（テーブル、`FROM <stream>`、`dead_letters()`、`scheduled_events()`、`system.*` ビュー）、`EXPLAIN` | `Query` RPC・トランザクションの両方で実行可 | [SQL のスコープ](#sql-のスコープ)、[Stream を読む](streams.ja.md#stream-を読む)、[システムビュー](system-views.ja.md) |
| **テーブル DML** | `INSERT`（`ON CONFLICT` を含む）、`UPDATE`、`DELETE`、`TRUNCATE TABLE [FOR TENANT ...]` | トランザクション内で他の DML と混在可 | [`upsert`](#upsert)、[テナント](tenants.ja.md#truncate-と-purge) |
| **Stream / Consumer 操作（DML）** | `EMIT`、`CANCEL`、`ACK` / `NAK` / `TERM`、`REDRIVE CONSUMER`、`SEEK CONSUMER`、`TRUNCATE STREAM [FOR TENANT ...]`、`PURGE TENANT` | 同上（DDL ではないためテーブル更新と原子的に確定可） | [Stream](streams.ja.md)、[Consumer](consumers.ja.md)、[テナント](tenants.ja.md#truncate-と-purge) |
| **DDL** | `CREATE / DROP SCHEMA`、`CREATE / ALTER / DROP TABLE`（`TENANT BY` を含む）、`CREATE / DROP INDEX`、`CREATE / ALTER / DROP STREAM`、`CREATE / ALTER / DROP CONSUMER`（`IN BACKGROUND` を含む） | DML と同一トランザクション不可 | [オブジェクトと名前空間](objects.ja.md)、[テーブル](tables.ja.md)、[Stream](streams.ja.md)、[Consumer](consumers.ja.md)、[スキーマの変更](schema-changes.ja.md) |
| **認証・権限** | `CREATE / DROP ROLE`、`GRANT`、`REVOKE`、`CREATE / DROP TOKEN`、`CREATE / ALTER / DROP TOKEN ISSUER` | DDL と同じく DML と同一トランザクション不可 | [認証と権限](security.ja.md) |
| **運用制御** | `PAUSE / RESUME / CANCEL JOB`、`CANCEL QUERY` | 単独実行（トランザクション外） | [ジョブ](schema-changes.ja.md#ジョブ)、[`system.queries` と `CANCEL QUERY`](system-views.ja.md#systemqueries-と-cancel-query) |
| **トランザクション制御** | `BEGIN [FOR TENANT ...]`、`COMMIT`、`ROLLBACK` | CLI 等での対話型トランザクション制御用（`ExecuteTx` の `SqlStep` には書けない） | [テナント](tenants.ja.md#対話型トランザクションでの指定)、[API](api.ja.md) |

## SQL のスコープ

SQL の構文は、OLTP の実務に必要な範囲へ明確に絞る。

日常的に書く SQL は素直に書けるようにし、分析的な処理は、自身の Stream から専用の Read モデルへ非同期に投影する設計を推奨する。実装を複雑にするものや、実行時間が読めないものは持たない。

| 機能 | 扱い |
| --- | --- |
| 厳格な型定義、主キー、複合セカンダリ索引、ユニーク制約、`CHECK` 制約、生成列（`STORED`）、`Array(T)` の列への multi-valued index、自動採番 | 採用（[テーブル](tables.ja.md)） |
| 演算子、条件式、組み込み関数、集計関数、ID 生成関数、`last_insert_value()` | 採用（[式と関数](expressions.ja.md)） |
| `SELECT` の基本（`WHERE`、`ORDER BY`、`LIMIT` / `OFFSET`、`DISTINCT`、`GROUP BY` / `HAVING`） | 採用 |
| `JOIN` | `INNER`、`LEFT`、`CROSS` を採用。`RIGHT` と `FULL` は持たない |
| サブクエリ（`IN`、`EXISTS`、スカラー。相関するものを含む） | 採用。相関を外して結合に書き換えるような最適化はしない |
| `WITH`（共通テーブル式） | 再帰しないものだけを採用。木構造は、経路を列に持つ（materialized path）などの設計で表す |
| `UNION` / `UNION ALL`、`INSERT ... SELECT`、`RETURNING`（`INSERT`、`UPDATE`、`DELETE`） | 採用 |
| upsert（`INSERT ... ON CONFLICT`） | 採用（下記） |
| `EXPLAIN` | 採用。使う索引に加えて、競合の判定に含まれる、読んだ範囲も表示する（[競合の条件](transactions.ja.md#競合の条件)） |
| ウィンドウ関数、再帰する `WITH`、`MERGE` | 持たない |
| `UPDATE ... FROM`、`DELETE ... USING` | 持たない。サブクエリで書く |
| `SELECT ... FOR UPDATE` / `SKIP LOCKED` | 持たない。Serializable なのでロックは要らず、キューは Stream で作る |
| ビュー、トリガー、ストアドプロシージャ、ユーザー定義関数、一時テーブル、シーケンス | 持たない。トリガーの役目は `EMIT` と Consumer が担い、ロジックはアプリに置く |
| 外部キー | 持たない（[外部キー](tables.ja.md#外部キー)） |
| 塊に分けて実行する、原子的でない更新と削除 | 持たない。[トランザクションの上限](limits.ja.md#大きさと時間の上限)を超える量は、`WHERE id IN (SELECT id FROM ... LIMIT n)` のように対象を絞った文を繰り返す |

## 実行規則

* `JOIN` は書いた順に結合する。コストに基づいて結合順を並べ替えるオプティマイザは持たず、索引は自動で選ぶ。実行計画を予測できるようにするためである。結合するテーブルの数に上限は設けない。
* パラメータは `?` で位置指定する。
* 1 つの `SqlStep` には 1 つの文だけを書ける。1 つの文字列に複数の文は書けない。

## upsert

```sql
INSERT INTO counters (tenant_id, name, value) VALUES (?, ?, 1)
ON CONFLICT (name) DO UPDATE SET value = counters.value + excluded.value
RETURNING value;
```

* 構文は `ON CONFLICT (<列>) DO NOTHING` および `ON CONFLICT (<列>) DO UPDATE SET ... [WHERE ...]` とする。挿入しようとした値は `excluded.<列>` で参照する。
* `TENANT BY` を宣言したテーブルでは、`ON CONFLICT (<列>)` にテナントキーの列は含めず、主キーやユニーク制約で宣言した列を書く。
* 衝突を判定する列は、`DO NOTHING` のときだけ省略できる。省略すると、どのユニーク制約で衝突しても無視する。
* 1 つの `INSERT` 文の中で同じキーの行を複数回更新しようとした場合は、エラーとする。
* 返す件数は、挿入した行と更新した行の合計とする。`DO NOTHING` で無視した行は数えない。
