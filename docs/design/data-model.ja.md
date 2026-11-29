# データモデル

## Table と Stream

DB内に2種類のファーストクラスオブジェクトを配置する。

| 概念 | Table（可変ステート） | Stream（不変イベントログ） |
| --- | --- | --- |
| **役割** | 業務の現在状態（正規化スキーマ） | 状態遷移に伴う事実通知・非同期ジョブ |
| **定義** | `CREATE TABLE` | `CREATE STREAM` / `CREATE CONSUMER` |
| **書き込み** | `INSERT` / `UPDATE` / `DELETE` | `EMIT INTO stream_name`（存在しない Stream はエラー）、`CANCEL` |
| **読み出し** | `SELECT`（`WHERE` 句 / セカンダリインデックス） | 配信は Consumer（`TYPE` ワイルドカードフィルタ `*`, `#`）。調査や `JOIN` には `SELECT ... FROM <stream>`（[Stream を読む](streams.ja.md#stream-を読む)） |
| **スキーマ方針** | 厳格な型付きカラム・制約 | ペイロードは不透明なバイナリ / JSON（スキーマ検証はアプリ責務） |
| **隔離** | `TENANT BY <列>` で宣言する | 各イベントが属性としてテナント ID を持つ |

イベントは、業務の意図として、状態を更新するトランザクションの中で明示的に `EMIT` する。

各イベントは、出来事の種類を表す `TYPE` を持つ。`TYPE` は `invoice.paid` のように `.` で区切った階層を持ち、CloudEvents の `type` 属性と同じ意味で用いる。

Consumer のフィルタに使うワイルドカードの記法は、AMQP のトピックの記法に従う。`*` はちょうど1階層に、`#` は0階層以上に一致する。たとえば `email.#` は、`email` と `email.send.welcome` の両方に一致する。

## インスタンスと名前空間

* インスタンスそのものを一つのデータベースとみなす。複数のデータベースを持つ仕組みは設けない。分離したい場合はインスタンスを分ける。
* 名前をまとめる単位として、名前空間（`SCHEMA`）を提供する。既定の名前空間があり、名前空間を書かなければそこに作られる。
* 名前空間はトランザクションの境界ではない。権限があれば、名前空間をまたぐトランザクションを実行できる。

| オブジェクト | 名前の一意性 |
| --- | --- |
| テーブル、Stream、Consumer | 名前空間の中で一意。種類が違っても、同じ名前は使えない |
| 索引、制約 | テーブルの中で一意 |
| ロール、トークン、トークンの発行元 | インスタンスの中で一意。名前空間には属さない |

* Consumer は、購読する Stream とは別の名前空間に置ける。その場合も、Consumer の名前は、Consumer を置いた名前空間の中で一意であればよい。

```sql
CREATE SCHEMA billing;
CREATE TABLE billing.invoices ( ... );
CREATE STREAM billing.domain_events ( ... );
```

## 型

### 型の一覧

| 分類 | 型 | 内容 |
| --- | --- | --- |
| 真偽値 | `BOOL` | |
| 整数 | `INT64`、`UINT64` | 幅の違う整数型は持たない |
| 10進数 | `DECIMAL(p, s)` | 金額など、誤差が許されない値。`p` は最大38桁、`s` は `p` 以下 |
| 浮動小数点 | `FLOAT64` | |
| 文字列 | `STRING` | UTF-8 として正しいことを検証する |
| バイト列 | `BYTES` | |
| UUID | `UUID` | |
| 時刻 | `TIMESTAMP`、`TIMESTAMP('<タイムゾーン名>')` | タイムゾーンを持たない瞬間 |
| 日付 | `DATE` | 暦の上の日付 |
| 期間 | `INTERVAL` | |
| JSON | `JSON` | 正しい JSON であることを検証して保存する |
| 配列 | `Array(T)` | 同じ型の値の並び |

* Map 型と Struct 型は持たない。キーと値の組や、動的な属性は `JSON` で表す。

### NULL

* 列は既定で `NULL` を許さない。
* `NULL` を許す列は、`Nullable(STRING)` のように型を包んで宣言する。
* 暗黙の型変換は行わない。

### 文字列の比較

* 文字列は、バイト列としてそのまま比較する。UTF-8 では、これは Unicode のコードポイントの順と一致する。
* 比較、並べ替え、索引、一意性の判定のすべてを、この規則で行う。照合順序（言語ごとの並び順）の設定は持たない。
* 大文字と小文字を区別せずに扱うために、`lower()` と `upper()` を提供する。
* 文字列の長さには、文字数（Unicode のコードポイント数）を返す `char_length()` と、UTF-8 のバイト数を返す `byte_length()` を提供する。`byte_length()` は `BYTES` にも使える。

### Protobuf での表現

| SQL の型 | Protobuf での表現 |
| --- | --- |
| `BOOL` | `bool` |
| `INT64` | `int64` |
| `UINT64` | `uint64` |
| `FLOAT64` | `double` |
| `DECIMAL(p, s)` | `string` |
| `STRING` | `string` |
| `BYTES` | `bytes` |
| `UUID` | `string`（[`UUID` の文字列表現](#uuid-の文字列表現)） |
| `TIMESTAMP` | `google.protobuf.Timestamp` |
| `DATE` | `google.type.Date` |
| `INTERVAL` | `google.protobuf.Duration` |
| `JSON` | `string` |
| `Array(T)` | `repeated`（`T` の表現） |

HTTP/JSON の補助口では、Protobuf の標準の JSON 変換規則に従う。この規則では、`INT64` と `UINT64` の値は JSON の文字列（例：`"42"`）になる。JavaScript の数値では 2⁵³ を超える整数を正確に表せないためである。

### `UUID` の文字列表現

* `UUID` を文字列で表すときは、RFC 9562 の標準形式（ハイフンで区切った 8-4-4-4-12 桁の16進数、36文字）とする。例：`"0193a4b2-7c1e-7d3f-9a2b-4c5d6e7f8091"`。
* 英字は小文字とする。出力も入力も、小文字の標準形式だけとする。
* 小文字の標準形式でない文字列は、エラー（`INVALID_ARGUMENT`）とする。大文字を含むもの、ハイフンのないもの、`{}` で囲んだもの、`urn:uuid:` を付けたもの、前後に空白のあるものを含む。エラーでは、小文字の標準形式で指定するよう伝える。
* 理由は次のとおりとする。
  * UUID を文字列で書く形を、DB のどこでも一つにする。UUID の列に渡す値、DB が返す値、テナント ID（[テナント ID](tenants.ja.md#テナント-id)）が、すべて同じ文字列になる。
  * テナント ID は文字列として比較する。大文字を受け付けて小文字に直すと、大文字の UUID をそのままテナント ID に渡したときに、エラーにならずにどの行とも一致しなくなる。小文字だけを受け付ければ、この誤りは最初に UUID を書き込むときにエラーとして分かる。
  * RFC 9562 は、入力では大文字と小文字を区別しないとしている。Swift の `UUID().uuidString`、macOS の `uuidgen`、SQL Server のように、大文字で出力する実装もある。それでも、公式 SDK は各言語の UUID 型を小文字の標準形式にして送るので、利用者が気にする必要があるのは、HTTP/JSON や SQL の文字列に UUID を直接書く場合だけである。
* この規則は、Protobuf と HTTP/JSON で受け渡す値と、SQL で `STRING` を `CAST` で `UUID` に変換する場合のすべてに適用する。

### 時刻と期間の規則

* `TIMESTAMP` の精度はマイクロ秒とする。Protobuf などからマイクロ秒より細かい値を受け取った場合は、マイクロ秒に切り捨てる。[明示的であり、驚かせない原則](../principles.ja.md#明示的であり驚かせない)（`DECIMAL` など）の例外とする。多くの言語の標準の時刻はナノ秒の精度を持つので、エラーにすると、ふつうに時刻を渡すだけで失敗してしまうためである。
* `TIMESTAMP` は瞬間として保存する。サーバーの OS のタイムゾーン設定は、挙動に一切影響しない。
* `TIMESTAMP('Asia/Tokyo')` のようにタイムゾーンを引数で指定した列では、そのタイムゾーンを文字列の解釈と暦の計算に使う。値そのものは瞬間として保存する。引数がなければ UTC として扱う。
* 時刻の文字列リテラルは RFC 3339 形式とし、オフセットを必須とする。ただし、タイムゾーンを引数で指定した列に対しては、オフセットのない文字列をその列のタイムゾーンの時刻として解釈する。
* `INTERVAL` の単位は、秒・分・時間・日とする。`1 day` は常に24時間として扱う。長さが一定でない「月」と「年」は持たない。
* 精度は `INTERVAL` もマイクロ秒とする。

### `NOW()`

* `NOW()` は、トランザクションを開始した時刻を返す。同じトランザクションの中では、何度呼んでも同じ値を返す。
* 一括トランザクションをサーバーがやり直す場合は、やり直すたびに、その試行を始めた時刻になる。
* リーダーの時刻は戻らない。OS の時計が後ろに飛んでも、前回の値と現在の時計の大きいほうを使う。これにより `uuidv7()` の単調性も守る。
* 評価した瞬間の時刻を返す関数（PostgreSQL の `clock_timestamp()` に相当）と、コミットした時刻を行に書き込む機能は持たない。変更をコミット順に追いかける場合は Stream を使う。
* テストで仮想時計（[開発とテスト](operations.ja.md#開発とテスト)）を進めると、`NOW()` も進む。

### 整数と浮動小数点の演算

* 整数の演算が範囲を超えた場合（`UINT64` で負になる場合を含む）は、エラー（`OUT_OF_RANGE`）とする。
* 0 で割った場合は、エラーとする。
* 整数どうしの `/` は、整数のまま、0 に近い方へ切り捨てる（`5 / 2 = 2`）。小数の結果が必要な場合は、`CAST` で `DECIMAL` に変換する。
* `FLOAT64` には、`NaN` と `±Infinity` を保存できない。保存しようとした場合はエラーとする。
* `-0.0` は `0.0` に正規化して保存する。[明示的であり、驚かせない原則](../principles.ja.md#明示的であり驚かせない)の例外とする。IEEE 754 では `-0.0` と `0.0` が比較上等しいため、索引キーや一意性の判定で表現が食い違うのを防ぐためである。

### `DECIMAL` の演算

* 列の小数点以下の桁数を超える値を入れた場合は、エラーとする。黙って丸めない。丸める場合は `round()` を明示的に書く。
* 演算の結果の型は次のとおりとする。38桁を超えた場合はエラーとする。

| 演算 | 結果の型 |
| --- | --- |
| `+`、`-` | `DECIMAL(38, max(s1, s2))` |
| `*` | `DECIMAL(38, s1 + s2)` |
| `/` | `DECIMAL(38, max(s1, s2, 9))`。収まらない桁は四捨五入する |

* 除算 `/` で収まらない桁を丸めることは、[明示的であり、驚かせない原則](../principles.ja.md#明示的であり驚かせない)の例外とする。`1 / 3` のような無限小数を式の中で計算できるようにするためである。結果を列に格納するときは丸めず、小数点以下の桁数が合わなければエラーとする。
* 丸めの関数として、`round(x, s)`（四捨五入）と `round_half_even(x, s)`（偶数への丸め）を提供する。

### `JSON`

* 余分な空白を除いて保存する。キーの順序は保証しない。
* 同じオブジェクトの中でキーが重複している場合は、エラーとする。
* 数値は、書かれたままの値を保つ。浮動小数点に変換して精度を落とすことはしない。
* 関数は SQL:2016 の標準に従う（`json_value`、`json_query`、`json_exists`、`json_object`、`json_array`。パスは SQL/JSON path）。
* 値の取り出しには、`->`（`JSON` を返す）と `->>`（`STRING` を返す）も使える。同じ目的の手段を2つ持つことは、[やり方はひとつだけ](../principles.ja.md#やり方はひとつだけ)の例外とする。単一キーの取り出しは生成列やクエリで頻繁に書き、広く定着した記法で簡潔に書ける実益が大きいためである（[広く定着した標準に従う](../principles.ja.md#広く定着した標準に従う)）。
* `->` と `->>` の右辺は、オブジェクトの単一キーを表す文字列リテラルに限る。`doc->'k'` は `json_query(doc, '$.k')` と、`doc->>'k'` は `json_value(doc, '$.k')` と同じ意味とする。配列の要素や複雑なパスには `json_query` と `json_value` を使う。
* 包含は `json_contains(doc, candidate)`、一部の書き換えは `json_set(doc, path, value)` で行う。
* `json_value` と `->>` は `STRING` を返す。数値として扱う場合は `CAST` で変換する。
* `=` は、キーの順序を無視して、中身が同じかを比べる。大小の比較はできない。
* `JSON` の列は、主キー、索引、ユニーク制約に使えない。JSON の中の値に索引を張る場合は、[生成列](sql.ja.md#生成列)に取り出して、その列に索引を張る。

### `Array(T)`

```sql
CREATE TABLE articles (
  id    UUID DEFAULT uuidv7(),
  title STRING,
  tags  Array(STRING),
  PRIMARY KEY (id)
);
CREATE INDEX articles_by_tag ON articles (tags);

SELECT * FROM articles WHERE has(tags, 'golang');
```

* 要素の型には、配列と `JSON` 以外の型を使える。配列の配列は作れない。
* 要素に `NULL` は入れられない（`Array(Nullable(T))` は作れない）。
* 列そのものは `NULL` にできない（`Nullable(Array(T))` は作れない）。値がないことは空の配列で表す。
* 関数として、`has(arr, x)`、`has_any(arr, xs)`、`has_all(arr, xs)`、`length(arr)` を提供する。要素は `arr[i]` で取り出す（1 から数える）。
* `FROM unnest(arr)` で、要素を行に展開できる。
* 比較は `=` だけができる。主キー、ユニーク制約、大小の比較には使えない。
* `Array(T)` の列に張った索引は、要素ごとにエントリを作る（multi-valued index）。`has`、`has_any`、`has_all` の絞り込みに使われる。1つの索引に含められる `Array(T)` の列は1つまでとする。
* JSON の中の配列に索引を張る場合は、生成列で `Array(T)` に変換する（例：`tags Array(STRING) AS (CAST(body->'tags' AS Array(STRING))) STORED`）。
* `TENANT BY` には使えない。

## 関数の一覧

関数の仕様は、それぞれの型や機能の節に書く。ここは索引である。

| 分類 | 関数 | 仕様 |
| --- | --- | --- |
| 文字列・バイト列 | `lower()`、`upper()`、`char_length()`、`byte_length()` | [文字列の比較](#文字列の比較) |
| 10進数 | `round(x, s)`、`round_half_even(x, s)` | [`DECIMAL` の演算](#decimal-の演算) |
| 時刻 | `NOW()` | [`NOW()`](#now) |
| JSON | `json_value`、`json_query`、`json_exists`、`json_object`、`json_array`、`json_contains`、`json_set`、`->`、`->>` | [`JSON`](#json) |
| 配列 | `has`、`has_any`、`has_all`、`length`、`unnest` | [`Array(T)`](#arrayt) |
| ID の生成 | `uuidv7()`、`uuidv4()` | [ID 生成関数](sql.ja.md#id-生成関数) |
| 採番 | `last_insert_value()` | [`last_insert_value`](sql.ja.md#last_insert_value) |
| Stream | `dead_letters()`、`scheduled_events()` | [Stream を読む](streams.ja.md#stream-を読む) |
