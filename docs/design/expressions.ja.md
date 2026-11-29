# 式と関数

この文書は、SQL の式で使える演算子、条件式、組み込み関数を定める。暗黙の型変換の禁止、`NULL` の 3 値論理、各型の算術規則は[型](types.ja.md)にある。

## 演算子

### 算術・比較・論理

| 分類 | 演算子 | 対象型と規則 |
| --- | --- | --- |
| 算術 | `+`、`-`、`*`、`/`、単項 `-` | `INT64`、`UINT64`、`DECIMAL`、`FLOAT64`（単項 `-` は `UINT64` 不可）。日時・期間の演算を含む規則は[型](types.ja.md#各型の詳細仕様)にある |
| 剰余 | `%` | `INT64`、`UINT64`。符号は左辺と同じ。0 除算はエラー（`DIVISION_BY_ZERO`） |
| 等価比較 | `=`、`!=`（`<>`） | すべての型（`JSON`・`Array(T)` を含む） |
| 大小比較 | `<`、`<=`、`>`、`>=` | `JSON`・`Array(T)` を除くすべての型 |
| `NULL` 判定 | `IS [NOT] NULL`、`IS [NOT] DISTINCT FROM` | すべての型（[NULL](types.ja.md#null)） |
| 範囲・集合 | `[NOT] BETWEEN`、`[NOT] IN` | `BETWEEN` は大小比較できる型、`IN` は等価比較できる型 |
| 論理 | `AND`、`OR`、`NOT` | `BOOL`（3 値論理） |

### 文字列・バイト列の演算子

| 演算子 | 対象型 | 内容 |
| --- | --- | --- |
| `\|\|` | `STRING`、`BYTES` | 2 つの値を連結する |
| `[NOT] LIKE` | `STRING` | パターン一致。`%` は 0 文字以上、`_` は任意の 1 文字（Unicode コードポイント）に一致する。大文字と小文字を区別する。`ESCAPE '<1文字>'` を指定できる |

### JSON の演算子

| 演算子 | 戻り値型 | 内容 |
| --- | --- | --- |
| `doc->'k'` | `Nullable(JSON)` | `json_query(doc, '$.k')` と同じ意味とする |
| `doc->>'k'` | `Nullable(STRING)` | `json_value(doc, '$.k')` と同じ意味とする |

* `->` と `->>` の右辺は、オブジェクトの単一キーを表す文字列リテラルに限る。配列の要素や複雑なパスには `json_query` と `json_value` を使う。
* 右辺の文字列は、キーそのものであり、パスではない。`doc->'a.b'` は、`a.b` という 1 つのキーの値を返す。`json_query(doc, '$."a.b"')` と同じ意味である。
* **原則の例外（[やり方はひとつだけ](../principles.ja.md#やり方はひとつだけ)）：** `json_query` / `json_value` と同じ目的の演算子を持つのは、単一キーの取り出しを生成列やクエリで頻繁に書き、広く定着した記法で簡潔に書ける実益が大きいためである（[広く定着した標準に従う](../principles.ja.md#広く定着した標準に従う)）。

### 配列の添字

* `arr[i]` で `Array(T)` の `i` 番目の要素を取り出す。添字 `i` は `INT64` で、1 から数える。
* `i < 1` または `i > length(arr)` の場合は、エラー（`VALUE_OUT_OF_RANGE`）とする。
* `i` が `NULL` の場合は、`NULL` を返す。

### 優先順位

演算子は、次の表の上にあるものほど強く結び付く。同じ行の演算子は、結合の向きの順に適用する。

| 演算子 | 結合の向き |
| --- | --- |
| `arr[i]`、`->`、`->>` | 左 |
| 単項 `-` | 右 |
| `*`、`/`、`%` | 左 |
| `+`、`-` | 左 |
| `\|\|` | 左 |
| `[NOT] BETWEEN`、`[NOT] IN`、`[NOT] LIKE` | 結合しない |
| `=`、`!=`（`<>`）、`<`、`<=`、`>`、`>=` | 結合しない |
| `IS [NOT] NULL`、`IS [NOT] DISTINCT FROM` | 結合しない |
| `NOT` | 右 |
| `AND` | 左 |
| `OR` | 左 |

* 「結合しない」演算子は、かっこなしで続けて書けない。`a < b < c` はエラー（`SQL_SYNTAX`）とする。

## 条件式

| 式 | 規則 |
| --- | --- |
| `CASE WHEN <条件> THEN <値> ... [ELSE <値>] END` | 最初に `TRUE` になった分岐の値を返す。`ELSE` を省略してどれも一致しない場合は `NULL` とする。全分岐の基底型は一致しなければならない |
| `CASE <式> WHEN <値> THEN <値> ... [ELSE <値>] END` | `<式> = <値>` で順に比較する（`NULL` との比較は `UNKNOWN` になり一致しない） |
| `COALESCE(e1, e2, ...)` | 引数を左から評価し、最初の `NULL` でない値を返す。すべて `NULL` なら `NULL` とする。全引数の基底型は一致しなければならない |
| `NULLIF(a, b)` | `a = b` が `TRUE` なら `NULL`、そうでなければ `a` を返す。`a` と `b` の基底型は一致しなければならない |

## スカラー関数

特に断りのない限り、引数のいずれかが `NULL` の場合は `NULL` を返す。

### 文字列とバイト列

| 関数 | 引数 | 戻り値 | 内容 |
| --- | --- | --- | --- |
| `lower(s)` | `STRING` | `STRING` | Unicode の単純な対応に従って、1 文字ずつ小文字に変換する。言語ごとの特別な規則は使わない（[組み込みのデータ](operations.ja.md#組み込みのデータ)） |
| `upper(s)` | `STRING` | `STRING` | Unicode の単純な対応に従って、1 文字ずつ大文字に変換する。言語ごとの特別な規則は使わない（[組み込みのデータ](operations.ja.md#組み込みのデータ)） |
| `char_length(s)` | `STRING` | `INT64` | 文字数（Unicode のコードポイント数）を返す |
| `byte_length(x)` | `STRING` または `BYTES` | `INT64` | バイト数を返す |
| `trim(s [, chars])` | `STRING` [, `STRING`] | `STRING` | 前後から指定した文字（省略時は ASCII の空白文字）を除く |
| `substring(s, start [, len])` | `STRING`, `INT64` [, `INT64`] | `STRING` | `start` 文字目（1 から数える）から `len` 文字（省略時は末尾まで）を取り出す。`start < 1` または `len < 0` はエラー（`INVALID_VALUE`）。`start > char_length(s)` のときは空文字列 `''` を返す |

### 数値

| 関数 | 引数 | 戻り値 | 内容 |
| --- | --- | --- | --- |
| `abs(x)` | `INT64` / `DECIMAL(p, s)` / `FLOAT64` | 引数と同じ型 | 絶対値を返す。`INT64` の最小値（`-2⁶³`）はエラー（`VALUE_OUT_OF_RANGE`） |
| `round(x, s)` | `DECIMAL(p, s0)`, `INT64` | `DECIMAL(p, s)` | 小数点以下 `s` 桁に四捨五入する（`0 <= s <= p`） |
| `round_half_even(x, s)` | `DECIMAL(p, s0)`, `INT64` | `DECIMAL(p, s)` | 小数点以下 `s` 桁に偶数への丸め（銀行丸め）を行う（`0 <= s <= p`） |

### 時刻

| 関数 | 引数 | 戻り値 | 内容 |
| --- | --- | --- | --- |
| `NOW()` | なし | `TIMESTAMP` | 現在のトランザクションを開始した時刻を返す |

* トランザクション開始時刻の決まり方、リーダー時計の単調性、テスト時の仮想時計の振る舞いは、[トランザクションの時刻](transactions.ja.md#トランザクションの時刻)にある。
* DML のジョブの中の `NOW()` は、[処理のしかた](jobs.ja.md#処理のしかた)にある。
* 評価した瞬間の時刻を返す関数と、コミットした時刻を行に書き込む機能は持たない。変更をコミット順に追いかける場合は Stream を使う。

### `JSON`

`json_value`、`json_query`、`json_exists`、`json_object`、`json_array` は、SQL:2016 の関数の名前を使う。引数の書き方と意味は、この節が定める。`json_contains`、`json_set`、`json_remove` は、標準にない関数である。パスには、SQL/JSON path の一部を使う（[パス](#パス)）。

| 関数 | 戻り値 | 内容 |
| --- | --- | --- |
| `json_value(doc, path)` | `Nullable(STRING)` | パスが指すスカラー値を `STRING` として取り出す（[読む関数の結果](#読む関数の結果)）。数値として扱う場合は `CAST` で変換する |
| `json_query(doc, path)` | `Nullable(JSON)` | パスが指す値を `JSON` として取り出す（[読む関数の結果](#読む関数の結果)） |
| `json_exists(doc, path)` | `BOOL` | パスが値に一致するかを返す（[読む関数の結果](#読む関数の結果)） |
| `json_object(k1, v1, ...)` | `JSON` | キー（`STRING`）と値の組から JSON オブジェクトを組み立てる。キーが `NULL` または重複した場合はエラー（`INVALID_VALUE`） |
| `json_array(v1, ...)` | `JSON` | 値の並びから JSON 配列を組み立てる |
| `json_contains(doc, candidate)` | `BOOL` | `doc` が `candidate`（`JSON`）を包含するかを返す（[包含](#包含)） |
| `json_set(doc, path, value)` | `JSON` | `path` の位置を `value` に書き換える（[`json_set`](#json_set)） |
| `json_remove(doc, path)` | `JSON` | `path` の位置の値を除く（[`json_remove`](#json_remove)） |

* `json_object` の値、`json_array` の要素、`json_set` の `value` に渡した SQL の `NULL` は、JSON の `null` として格納する（式全体を `NULL` にはしない）。
* これらの値引数にはすべての型を渡せる。`BOOL` は真偽値、数値型は JSON 数値、`STRING` は文字列、`UUID`・`TIMESTAMP`・`DATE`・`INTERVAL` は[文字列との変換](types.ja.md#文字列との変換)の形の文字列、`BYTES` は Base64 の文字列（RFC 4648 の標準の文字と、`=` の詰め物を使う）、`JSON` はそのまま、`Array(T)` は JSON 配列として格納する。

#### パス

* `path` は `STRING` の式である。次の 3 つを並べて書く。

| 書き方 | 意味 |
| --- | --- |
| `$` | 文書の全体。パスの先頭に必ず書く |
| `.<キー>` または `."<キー>"` | オブジェクトの、そのキーの値 |
| `[<n>]` | 配列の `n` 番目の要素。0 から数える |

* `.<キー>` と書けるのは、キーが ASCII の英字、数字、`_` だけからなり、数字で始まらない場合である。それ以外のキーは `."<キー>"` と書く。`"` の中は、JSON の文字列と同じ規則でエスケープする。
* `<n>` は、0 以上の 10 進数の整数で書く。
* パスに空白は書けない。
* これ以外の書き方（`[*]`、`.*`、`..`、`last`、`[1 to 3]`、`?()` のフィルタ、`.size()` などのメソッド、`lax` と `strict`）は使えない。使った場合と、パスの書き方が誤っている場合は、エラー（`INVALID_VALUE`）とする。
* そのため、1 つのパスが指す値は、多くても 1 つである。
* パスは、書いたとおりにたどる。次の場合は「一致しない」とし、エラーにはしない。
  * オブジェクトでない値に `.<キー>` を使った。
  * そのキーがない。
  * 配列でない値に `[<n>]` を使った。
  * `n` が要素の数以上である。
* **原則の例外（[広く定着した標準に従う](../principles.ja.md#広く定着した標準に従う)）：** SQL/JSON path の既定の動作（lax）は、配列を自動で開き、配列でない値を配列とみなす。OsmiaDB は、これをしない。パスが指す値が、文書の形によって黙って変わるのを避けるためである（[明示的であり、驚かせない](../principles.ja.md#明示的であり驚かせない)）。
* `Array(T)` の添字は 1 から数える（[配列の添字](#配列の添字)）。パスの `[<n>]` は、SQL/JSON path の規則に合わせて 0 から数える。

#### 読む関数の結果

| パスが指す値 | `json_value` | `json_query` | `json_exists` |
| --- | --- | --- | --- |
| 文字列 | 文字列の中身。引用符を付けず、エスケープを解く | その値 | `TRUE` |
| 数値 | 書かれたままの形の文字列 | その値 | `TRUE` |
| `true`、`false` | `'true'`、`'false'` | その値 | `TRUE` |
| `null` | `NULL` | JSON の `null` | `TRUE` |
| オブジェクト、配列 | `NULL` | その値 | `TRUE` |
| 一致しない | `NULL` | `NULL` | `FALSE` |

* `json_value` が `NULL` を返す場合は 3 つあり、結果からは区別できない。区別するには、`json_exists` か `json_query` を使う。

#### 包含

`json_contains(doc, candidate)` は、`doc` が `candidate` を包含するかを返す。包含は、2 つの値の種類の組み合わせごとに決める。

| `doc` と `candidate` | 包含する条件 |
| --- | --- |
| どちらもオブジェクト | `candidate` のすべてのキーが `doc` にある。かつ、それぞれのキーで、`doc` の値が `candidate` の値を包含する |
| どちらも配列 | `candidate` のすべての要素について、それを包含する要素が `doc` にある。順序と重複は問わない |
| どちらもスカラー（文字列、数値、`true`、`false`、`null`） | 2 つの値が `=` で等しい（[`JSON`](types.ja.md#json)） |
| 上記以外 | 包含しない |

* どのオブジェクトも `{}` を包含する。どの配列も `[]` を包含する。
* 配列は、スカラーを包含しない。配列の中に値があるかを調べるときは、`candidate` も配列で書く。
* 例：`json_contains(body, '{"items":[{"sku":"x"}]}')` は、`items` の配列の中に、`sku` が `"x"` のオブジェクトがあれば `TRUE` を返す。
* 例：`json_contains(JSON '[1,2]', '[2]')` は `TRUE` を返す。`json_contains(JSON '[1,2]', '2')` は `FALSE` を返す。

#### `json_set`

`json_set(doc, path, value)` は、`doc` の `path` の位置を `value` にした、新しい `JSON` を返す。パスを先頭からたどり、最後の位置に `value` を置く。

| たどる先 | あるとき | ないとき |
| --- | --- | --- |
| オブジェクトのキー（`.<キー>`） | 途中なら、その値へ進む。最後なら、値を置き換える | キーを足す。途中なら、空のオブジェクトを値にして進む |
| 配列の要素（`[<n>]`） | 途中なら、その値へ進む。最後なら、値を置き換える | エラー（`INVALID_VALUE`） |

* オブジェクトでない値に `.<キー>` を使った場合と、配列でない値に `[<n>]` を使った場合は、エラー（`INVALID_VALUE`）とする。JSON の `null` も、オブジェクトや配列としては扱わない。
* 配列を伸ばすことはしない。
* パスが `$` だけの場合は、`value` を JSON にした値を返す。
* 例：`json_set(JSON '{}', '$.a.b', 1)` は `{"a":{"b":1}}` を返す。

#### `json_remove`

`json_remove(doc, path)` は、`doc` から `path` の位置の値を除いた、新しい `JSON` を返す。

* パスがオブジェクトのキーに一致した場合は、そのキーと値を除く。
* パスが配列の要素に一致した場合は、その要素を除く。後ろの要素は、前に詰める。
* パスが一致しない場合は、`doc` をそのまま返す。エラーにはしない。除きたい値がすでにないので、求めた結果と同じだからである。
* パスが `$` だけの場合は、エラー（`INVALID_VALUE`）とする。
* 例：`json_remove(JSON '{"a":1,"b":2}', '$.a')` は `{"b":2}` を返す。`json_remove(JSON '["a","b","c"]', '$[1]')` は `["a","c"]` を返す。

### 配列

| 関数 | 引数 | 戻り値 | 内容 |
| --- | --- | --- | --- |
| `has(arr, x)` | `Array(T)`, `T` | `BOOL` | `arr` に `x` が含まれるかを返す |
| `has_any(arr, xs)` | `Array(T)`, `Array(T)` | `BOOL` | `arr` に `xs` の要素が 1 つでも含まれるかを返す |
| `has_all(arr, xs)` | `Array(T)`, `Array(T)` | `BOOL` | `arr` に `xs` のすべての要素が含まれるかを返す |
| `length(arr)` | `Array(T)` | `INT64` | 配列の要素数を返す |

### ID の生成

```sql
CREATE TABLE orders (
  id     UUID DEFAULT uuidv7(),
  amount DECIMAL(12, 2),
  PRIMARY KEY (id)
);
```

| 関数 | 引数 | 戻り値 | 内容 |
| --- | --- | --- | --- |
| `uuidv7()` | なし | `UUID` | 生成した順に並ぶ UUID を返す。インスタンス全体で、生成した順に単調に増える |
| `uuidv4()` | なし | `UUID` | 完全にランダムな UUID を返す |

* どちらの値も、関数を評価した時点で決まる。コミットのときではない。
* `uuidv7()` の値は、生成した順に大きくなる。コミットした順とは、一致しないことがある。行を追いかける処理には、自動採番と同じ注意が当てはまる（[自動採番](tables.ja.md#自動採番)）。
* 一括トランザクションをサーバーがやり直した場合は、やり直すたびに新しい値になる。

### 直前の挿入値の取得

```sql
INSERT INTO invoices (amount) VALUES (?);
INSERT INTO invoice_lines (invoice_id, item) VALUES (last_insert_value(invoices.id), ?);
```

* `last_insert_value(<テーブル>.<列>)` は、そのトランザクションの中で、その時点までに指定したテーブルへ最後に追加した行の、指定した列の値を返す。`AUTO_INCREMENT` の列に限らず、`DEFAULT uuidv7()` など任意の列に使える。
* 引数にはテーブルと列を直接書く。
* そのトランザクションで、まだそのテーブルに行を追加していなければエラー（`INVALID_REQUEST`）とする。
* 1 つの文で複数の行を追加した場合は、最後の行の値を返す。

## 集計関数

| 関数 | 引数型 | 戻り値型 | 対象が 0 行のとき | 規則 |
| --- | --- | --- | --- | --- |
| `count(*)` | — | `INT64` | `0` | すべての行を数える |
| `count([DISTINCT] x)` | すべての型 | `INT64` | `0` | `NULL` でない値を数える |
| `sum([DISTINCT] x)` | `INT64` / `UINT64` / `DECIMAL(p, s)` / `FLOAT64` | `INT64` / `UINT64` / `DECIMAL(38, s)` / `FLOAT64` | `NULL` | `NULL` を無視する。範囲超過はエラー（`VALUE_OUT_OF_RANGE`） |
| `avg([DISTINCT] x)` | `INT64` / `UINT64` / `DECIMAL(p, s)` / `FLOAT64` | `DECIMAL(38, max(s, 9))`（整数は `s = 0`）、`FLOAT64` は `FLOAT64` | `NULL` | `NULL` を無視する。`DECIMAL` の収まらない桁は四捨五入する |
| `min(x)`、`max(x)` | 大小比較できる型 | 引数と同じ型（`Nullable`） | `NULL` | `NULL` を無視する |

## テーブル値関数

`FROM` 句でテーブルのように読める関数である。

| 関数 | 内容・仕様 |
| --- | --- |
| `unnest(arr)` | `Array(T)` の要素を、元の並び順のまま行に展開する |
| `dead_letters(<consumer>)` | Consumer の DLQ を読む（[DLQ のイベントの列](consumers.ja.md#dlq-のイベントの列)） |
| `scheduled_events(<stream>)` | まだ見えていない時刻指定のイベントを読む（[Stream を読む](streams.ja.md#stream-を読む)） |
