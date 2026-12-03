# テーブル

Table と Stream の関係および名前空間の規則は、[オブジェクトと名前空間](objects.ja.md)にある。列に使える型は[型](types.ja.md)に、オンラインでの変更と削除は[スキーマの変更](schema-changes.ja.md)にある。

## `CREATE TABLE`

```sql
CREATE TABLE [IF NOT EXISTS] <テーブル> (
  { <列の定義> | <制約の定義> }, ...
) [TENANT BY <列>];
```

| 要素 | 構文 |
| --- | --- |
| `<列の定義>` | `<列> <型> [ DEFAULT <式> \| AUTO_INCREMENT \| AS (<式>) STORED ]` |
| `<制約の定義>` | `[CONSTRAINT <名前>] { PRIMARY KEY (<列>, ...) \| UNIQUE (<列>, ...) \| CHECK (<条件>) }` |

```sql
CREATE TABLE invoices (
  tenant_id  STRING,
  id         UUID DEFAULT uuidv7(),
  number     INT64 AUTO_INCREMENT,
  amount     DECIMAL(12, 2),
  status     STRING DEFAULT 'OPEN',
  deleted_at Nullable(TIMESTAMP),
  PRIMARY KEY (id),
  UNIQUE (number),
  CHECK (amount >= 0)
) TENANT BY tenant_id;
```

