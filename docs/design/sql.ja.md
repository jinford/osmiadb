# SQL

この文書は、OsmiaDB の SQL の構文の記法、字句規則、書ける文の全体像と送り方、標準 SQL のスコープ、実行規則、`EXPLAIN`、文の結果と `assert`、および `upsert` を定める。各機能の構文の詳細は、それぞれの仕様書にある。

## 構文の記法

各仕様書は、文の構文を次の記法で書く。

| 記法 | 意味 |
| --- | --- |
| 大文字の語 | キーワード。そのまま書く |
| `<名前>` | 利用者が置き換える部分 |
| `[ ]` | 省略できる部分 |
| `{ A \| B }` | どれか 1 つを選ぶ |
| `, ...` | 直前の要素を、`,` で区切って繰り返せる |

* 構文の後に示す SQL の例は、説明のためのものである。構文と例が食い違う場合は、構文に従う。

## 字句規則

字句規則は標準 SQL に従う。異なる点と、標準が決めていない点は次のとおりである。

* オブジェクトの名前は、小文字で書く。大文字を小文字に読み替えることはしない（[名前の規則](limits.ja.md#名前の規則)）。
* 組み込み関数の名前と型の名前は、キーワードと同じく、大文字と小文字を区別しない。
* 文の終わりの `;` は、あってもなくてもよい。

### 予約語

次の語は予約語であり、引用符で囲まなければ名前に使えない。

<!-- defgen begin: defs/reservedwords.txtpb -->
`ALL`、`AND`、`ARRAY`、`AS`、`ASC`、`CASE`、`CAST`、`CHECK`、`CONSTRAINT`、`CREATE`、`CROSS`、`DEFAULT`、`DESC`、`DISTINCT`、`DO`、`ELSE`、`END`、`FALSE`、`FOR`、`FROM`、`GRANT`、`GROUP`、`HAVING`、`IN`、`INNER`、`INTO`、`IS`、`JOIN`、`LEFT`、`LIKE`、`LIMIT`、`MAP`、`NOT`、`NULL`、`OFFSET`、`ON`、`OR`、`ORDER`、`PRIMARY`、`RETURNING`、`SELECT`、`TABLE`、`THEN`、`TO`、`TRUE`、`UNION`、`UNIQUE`、`WHEN`、`WHERE`、`WITH`
<!-- defgen end: defs/reservedwords.txtpb -->

* 上にない語は、キーワードであっても名前に使える。`EMIT` や `TYPE` のような OsmiaDB 独自の文のキーワードは、書かれた位置で見分ける。
* 引用符で囲んだ名前は、キーワードとして扱わない。
* 予約語を増やすことは、互換性を壊す変更として扱う（[互換性](operations.ja.md#互換性)）。
* `CROSS`、`INNER`、`JOIN`、`LEFT` は、文法のどこにも現れない（[SQL のスコープ](#sql-のスコープ)）。それでも予約語に残す。外した後で `JOIN` を足すと、予約語を増やすことになるためである。

## 文の一覧

OsmiaDB は、標準 SQL のクエリ・DML・DDL に加えて、Stream・Consumer・テナント・認証・運用を操作する独自の SQL 文を持つ。文は、区分に分かれる。区分は、文を送れる RPC（[文の送り方](#文の送り方)）と、`EXPLAIN` を付けられるかどうかを決める。

<!-- defgen begin: defs/statements.txtpb#classes -->
| 区分 | 文 | `EXPLAIN` |
| --- | --- | --- |
| Query | `SELECT`, `EXPLAIN` | ○ |
| Table DML | `INSERT`, `UPDATE`, `DELETE`, `TRUNCATE TABLE` | ○ |
| Stream and consumer operations (DML) | `EMIT`, `CANCEL`, `ACK`, `NAK`, `TERM`, `REDRIVE CONSUMER`, `DELETE FROM dead_letters()`, `SEEK CONSUMER`, `TRUNCATE STREAM`, `PURGE TENANT` | ○ |
| DDL | `CREATE SCHEMA`, `DROP SCHEMA`, `CREATE TABLE`, `CREATE APPEND ONLY TABLE`, `ALTER TABLE`, `DROP TABLE`, `CREATE INDEX`, `ALTER INDEX`, `DROP INDEX`, `CREATE STREAM`, `ALTER STREAM`, `DROP STREAM`, `CREATE CONSUMER`, `ALTER CONSUMER`, `DROP CONSUMER` | × |
| Authentication and privileges | `CREATE ROLE`, `DROP ROLE`, `GRANT`, `REVOKE`, `CREATE TOKEN`, `DROP TOKEN`, `CREATE TOKEN ISSUER`, `ALTER TOKEN ISSUER`, `DROP TOKEN ISSUER` | × |
| Operational control | `PAUSE JOB`, `RESUME JOB`, `KILL JOB`, `PAUSE CONSUMER`, `RESUME CONSUMER`, `KILL QUERY`, `ALTER CLUSTER` | × |
| Transaction control | `BEGIN`, `COMMIT`, `ROLLBACK` | × |
<!-- defgen end: defs/statements.txtpb#classes -->

* クエリ：`SELECT` は、テーブル、`FROM <stream>`、`dead_letters()`、`scheduled_events()`、`system.*` ビューを読む。仕様の正本は、[SQL のスコープ](#sql-のスコープ)、[`EXPLAIN`](#explain)、[Stream を読む](streams.ja.md#stream-を読む)、[システムビュー](system-views.ja.md)である。
* テーブル DML：`INSERT` は、`ON CONFLICT` を含む。`INSERT ... SELECT`、`UPDATE`、`DELETE` は、`IN BACKGROUND` を含む。`TRUNCATE TABLE` は、`FOR TENANT` を含む。仕様の正本は、[`upsert`](#upsert)、[ジョブ](jobs.ja.md)、[テナント](tenants.ja.md#truncate-と-purge)である。
* Stream / Consumer 操作（DML）：`TRUNCATE STREAM` は、`FOR TENANT` を含む。仕様の正本は、[Stream](streams.ja.md)、[Consumer](consumers.ja.md)、[テナント](tenants.ja.md#truncate-と-purge)である。
* DDL：`CREATE / ALTER / DROP TABLE` と `CREATE APPEND ONLY TABLE` は、`TENANT BY`、`TIME INDEX`、`TTL`、`IN BACKGROUND` を含む。`CREATE / ALTER / DROP INDEX` は、`IN BACKGROUND` を含む。DDL と認証・権限の文は Meta Raft 専用の `ExecuteTx` トランザクションとして実行し、対話型 `Transaction` やデータ DML とは混ぜられない（[DDL とトランザクション](schema-changes.ja.md#ddl-とトランザクション)）。仕様の正本は、[オブジェクトと名前空間](objects.ja.md)、[テーブル](tables.ja.md)、[Stream](streams.ja.md)、[Consumer](consumers.ja.md)、[スキーマの変更](schema-changes.ja.md)である。
* 認証・権限：仕様の正本は、[認証と権限](security.ja.md)である。
* 運用制御：仕様の正本は、[状態と操作](jobs.ja.md#状態と操作)、[一時停止](consumers.ja.md#一時停止)、[`system.queries` と `KILL QUERY`](system-views.ja.md#systemqueries-と-kill-query)、[メンバー変更とリーダー移譲](high-availability.ja.md#メンバー変更とリーダー移譲)である。
* トランザクション制御：`BEGIN` は、`FOR TENANT` を含む。`osmia sql` が解釈する。サーバーに送る文には書けない。仕様の正本は、[テナント](tenants.ja.md#対話型トランザクションでの指定)、[API](api.ja.md)である。

### 文の送り方

文の区分ごとに、送れる RPC と、テナント ID を指定したリクエストで送れるかどうかが決まっている（[gRPC サービス定義](api.ja.md#grpc-サービス定義)）。

<!-- defgen begin: defs/statements.txtpb#rpcs -->
| 区分 | `Query` | `ExecuteTx`、`Transaction` | `Control` | テナント ID を指定したリクエスト |
| --- | --- | --- | --- | --- |
| Query | ○ | ○ | × | ○ |
| Table DML | × | ○ | × | ○ |
| Stream and consumer operations (DML) | × | ○ | × | ○ |
| DDL | × | ○ | × | × |
| Authentication and privileges | × | ○ | × | × |
| Operational control | × | × | ○ | × |
| Transaction control | × | × | × | × |
<!-- defgen end: defs/statements.txtpb#rpcs -->

* 送れない組み合わせは、エラー（`INVALID_REQUEST`）とする。
* DDL と認証・権限の文をテナント ID を指定したトランザクションに書けない理由は、[DDL とトランザクション](schema-changes.ja.md#ddl-とトランザクション)にある。
* 運用制御の文は、トランザクションではない。実行した時点で効き、取り消せない。
* `Control` には、1 つの文だけを送る。テナント ID と冪等キーは、持たない。
* `Control` の結果が分からない場合は、公式 SDK は、自動ではやり直さない。呼び出し側が、システムビューで状態を確かめる。

## SQL のスコープ

SQL の構文は、OLTP とアプリ内蔵の時系列集計（管理画面・顧客向けレポート・監査ログ）の実務に必要な範囲へ明確に絞る。

日常的に書く SQL と Append-Only テーブル上の時系列集計は素直に書けるようにし、ペタバイト級の全社 BI のような大規模 OLAP は外部の分析基盤へ委ねる。実装を複雑にするものや、実行時間が読めないものは持たない。

| 機能 | 扱い |
| --- | --- |
| 厳格な型定義、主キー、複合セカンダリ索引、ユニーク制約、`CHECK` 制約、生成列（`STORED`）、`Array(T)` の列への multi-valued index、自動採番 | 採用（[テーブル](tables.ja.md)） |
| Append-Only テーブル（`CREATE APPEND ONLY TABLE`、`TIME INDEX`、`TTL`）と時系列集計関数（`date_trunc`、`time_bucket`、`date_part`、`percentile`） | 採用（[Append-Only テーブル](tables.ja.md#append-only-テーブル)、[式と関数](expressions.ja.md)） |
| 演算子、条件式、組み込み関数、集計関数、ID 生成関数、`last_insert_value()` | 採用（[式と関数](expressions.ja.md)） |
| `SELECT` の基本（`WHERE`、`ORDER BY`、`LIMIT` / `OFFSET`、`DISTINCT`、`GROUP BY` / `HAVING`） | 採用 |
| `JOIN`（`INNER`、`LEFT`、`CROSS`、`RIGHT`、`FULL`）と、`FROM` の複数の項目 | 持たない。宣言した関係はリンクでたどり、それ以外の関係はサブクエリで読む（下記）。`FROM` に 2 つの項目を書けるのは、配列の列を行に展開する `unnest` だけである（[配列の列を行に展開する](expressions.ja.md#配列の列を行に展開する)） |
| サブクエリ（`IN`、`EXISTS`、スカラー、`ARRAY(<query>)`。相関するものを含む） | 採用。相関を外して結合に書き換えるような最適化はしない（[入れ子の結果](expressions.ja.md#入れ子の結果)） |
| `WITH`（共通テーブル式） | 再帰しないものだけを採用。木構造は、経路を列に持つ（materialized path）などの設計で表す |
| `UNION` / `UNION ALL`、`INSERT ... SELECT`、`RETURNING`（`INSERT`、`UPDATE`、`DELETE`） | 採用 |
| upsert（`INSERT ... ON CONFLICT`） | 採用（下記） |
| `EXPLAIN` | 採用（[`EXPLAIN`](#explain)） |
| ウィンドウ関数、再帰する `WITH`、`MERGE` | 持たない |
| `UPDATE ... FROM`、`DELETE ... USING` | 持たない。サブクエリで書く |
| `SELECT ... FOR UPDATE` / `SKIP LOCKED` | 持たない。Serializable なのでロックは要らず、キューは Stream で作る |
| ビュー、トリガー、ストアドプロシージャ、ユーザー定義関数、一時テーブル、シーケンス | 持たない。トリガーの役目は `EMIT` と Consumer が担い、ロジックはアプリに置く |
| リンク（`REF` の列）と、リンクをたどる `.` | 採用（[リンク](tables.ja.md#リンク)、[リンクをたどる](expressions.ja.md#リンクをたどる)） |
| 外部キー（`FOREIGN KEY`、`REFERENCES`） | 持たない。テーブルの間の関係は、リンクで宣言する |
| 塊に分けて実行する、原子的でない更新、削除、挿入 | 採用。`UPDATE`、`DELETE`、`INSERT ... SELECT` に `IN BACKGROUND` を付ける（[バックグラウンドの `UPDATE` と `DELETE`](jobs.ja.md#バックグラウンドの-update-と-delete)、[バックグラウンドの `INSERT ... SELECT`](jobs.ja.md#バックグラウンドの-insert--select)） |

* **広く定着した標準との違い（[広く定着した標準に従う](../principles.ja.md#広く定着した標準に従う)）：** 多くの DB は `JOIN` を持つ。OsmiaDB は持たない。
  * 宣言した関係は、リンクでたどる（[リンクをたどる](expressions.ja.md#リンクをたどる)）。1 つの行と、それを指す行の一覧は、`ARRAY(<query>)` で読む（[入れ子の結果](expressions.ja.md#入れ子の結果)）。宣言していない関係は、`EXISTS`、`IN`、スカラーのサブクエリで読む。そのため、関係の形ごとに、書き方が 1 つになる（[やり方はひとつだけ](../principles.ja.md#やり方はひとつだけ)）。
  * 平らな結合が親の行を子の数だけ繰り返す誤りと、`INNER` と `LEFT` の取り違え（`ON` の条件を `WHERE` に書く誤りを含む）は、書けない（[誤用できない構造にする](../principles.ja.md#誤用できない構造にする)）。
  * 代わりに、決まった形のない調査のクエリは長くなる。宣言していない関係から列を読み、合う行のない行を落とす文は、同じ条件を、スカラーのサブクエリと `EXISTS` の両方に書く。
  * `JOIN` を書いた文は、他の持たない構文と同じく、エラー（`SQL_SYNTAX`）とする（[エラー](api.ja.md#エラー)）。

## 実行規則

* どのテーブルから読み始めるかは、文の形で決まる。コストに基づいて読む順を並べ替えるオプティマイザは持たず、索引は[索引の選び方](#索引の選び方)の規則で自動で選ぶ。実行計画を予測できるようにするためである。
* パラメータは `?` で位置指定する。
  * 送ったパラメータの数が、文の中の `?` の数と違う場合は、エラー（`INVALID_REQUEST`）とする。文の構文は正しく、リクエストの形が誤っているためである。
* `INSERT` と `INSERT ... SELECT` は、テーブルの名前の後に、書き込む列の一覧を書く。一覧のない文は、エラー（`SQL_SYNTAX`）とする。
* **広く定着した標準との違い（[広く定着した標準に従う](../principles.ja.md#広く定着した標準に従う)）：** 多くの DB は、列の一覧のない `INSERT` を受け付け、値をテーブルの列の順に割り当てる。OsmiaDB は受け付けない。
  * 列の順と数に頼る文は、列を足す（[変更できるもの](schema-changes.ja.md#変更できるもの)の `ADD COLUMN`）と、失敗するか、型が合えば値を別の列へ黙って入れる。列の一覧を書いた文では、列を足した後も、値が別の列へずれない（[誤用できない構造にする](../principles.ja.md#誤用できない構造にする)）。
  * 値を列の順に割り当てる形がないので、生成列を飛ばすような、その形のためだけの規則も要らない。
* `INSERT ... VALUES` の 1 つの行の値の数が、挿入する列の数と違う場合は、エラー（`INVALID_REQUEST`）とする。値の数は文法では決まらず、文の形が列の数と合わないという誤りなので、パラメータの数の誤りと同じに扱う。
* 1 つの `SqlStep` には 1 つの文だけを書ける。1 つの文字列に複数の文は書けない。
* 句に書く値は式であり、型の規則に従う。文字列リテラルは、句が期待する型のリテラルとして扱う（[定数リテラルの型](types.ja.md#定数リテラルの型)）。

### 行の順序

* `ORDER BY` のない文が返す行の順序は、決めない。同じ文でも、索引を足すと順序が変わることがある。主キーの順のような順序を決めると、索引を使うたびに並べ替えが要るためである。
* `ORDER BY` のキーが等しい行どうしの順序も、決めない。
* `LIMIT` は、`ORDER BY` がなくても書ける。返す行の集合は、決めない。行があるかどうかを確かめる場合や、どれでもよい N 行を読む場合に使う。
* `OFFSET` は、`ORDER BY` がなければ書けない。書いた場合はエラー（`INVALID_REQUEST`）とする。順序のない `OFFSET` では、次のページが前のページの行を返したり、行を飛ばしたりするため、正しい使い方がない。
* **広く定着した形との違い（[広く定着した標準に従う](../principles.ja.md#広く定着した標準に従う)）：** 多くの DB は、`ORDER BY` のない `OFFSET` を受け付ける。OsmiaDB は受け付けない。誤った使い方を、テストでは見えず、データが増えたり索引を足したりした後に初めて現れる誤りにしないためである（[誤用できない構造にする](../principles.ja.md#誤用できない構造にする)）。
* `LIMIT` と `OFFSET` の値が負か `NULL` の場合は、エラー（`INVALID_VALUE`）とする。文の形は正しく、値が行の数として取れる範囲の外にあるためである。

### 索引の選び方

文がテーブルを読むたびに、読むのに使うキーを、次の規則で 1 つ選ぶ。候補は、主キーと、そのテーブルのユニーク制約と索引と、リンクの列の逆向きのキー（[逆向きのキー](tables.ja.md#逆向きのキー)）である。

* 範囲を狭める条件は、`WHERE` の条件のうち、一番外側で `AND` でつながった、次の形のものである。`<式>` は、読むテーブルの列を参照しない式である。外側のクエリの列、パラメータ、リテラルを含められる。
  * 評価するたびに値が変わりうる式（`uuidv7()`、`uuidv4()`、それらを含む式）は、`<式>` に含めない。そのような式との条件は、範囲を狭めない。これらの関数は行ごとに評価し、文で一度だけの値に置き換えないので（[ID の生成](expressions.ja.md#id-の生成)）、範囲の端が 1 つに決まらないためである。
  * 等しい条件：`<列> = <式>`、`<列> IN (<式>, ...)`、`<列> IN (<query>)`、`<列> IS NULL`、`Array(T)` の列への `has`、`has_any`、`has_all`
  * 範囲の条件：`<列>` と `<式>` の `<`、`<=`、`>`、`>=`、`BETWEEN`
* `<列> IN (<query>)` が範囲を狭めるのは、クエリが外側のクエリを参照せず、評価するたびに新しい値を返す関数（`uuidv7()`、`uuidv4()`）を呼ばない場合である。それ以外の `IN (<query>)` と、`NOT IN (<query>)` は、範囲を狭めない。
  * クエリは、1 回だけ実行する。読み取りは、クエリが返す値ごとに 1 つの範囲を読む。値の集合は、文の作業メモリに数える（[大きさと時間の上限](limits.ja.md#大きさと時間の上限)）。
  * 読んだ範囲には、値ごとの範囲と、クエリが読んだ範囲が入る（[競合の条件](transactions.ja.md#競合の条件)）。
  * 例：`WHERE l.invoice IN (SELECT i.id FROM invoices AS i WHERE i.created_at >= ?)` は、`invoice_lines` の読み取りを、条件に合う請求書の明細に狭める（[リンク](tables.ja.md#リンク)）。
* パス（[リンクをたどる](expressions.ja.md#リンクをたどる)）の条件は、範囲を狭めない。たとえば、`WHERE i.customer.status = 'VIP'` では、`invoices` の行を読み、行ごとにパスをたどる。狭めるには、`WHERE i.customer IN (SELECT c.id FROM customers AS c WHERE c.status = 'VIP')` と書く。
  * DB は、前の形を後の形に書き換えない。相関を外す書き換えと同じ種類の変更であり、[SQL のスコープ](#sql-のスコープ)がそれをしないと定めているためである。
* `<式> = <列>` も、`<列> = <式>` と同じに範囲を狭める。`=` の結果は両辺の順によらないので、書き方によって読む範囲が変わらないようにするためである。
* キーごとに、先頭の列から順に、等しい条件のある列を数える。その次の列に範囲の条件があれば、その列も数える。数えた列が、`EXPLAIN` の `range_columns` になる。
* `range_columns` の最も長いキーを選ぶ。同じ長さのキーが複数ある場合は、等しい条件の列が多いキーを選ぶ。それでも同じ場合は、主キー、ユニーク制約、索引、リンクの列の逆向きのキーの順に選ぶ。ユニーク制約どうし、索引どうし、逆向きのキーどうしでは、名前がバイト順で最も前のものを選ぶ。逆向きのキーの名前は、リンクの列の名前である。
  * 例：`WHERE i.customer = ?` では、`(customer, created_at)` の索引が、`customer` の逆向きのキーより先に選ばれる。
* `range_columns` が空になるキーしかない場合は、主キーで全件を走査する。
* 選ぶキーは、文の字面とスキーマと、リクエストがテナント ID を指定しているかどうかだけで決まる。パラメータの値、行の数、データには、よらない。そのため、`EXPLAIN` は、同じスキーマの下で、テナント ID の指定の有無が同じどの実行とも、同じキーと範囲を示す。読む範囲は競合の判定に使うので、利用者が実行の前に知れるようにするためである（[競合の条件](transactions.ja.md#競合の条件)）。
  * テナント ID を指定していないリクエストの文は、`FROM` で `TENANT BY` を宣言したテーブルを読むとき、範囲を狭めずに主キーで読む。どのキーも、テナントごとにまとまっているためである。パスの読み取りは、これに当たらない。パスは、パスが始まる行のテナントの中で、1 つのキーを読む（[リンクとテナント](tenants.ja.md#リンクとテナント)）。利用者は、テナント ID を送るかどうかを知っており、`EXPLAIN` がこの読み方を示す。
* 索引やユニーク制約を作ったり消したりすると、すでにある文が使うキーが変わることがある。文が返す行の集合は、変わらない（[索引](tables.ja.md#索引)）。行の順序は、変わることがある（[行の順序](#行の順序)）。

## `EXPLAIN`

```sql
EXPLAIN <文>;
```

```sql
EXPLAIN SELECT * FROM invoices WHERE status = ? ORDER BY id DESC;
EXPLAIN UPDATE orders SET customer_name = ? WHERE customer_id = ? IN BACKGROUND;
```

`EXPLAIN` は、文がテーブルと Stream をどう読むかを返す。使うキーと、競合の判定に入る、読む範囲が分かる（[競合の条件](transactions.ja.md#競合の条件)）。

* [文の一覧](#文の一覧)の表で、`EXPLAIN` の列が ○ の区分の文に付けられる。それ以外の区分の文には、付けられない。
* 文は、実行しない。そのため、どの文に付けても、クエリとして扱う。`Query` でも送れる（[文の送り方](#文の送り方)）。
* パラメータは、元の文と同じように渡す。必要な権限は、元の文と同じである。
* 文が読むテーブルと Stream ごとに、1 行を返す。行は、対象が文に現れる順に並ぶ。サブクエリと `WITH` が読む対象も、含める。
* 行にするのは、テーブルと、`FROM <stream>` の読み取りである。それ以外の読み取りは、行にしない。`dead_letters()`、`scheduled_events()`、システムビュー、`unnest` が、これに当たる。
* 走査しない読み取りも、行にしない。`INSERT` が、キーがまだないことを読んだとみなす場合などである。
* パス（[リンクをたどる](expressions.ja.md#リンクをたどる)）は、異なるパスごとに 1 行を返す。パスの行は、パスが始まる読み取りの行のすぐ後に置く。1 つの読み取りから始まるパスは、文に初めて現れる順に並ぶ。
* リンクの検査の読み取り（[リンクの検査](tables.ja.md#リンクの検査)）も、走査しなくても、行にする。検査の行は、他のすべての行の後に置く。検査の読み取りも、競合の判定に入るためである。
* 行にする読み取りがない文では、0 行を返す。

<!-- defgen begin: defs/systemviews.txtpb#explain -->
| 列 | 型 | 内容 |
| --- | --- | --- |
| `object_type` | `STRING` | `'TABLE'` or `'STREAM'` |
| `schema_name` | `STRING` | The namespace of the object |
| `object_name` | `STRING` | The name of the object |
| `key_type` | `Nullable(STRING)` | The kind of the key that it reads with: `'PRIMARY KEY'`, `'UNIQUE'` (a unique constraint), `'INDEX'` (an index), `'REF'` (the key of a `REF` column), or `'TIME INDEX'` (the `TIME INDEX` of an Append-Only table). `NULL` for a Stream |
| `key_name` | `Nullable(STRING)` | The name of the unique constraint, the index, or the `REF` column whose key it reads with. `NULL` when it reads with the primary key or the `TIME INDEX`, and for a Stream |
| `range_columns` | `Array(STRING)` | The columns that narrow the range that it reads, in order. An empty array means that no condition narrows the range |
| `filter_indexes` | `Array(STRING)` | The indexes of an Append-Only table that it uses to skip row groups by equality, in byte order of their names. They do not narrow the range of a conflict. An empty array for a standard table and a Stream |
| `path` | `Nullable(STRING)` | Which read of the statement the row shows. For a table or a Stream that the statement names, its alias, or its name when it has no alias. For a path, the path, such as `e.manager.manager`. `NULL` for a read of a check of a `REF` |
<!-- defgen end: defs/systemviews.txtpb#explain -->

* テーブルでは、`range_columns` は、使うキーの列を、先頭から並べたものである。条件によって範囲を狭めている列までを含む。使うキーとは、`key_type` と `key_name` が示すキーである。
* Append-Only テーブルでは、`range_columns` には時間範囲のプルーニングおよび競合判定に使う `TIME INDEX` 列を含める。`filter_indexes` は、Row Group の等価スキップに使う索引（[Append-Only テーブル](tables.ja.md#宣言と制約の規則)）である。
* Stream では、`range_columns` は、`seq`、`emitted_at`、`tenant` のうち、条件によって範囲を狭めている列である（[Stream を読む](streams.ja.md#stream-を読む)）。
* トランザクションのテナント ID による絞り込みは、`range_columns` に含めない。その絞り込みは、常に働く（[競合の条件](transactions.ja.md#競合の条件)）。
* `path` は、同じテーブルを 2 回読む文で、どの行がどの読み取りかを示す。

```sql
EXPLAIN SELECT e.name,
               e.manager.name AS manager_name,
               ARRAY(SELECT r.name FROM employees AS r WHERE r.manager = e.id) AS reports
        FROM employees AS e
        WHERE e.id = ?;
```

| `object_name` | `key_type` | `key_name` | `range_columns` | `path` |
| --- | --- | --- | --- | --- |
| `employees` | `REF` | `manager` | `[manager]` | `r` |
| `employees` | `PRIMARY KEY` | `NULL` | `[id]` | `e` |
| `employees` | `PRIMARY KEY` | `NULL` | `[id]` | `e.manager` |

* 例のテーブルは、[リンク](tables.ja.md#リンク)にある。表は、結果の列の一部である。

## 文の結果

* 各文は、件数を 1 つ返す。行を返す文は、行も返す。
* トランザクションでは、件数を `StepResult` の `count` で返し、行を `rows` で返す（[API](api.ja.md#grpc-サービス定義)）。`Query` RPC は、行だけを返す。`Control` RPC は、どちらも返さない。

<!-- defgen begin: defs/statements.txtpb#results -->
| 文 | 件数 | 行 |
| --- | --- | --- |
| `SELECT`, `EXPLAIN` | The number of the rows that it returns | The rows of the result |
| `INSERT` | The number of the rows that it inserted and that it updated. The rows that `DO NOTHING` ignored do not count | The rows of `RETURNING` |
| `UPDATE` | The number of the rows that `WHERE` matched. The rows whose values did not change also count | The rows of `RETURNING` |
| `DELETE` | The number of the rows that it removed | The rows of `RETURNING` |
| `EMIT` | The number of the events that it emitted. The events that `ON CONFLICT IGNORE` did not emit do not count | The rows of `RETURNING` |
| `CANCEL` | The number of the events that it canceled (0 or 1) | None |
| `REDRIVE CONSUMER` | The number of the events that it moved back from the DLQ | None |
| `DELETE FROM dead_letters()` | The number of the events that it removed | The rows of `RETURNING` |
| `CREATE TOKEN` | None (returns `0`) | One row with the column `token` (`STRING`) |
| `TRUNCATE TABLE`, `ACK`, `NAK`, `TERM`, `SEEK CONSUMER`, `TRUNCATE STREAM`, `PURGE TENANT`, `CREATE SCHEMA`, `DROP SCHEMA`, `CREATE TABLE`, `CREATE APPEND ONLY TABLE`, `ALTER TABLE`, `DROP TABLE`, `CREATE INDEX`, `ALTER INDEX`, `DROP INDEX`, `CREATE STREAM`, `ALTER STREAM`, `DROP STREAM`, `CREATE CONSUMER`, `ALTER CONSUMER`, `DROP CONSUMER`, `CREATE ROLE`, `DROP ROLE`, `GRANT`, `REVOKE`, `DROP TOKEN`, `CREATE TOKEN ISSUER`, `ALTER TOKEN ISSUER`, `DROP TOKEN ISSUER`, `PAUSE JOB`, `RESUME JOB`, `KILL JOB`, `PAUSE CONSUMER`, `RESUME CONSUMER`, `KILL QUERY`, `ALTER CLUSTER`, `BEGIN`, `COMMIT`, `ROLLBACK` | None (returns `0`) | None |
<!-- defgen end: defs/statements.txtpb#results -->

* `INSERT` の `DO NOTHING` と `DO UPDATE` は、[upsert](#upsert)にある。
* `CREATE TOKEN` が返す行は、[DB が発行するトークン](security.ja.md#db-が発行するトークン)にある。
* 結果の列のうち、`AS` も列への参照もない式の列の名前は、空の文字列とする。式の字面から名前を作ると、同じ意味の文でも、書き方によって名前が変わるためである。
* `IN BACKGROUND` を付けた文は、件数を持たない。`job_id`（`UUID`）の列を持つ行を 1 つ返す（[登録](jobs.ja.md#登録)）。`IN BACKGROUND` を付けた `UPDATE`、`DELETE`、`INSERT ... SELECT` と DDL が、これに当たる。
* `UPDATE` では、値が変わらなかった行も数える。`WHERE version = ?` のような条件で更新できたかどうかを、件数で確かめられるようにするためである。

### `assert`

* `assert` は、文の件数に付ける条件である。条件は `count_eq`（ちょうど n）、`count_min`（n 以上）、`count_max`（n 以下）のどれか 1 つとする。
* `assert` は、文を実行した時点の件数で判定する。
* 件数が条件を満たさなければ、トランザクション全体をアボートする（`ASSERTION_FAILED`）。
* 件数を持たない文に `assert` を付けた場合は、エラー（`INVALID_REQUEST`）とする。
* この判定は、文を実行した後に、文の結果で行う。そのため、文そのものが失敗した場合は、文のエラーを返す。件数を持つかどうかを文の結果で決めれば、文の種類から決める規則を別に持たなくてよいためである。
* 条件を持たない `assert` は、エラー（`INVALID_REQUEST`）とする。何も確かめない `assert` は、送り手の誤りであることが多いためである。
* `assert` は、一括トランザクションでも対話型トランザクションでも使える。構造化 `AppendBatch`、`EmitMutation`、および `Settlement` には付けられない。

## upsert

```sql
INSERT INTO counters (tenant_id, name, value) VALUES (?, ?, 1)
ON CONFLICT (name) DO UPDATE SET value = counters.value + excluded.value
RETURNING value;
```

* 構文は `ON CONFLICT (<列>) DO NOTHING` および `ON CONFLICT (<列>) DO UPDATE SET ... [WHERE ...]` とする。挿入しようとした値は `excluded.<列>` で参照する。
* `ON CONFLICT (<列>)` には、主キーまたはユニーク制約で宣言した列を書く。宣言にないテナントキーの列は加えない。たとえば `TENANT BY id` と `PRIMARY KEY (id)` を宣言したテーブルでは、`ON CONFLICT (id)` と書く。
* 衝突を判定する列は、`DO NOTHING` のときだけ省略できる。省略すると、どのユニーク制約で衝突しても無視する。
* `DO UPDATE SET` の式で、既存の行の列とも `excluded` の列とも読める列名には、テーブル名か `excluded` を付ける。付けない場合は、エラー（`INVALID_REQUEST`）とする。どちらの行を読むかを取り違えないようにするためである。
* 挿入しようとした行は、衝突して `DO UPDATE` を実行する場合も、テーブルの行として正しくなければならない。`NULL` を許さない列をすべて与え、`CHECK` 制約を満たす。そうでなければ、文はエラーとなる。行が存在するかどうかで、文が失敗するかどうかが変わらないようにするためである。この行に[自動採番](tables.ja.md#自動採番)で与えた番号は、欠番になる。
* 1 つの `INSERT` 文の中で同じキーの行を複数回更新しようとした場合は、エラー（`INVALID_REQUEST`）とする。
* 返す件数は、[文の結果](#文の結果)にある。
