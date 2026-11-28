# SQL

## SQL のスコープ

既存 OSS パーサ（例：`vitess/sqlparser` / `sqlparser-rs`）を拡張して用い、OLTP の実務に必要な範囲へ明確に絞る。

日常的に書く SQL は素直に書けるようにし、分析的な処理は、自身の Stream から専用の Read モデルへ非同期に投影する設計を推奨する。実装を複雑にするものや、実行時間が読めないものは持たない。

| 機能 | 扱い |
| --- | --- |
| 厳格な型定義、主キー、複合セカンダリインデックス、ユニーク制約、`CHECK` 制約、生成列（`STORED`）、`Array(T)` の列への multi-valued index、自動採番、ID 生成関数 | 採用 |
| `SELECT` の基本（`WHERE`、`ORDER BY`、`LIMIT` / `OFFSET`、`DISTINCT`、`GROUP BY` / `HAVING`、集計関数、`CASE`、`COALESCE`、`IN`、`LIKE`、`BETWEEN`、`IS [NOT] DISTINCT FROM`） | 採用 |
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
| 外部キー | 持たない。テナントをまたいだ参照の事故は、テナントキーの仕組みで防ぐ |
| 塊に分けて実行する、原子的でない更新と削除（TiDB の `BATCH` など） | 持たない。[トランザクションの上限](limits.ja.md#大きさと時間の上限)を超える量は、`WHERE id IN (SELECT id FROM ... LIMIT n)` のように対象を絞った文を繰り返す |

* `JOIN` は、書いた順に結合する。コストに基づいて並べ替えるオプティマイザは持たず、索引は自動で選ぶ。実行計画を予測できるようにするためである。結合するテーブルの数に上限は設けない。
* パラメータは `?` で、位置で指定する。
* 1つの `SqlStep` には1つの文だけを書ける。1つの文字列に複数の文は書けない。

## upsert

```sql
INSERT INTO counters (tenant_id, name, value) VALUES (?, ?, 1)
ON CONFLICT (name) DO UPDATE SET value = counters.value + excluded.value
RETURNING value;
```

* 書き方は PostgreSQL と SQLite と同じ `ON CONFLICT (<列>) DO NOTHING` / `DO UPDATE SET ... [WHERE ...]` とする。挿入しようとした値は `excluded.<列>` で参照する。
* 衝突を判定する列は、`DO NOTHING` のときだけ省略できる。省略すると、どのユニーク制約で衝突しても無視する。
* 返す件数は、挿入した行と更新した行の合計とする。`DO NOTHING` で無視した行は数えない。

## 自動採番

* `AUTO_INCREMENT` を宣言した列は、1 から 1 ずつ増える値で採番する。
* `TENANT BY` を宣言したテーブルでは、テナントごとに 1 から採番する。宣言していないテーブルでは、テーブル全体で採番する。
* 欠番が生じることがある。番号に穴が空かないことは保証しない。
* 採番はトランザクションの実行時にリーダーが行い、その結果をログに記録する。

## `last_insert_value`

```sql
INSERT INTO invoices (amount) VALUES (?);
INSERT INTO invoice_lines (invoice_id, item) VALUES (last_insert_value(invoices.id), ?);
```

* そのトランザクションの中で、その時点までに、指定したテーブルへ最後に追加した行の、指定した列の値を返す。
* 引数には列を直接書く。
* そのトランザクションで、まだそのテーブルに行を追加していなければエラーとする。
* 一つの文で複数の行を追加した場合は、最後の行の値を返す。

## ID 生成関数

```sql
CREATE TABLE orders (
  id     UUID DEFAULT uuidv7(),
  amount DECIMAL(12, 2),
  PRIMARY KEY (id)
);
```

* `uuidv7()` は、生成時刻の順に並ぶ UUID を返す。インスタンス全体で単調に増えることを保証する。
* `uuidv4()` は、完全にランダムな UUID を返す。
* どちらも、リーダーが生成した値をログに記録する。

## 生成列

```sql
CREATE TABLE orders (
  id       UUID DEFAULT uuidv7(),
  body     JSON,
  customer STRING AS (body->>'customer_id') STORED,
  PRIMARY KEY (id)
);
CREATE INDEX orders_by_customer ON orders (customer);
```

* `AS (<式>) STORED` で、同じ行の他の列から計算した値を持つ列を宣言できる。値は書き込みのときに計算して保存する。
* 生成列には、値を直接書き込めない。
* 式に使えるのは、同じ行の列と、決定論的な関数だけとする。`NOW()`、`uuidv7()`、`uuidv4()` は使えない。
* 生成列には索引を張れる。JSON の中の値や配列に索引を張る手段として使う。