* 列は名前と型を持つ。列は既定で `NULL` を許さない（[NULL](types.ja.md#null)）。
* `DEFAULT <式>` で、挿入時に省略された場合の既定値を宣言できる。既定値には、定数式と `uuidv7()`、`uuidv4()`、`NOW()` を使える。同じ行の他の列は参照できない。
* `TENANT BY <列>` で、行をテナントに分けるテナントキーを宣言できる。規則は[宣言](tenants.ja.md#宣言)にある。

## 主キー

* すべてのテーブルは、`PRIMARY KEY` を 1 つ持たなければならない。主キーのないテーブルは作れない。
* 主キーは、単一の列でも複数の列（複合主キー）でもよい。
* 主キーに使える型は、[型の一覧と能力](types.ja.md#型の一覧と能力)に従う。`Nullable` の列は使えない。
* `TENANT BY` を宣言したテーブルでは、主キーはテナントごとに一意となる（[宣言](tenants.ja.md#宣言)）。
* 主キーの構成は、テーブルを作成した後に変更できない（[主キーと `TENANT BY`](schema-changes.ja.md#主キーと-tenant-by)）。
* 主キーの列の値自体は `UPDATE` で変更できる。ただし `TENANT BY` の列は変更できない（[トランザクションとテナント](tenants.ja.md#トランザクションとテナント)）。
* 主キーの大きさの上限は、[大きさと時間の上限](limits.ja.md#大きさと時間の上限)にある。

## 制約

制約には `CONSTRAINT <名前>` で名前を付けられる。省略した場合は DB が自動で名前を付ける。

* 制約は、文ごとに検証する。文が終わった時点の状態が制約を満たしていなければ、その文はエラーになる。文の途中の状態は検証しない。
  * 例：ユニーク制約のある列に対する `UPDATE t SET n = n + 1` は、途中で値が重なっても成功する。
  * DML のジョブでは、塊ごとに検証する（[処理のしかた](jobs.ja.md#処理のしかた)）。
* コミットまで検証を遅らせる仕組み（遅延制約）は持たない。2 つの行の値を入れ替える場合は、1 つの `UPDATE` 文で書く。
* 1 つの文が複数の制約に違反する場合に、どの違反を返すかは定めない。
* `CONSTRAINT` を書かない制約には、DB が次の名前を付ける。`_` で始まる制約の名前は DB が予約するので、ユーザーが付けた名前とは重ならない（[名前の規則](limits.ja.md#名前の規則)、[名前の一意性](objects.ja.md#名前の一意性)）。
  * 主キーは `_pkey` とする。
  * ユニーク制約は、`_` に続けて、制約の列の名前を書いた順に `_` でつなぎ、最後に `_key` を付ける。例：`UNIQUE (tenant_id, email)` は `_tenant_id_email_key` である。
  * `CHECK` 制約は、`_` に続けて、条件が参照する列の名前をテーブルの列の順に `_` でつなぎ、最後に `_check` を付ける。列を参照しない条件は `_check` である。
  * その名前の制約がすでにある場合は、名前の後に、空いている最も小さい 1 以上の数を付ける。例：`_email_key1`。
  * 付ける名前が名前の長さの上限を超える場合は、エラー（`INVALID_VALUE`）とする。`CONSTRAINT` で名前を付ければ、作れる。
  * 理由：プログラムは、エラーの `constraint` で分岐する。名前を前もって知れるようにするためである。長すぎる名前を切り詰めないのは、切り詰めた名前が別の制約と重なると、名前から制約を予想できなくなるためである。
* 主キーの違反は、エラー（`UNIQUE_VIOLATION`）とする。このエラーは、常に `constraint` を持つ（[エラー](api.ja.md#エラー)）。

### ユニーク制約

* `UNIQUE (<列>, ...)` で、列または列の組が一意であることを強制する。
* `CREATE UNIQUE INDEX` は持たない。一意性の強制は、`CREATE TABLE` または `ALTER TABLE` の `UNIQUE` 制約に一本化する（[やり方はひとつだけ](../principles.ja.md#やり方はひとつだけ)）。
* ユニーク制約に使える型は、[型の一覧と能力](types.ja.md#型の一覧と能力)に従う。
* `Nullable` の列を含む場合、複数の `NULL` は互いに異なるとみなし、重複として扱わない（[NULL](types.ja.md#null)）。
* `TENANT BY` を宣言したテーブルでは、ユニーク制約はテナントごとに一意となる。
* 違反した場合はエラー（`UNIQUE_VIOLATION`）とする。

### `CHECK` 制約

* `CHECK (<条件>)` で、行が満たすべき条件を強制する。
* 条件に書けるのは、同じ行の列と決定論的な式だけとする。`NOW()`、`uuidv7()`、`uuidv4()` やサブクエリは使えない。
* 条件の評価結果が `FALSE` の場合に違反とする。`NULL` により評価結果が `UNKNOWN` となった場合は違反としない。違反した場合はエラー（`CHECK_VIOLATION`）とする。
* `STRING` などの業務上の長さの上限は、`CHECK (char_length(name) <= 255)` のように書く（[型の上限](limits.ja.md#型の上限)）。

### 外部キー

* 外部キーは持たない（[SQL のスコープ](sql.ja.md#sql-のスコープ)）。参照の整合性が必要な場合は、Serializable トランザクションの中で検証する。テナントをまたいだ参照の事故は、[テナント](tenants.ja.md)の仕組みで防ぐ。

## 索引

```sql
CREATE INDEX [IF NOT EXISTS] <索引> ON <テーブル> (<列> [ASC | DESC], ...) [IN BACKGROUND];
```

```sql
CREATE INDEX invoices_by_status ON invoices (status, id DESC);
CREATE INDEX articles_by_tag ON articles (tags);
```

* 単一列および複数列の複合セカンダリ索引と、`Array(T)` の列に対する multi-valued index を提供する。
* 索引に使える型は、[型の一覧と能力](types.ja.md#型の一覧と能力)に従う。索引のキーの大きさの上限は、[大きさと時間の上限](limits.ja.md#大きさと時間の上限)にある。
* 索引は、読み取りの結果を変えない。索引を使った読み取りは、使わない読み取りと同じ結果を返す。
* 使う索引は、文の字面とスキーマから自動で選ぶ。選び方は、[索引の選び方](sql.ja.md#索引の選び方)にある。索引を指定するヒント構文は持たない（[SQL のスコープ](sql.ja.md#sql-のスコープ)）。
* `Array(T)` の列に張った索引は、要素ごとにエントリを作る（multi-valued index）。`has`、`has_any`、`has_all` の絞り込みに使われる。1 つの索引に含められる `Array(T)` の列は 1 つまでとする。
* 式に対する索引（式索引）と、`WHERE` 句で対象行を絞る部分索引は持たない。計算結果や特定の条件を満たす行だけに索引や一意性を適用したい場合は、[生成列](#生成列)を使う（[やり方はひとつだけ](../principles.ja.md#やり方はひとつだけ)）。
* Append-Only テーブルに張る索引の規則（単一列の等価検索専用）は、[Append-Only テーブル](#宣言と制約の規則)にある。

## 生成列

```sql
-- JSON の中の値を取り出して索引を張る
CREATE TABLE orders (
  id       UUID DEFAULT uuidv7(),
  body     JSON,
  customer STRING AS (body->>'customer_id') STORED,
  tags     Array(STRING) AS (COALESCE(CAST(body->'tags' AS Array(STRING)), ARRAY[])) STORED,
  PRIMARY KEY (id)
);
CREATE INDEX orders_by_customer ON orders (customer);
CREATE INDEX orders_by_tag ON orders (tags);

-- 論理削除された行を除いて一意にする（Nullable の生成列 + UNIQUE）
CREATE TABLE users (
  id           UUID DEFAULT uuidv7(),
  email        STRING,
  deleted_at   Nullable(TIMESTAMP),
  active_email Nullable(STRING) AS (
    CASE WHEN deleted_at IS NULL THEN email ELSE NULL END
  ) STORED,
  PRIMARY KEY (id),
  UNIQUE (active_email)
);
```

* `AS (<式>) STORED` で、同じ行の他の列から計算した値を持つ列を宣言できる。値は書き込みのときに計算して保存する。
* 生成列には、値を直接書き込めない。生成列は、後から普通の列に変えられる（[列の値を変換する](schema-changes.ja.md#列の値を変換する)）。
* 式に使えるのは、同じ行の他の通常列と、決定論的な関数だけとする。別の生成列の参照（連鎖）、`NOW()`、`uuidv7()`、`uuidv4()`、サブクエリは使えない。
* 生成列は主キー、`TENANT BY`、`AUTO_INCREMENT`、`DEFAULT` には使えない。
* 生成列には索引とユニーク制約を張れる。JSON、`Struct`、`Map` の中の値や配列に索引を張る手段、および特定の条件を満たす行だけを一意にする手段として使う。

## 自動採番

* `AUTO_INCREMENT` を宣言した列は、挿入時に省略すると 1 から 1 ずつ増える値で採番する。
* 宣言できる型は `INT64` と `UINT64` とする。`Nullable` の列には宣言できない。
* `TENANT BY` を宣言したテーブルでは、テナントごとに 1 から採番する。宣言していないテーブルでは、テーブル全体で採番する。
* 値を明示して `INSERT` できる。明示された値が現在のカウンタ以上であれば、カウンタをその値へ進める（次の自動採番と衝突しないようにする）。
* 欠番が生じることがある。番号に穴が空かないことは保証しない。
* 番号は、`INSERT` を実行した時点で決まる。コミットのときではない。そのため、同じトランザクションの後の文から、その番号を使える。
* 番号は、採番した順に大きくなる。コミットした順とは、一致しないことがある。番号の大きい行が、番号の小さい行より先にコミットされることがある。
* そのため、「前回読んだ番号より大きい行を読む」という方法で行を追いかけると、行を読み落とすことがある。追加された行を、もれなく順に処理する場合は、同じトランザクションで `EMIT` し、Consumer で受け取る（[Stream](streams.ja.md)）。
* 一括トランザクションをサーバーがやり直した場合は、やり直すたびに採番し直す。前の試行の番号は、欠番になる。
* 同じトランザクションの中で直前に挿入した値を取得するには、[`last_insert_value()`](expressions.ja.md#直前の挿入値の取得)を使う。

## Append-Only テーブル

Append-Only テーブルは、売上明細、課金イベント、監査ログ、配信履歴、Wide Events のような「過去に起きた確定事実」を型付きのまま追記専用で保存し、時間範囲の絞り込みと集計を高速に行うためのテーブルである。物理構造は [列指向ストレージ](columnar-storage.ja.md) に置く。

```sql
CREATE APPEND ONLY TABLE [IF NOT EXISTS] <テーブル> (
  { <列の定義> | TIME INDEX (<列>) | <CHECK 制約> }, ...
)
[TENANT BY <列>]
[TTL <timestamp式>];
```

```sql
CREATE APPEND ONLY TABLE order_facts (
  tenant_id   STRING,
  occurred_at TIMESTAMP DEFAULT NOW(),
  order_id    UUID,
  plan        STRING,
  category    STRING,
  amount      DECIMAL(12, 2),
  latency_ms  INT64,
  TIME INDEX (occurred_at),
  CHECK (amount >= 0)
)
TENANT BY tenant_id
TTL occurred_at + INTERVAL '180 days';

CREATE INDEX order_facts_by_order_id ON order_facts (order_id);
```

### 宣言と制約の規則

* `CREATE APPEND ONLY TABLE` は、**`TIME INDEX (<列>)` をちょうど 1 つ必須**とする。
  * `TIME INDEX` に指定できる列は `TIMESTAMP`（`Nullable` でないもの）の 1 列に限る。生成列は指定できない。
  * `TIME INDEX` は時間パーティションの分割軸、シャード内の物理ソート順（`(tenant_id, time_index)`）、および時間範囲プルーニングの基準となる。
* `PRIMARY KEY`、`UNIQUE` 制約、`AUTO_INCREMENT` は持たない。指定した場合はエラー（`INVALID_REQUEST`）とする。
* **索引（`CREATE INDEX`）：** 通常テーブルと同じ `CREATE INDEX` / `DROP INDEX` 構文で、高カーディナリティ列（例：`order_id`、`request_id`、`trace_id`）の等価検索（`=`、`IN`）を高速化するための索引を張れる（[やり方はひとつだけ](../principles.ja.md#やり方はひとつだけ)、[外から説明でき、内部を漏らさない](../principles.ja.md#外から説明でき内部を漏らさない)）。
  * Append-Only テーブルの索引は **単一列** のみとし、`ASC` / `DESC` の並び順指定はできない（複数列または並び順指定は `INVALID_REQUEST`）。
  * 索引に指定できる型は、`BOOL` を除く比較可能なスカラー型とする。`Array(T)`、`JSON`、`Struct`、`Map`、および `TIME INDEX` の列には張れない（指定した場合は `INVALID_REQUEST`）。
  * この索引は `=` と `IN` の絞り込み（不要な Row Group のスキップ）にだけ使い、範囲比較（`<`、`<=`、`>`、`>=`）や `ORDER BY` には使われない。読み取りの結果および競合の条件（`(tenant_id, time_index の範囲)`）は変えない。
  * 1 テーブルあたりの索引数の上限は通常テーブルと同じく 64 とする（[大きさと時間の上限](limits.ja.md#大きさと時間の上限)）。
* `TENANT BY <列>`、`DEFAULT <式>`、`CHECK (<条件>)`、`AS (<式>) STORED` は通常テーブルと同じ規則で宣言できる。
* **`TTL <timestamp式>`** は省略できる（省略時は自動削除しない）。
  * 指定できる形は `<time_index列> + <正の INTERVAL 定数>` とし、期間の下限は [設定値の範囲](limits.ja.md#設定値の範囲) に従う（最小 `1 hour`）。
  * 期限を過ぎた時間パーティションは、バックグラウンドでファイル単位に自動削除する（[列指向ストレージ](columnar-storage.ja.md#ttl-削除と範囲の削除)）。
* `APPEND ONLY` の有無、`TENANT BY`、および `TIME INDEX` は作成後に変更できない（[主キーと `TENANT BY`](schema-changes.ja.md#主キーと-tenant-by)）。`TTL` は `ALTER TABLE ... SET TTL` / `DROP TTL` でオンライン変更できる。
* Append-Only テーブルの 1 行の大きさの上限は **1 MiB** とする（[大きさと時間の上限](limits.ja.md#大きさと時間の上限)）。添付ファイルのような大きな値は通常テーブルに保存し、その参照 ID を入れる。

### 操作の規則

* **`INSERT`（`VALUES`、`INSERT ... SELECT`、`RETURNING`）および構造化 `AppendBatch`：** 通常テーブルの更新や `EMIT` と同じトランザクションで原子的に確定できる（同一シャード内）。構造化 `AppendBatch` の仕様は [Append-Only 一括追記の拡張](api.ja.md#append-only-一括追記の拡張) にある。
* **`UPDATE`、`DELETE`、`INSERT ... ON CONFLICT`、`IN BACKGROUND` DML：** 禁止する（`INVALID_REQUEST`）。
* **`TRUNCATE TABLE [FOR TENANT ...]` および `PURGE TENANT`：** 通常テーブルと同じく使える。コミット時点で読み取りから即座に見えなくなり、物理ファイルは上限時間内にディスクから消去する（[消したデータが残る時間](operations.ja.md#消したデータが残る時間)）。
* **競合判定（OCC）：** `INSERT` と構造化 `AppendBatch` は読んだ範囲を持たず、他の並行追記と競合しない。トランザクション内の `SELECT` は読んだ `(tenant_id, time_index の範囲)` を記録し、同じ範囲への並行追記と競合する（[競合の条件](transactions.ja.md#競合の条件)）。

## テーブルのデータを消す

`TRUNCATE TABLE` と `PURGE TENANT` は、[`TRUNCATE` と `PURGE`](tenants.ja.md#truncate-と-purge)にある。テーブル自体の削除は、[削除](schema-changes.ja.md#削除)にある。
