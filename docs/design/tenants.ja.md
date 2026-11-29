# テナント

テナントは、アプリのデータを分ける一番上の単位である。顧客、組織、ワークスペース、ユーザーなど、分けておきたい単位であれば何でもよい。

テナントキーは、テーブルの行とイベントをテナントに分ける仕組みである。同じテナント ID を持つデータとイベントは一つのテナントになり、読み書き、イベントの順序、公平な配信、容量の上限、一括削除は、テナントごとに働く。テナントの中でのイベントの処理の順序は、[順序キー](streams.ja.md#順序キー)で決める。

## 宣言

```sql
CREATE TABLE invoices (
  tenant_id STRING,
  id        INT64 AUTO_INCREMENT,
  amount    DECIMAL(12, 2),
  PRIMARY KEY (id)
) TENANT BY tenant_id;
```

* `TENANT BY` には、列を一つだけ指定する。
* `TENANT BY` は、テーブルを作るときにだけ宣言できる。後から足すことも、外すことも、列を変えることもできない（[主キーと `TENANT BY`](schema-changes.ja.md#主キーと-tenant-by)）。
* 指定できる列の型は `STRING`、`UUID`、`INT64` とする。`Nullable` の列は指定できない。
* `TENANT BY` を宣言したテーブルでは、主キーとユニーク制約はテナントごとに一意となる。
* Stream では宣言は不要である。各イベントが属性としてテナント ID を持つ。

## テナント ID

* テナント ID は、常に文字列として扱う。トランザクションに指定する値も、イベントが持つ値も文字列である。
* `UUID` と `INT64` の列は、次の規則で文字列に変換して比較する。
  * `UUID` は、小文字でハイフン付きの標準形式に変換する。
  * `INT64` は、10進数の表記に変換する。
* テナント ID は文字列として比較するので、`UUID` や `INT64` の列をテナントキーにした場合は、上の規則で変換した文字列を指定する。別の表記で指定した値（大文字の UUID や、`007` のように先頭に 0 を付けた整数など）は、どの行とも一致しない。公式 SDK は、各言語の UUID 型や整数型を上の規則で変換して送る。
* テナント ID が同じデータとイベントは、一つのテナントとして扱う。

## テナントなしのデータ

* テナント ID を持たない行とイベントを、まとめて「テナントなしのデータ」（data with no tenant）と呼ぶ。
* テナントなしのデータには、`TENANT BY` を宣言していないテーブルの行と、テナント ID を持たないイベントが含まれる。
* これにより、すべての行とすべてのイベントは、どれか一つのテナントに属するか、テナントなしであるかの、どちらかになる。
* `TENANT BY` を宣言していないテーブルは、テナント ID を指定したトランザクションからも読み書きできる（[トランザクションとテナント](#トランザクションとテナント)）。テナントの間で共有するデータを置くのに使える。
* テナントなしのイベントは、テナント ID を指定したトランザクションからは見えない（[Stream を読む](streams.ja.md#stream-を読む)）。

テナントごとの上限（`max_size_per_tenant`、`max_inflight_per_tenant`）と `PURGE TENANT` は、テナント ID を持つデータとイベントにだけ適用する。テナントなしのデータには適用しない。テナント別のシステムビューは、テナントなしのイベントも、1 つの行として返す。

## トランザクションとテナント

トランザクションには、テナント ID を一つ指定できる。値はトランザクションの開始時に決まり、途中で変更できない。

| トランザクション | `TENANT BY` を宣言していないテーブル | `TENANT BY` を宣言したテーブル |
| --- | --- | --- |
| テナント ID を指定した | 読み書きできる | 指定した値の行だけを読み書きできる |
| テナント ID を指定していない | 読み書きできる | すべての行を読み書きできる。ただし `CROSS TENANT SELECT`（読む場合）または `CROSS TENANT`（書く場合）の権限が必要（[権限](security.ja.md#権限)） |

`TENANT BY` を宣言したテーブルへの書き込みは、次の規則に従う。

* **`INSERT`:** テナント ID を指定したトランザクションでは、`TENANT BY` の列を省略すると、トランザクションのテナント ID が自動で設定される。列に別の値を書いた場合はエラー（`TENANT_MISMATCH`）とする。
* **`UPDATE`:** `TENANT BY` の列の値は変更できない。変更しようとした場合はエラー（`INVALID_REQUEST`）とする。

Stream に対しては、次の規則に従う。

* **`EMIT`:** テナント ID を指定したトランザクションでは、イベントに必ずその値が付く。`TENANT` 句で別の値を書いた場合はエラー（`TENANT_MISMATCH`）とする。
* **ACK / NAK / TERM:** テナント ID を持つイベントをトランザクションの中で決着させるには、トランザクションの開始時に同じテナント ID を指定しなければならない。別の値のイベントの `receipt` を含めた場合や、テナント ID を指定していないトランザクションでテナント ID を持つイベントを決着させようとした場合は、トランザクション全体をアボートする（`TENANT_MISMATCH`）。テナントなしのイベントは、テナント ID を指定していないトランザクションで決着させる。

### 対話型トランザクションでの指定

```sql
BEGIN [FOR TENANT '<テナント ID>'];
COMMIT;
ROLLBACK;
```

```sql
BEGIN FOR TENANT 'tenant_42';
  UPDATE invoices SET status = 'PAID' WHERE id = 7;
  EMIT INTO domain_events TYPE 'invoice.paid' PAYLOAD ?;
COMMIT;
```

* この 3 つは `osmia sql` への指示であり、SQL としてサーバーに送られることはない。`osmia sql` は、`BEGIN` で `Transaction` RPC を開始し、`COMMIT` または `ROLLBACK` でそれを終える（[API](api.ja.md)）。テナント ID は文字列リテラルで書く。
* サーバーに `BEGIN`、`COMMIT`、`ROLLBACK` を送った場合はエラー（`INVALID_REQUEST`）とし、一括トランザクションまたは対話型トランザクションの API を使うよう伝える。
* テナント ID は、トランザクションの開始時に一度だけ指定する。
* 接続ごとの変数としてテナント ID を持つ仕組みは設けない。

## `TRUNCATE` と `PURGE`

```sql
TRUNCATE TABLE <テーブル> [FOR TENANT <式>];
TRUNCATE STREAM <stream> [FOR { TENANT <式> | NO TENANT }];
PURGE TENANT <式>;
```

```sql
-- テーブルや Stream の全データを消す
TRUNCATE TABLE invoices;
TRUNCATE STREAM domain_events;

-- 指定したテナントのデータだけを消す
TRUNCATE TABLE invoices FOR TENANT 'tenant_42';
TRUNCATE STREAM domain_events FOR TENANT 'tenant_42';

-- テナントなしのイベントだけを消す
TRUNCATE STREAM domain_events FOR NO TENANT;

-- 指定したテナントに関するすべてを消す
PURGE TENANT 'tenant_42';
```

* `TRUNCATE ... FOR TENANT` は、指定したテーブルや Stream から、そのテナントのデータを消す。
* `TRUNCATE STREAM ... FOR NO TENANT` は、指定した Stream から、テナントなしのイベントを消す。`FOR NO TENANT` 句の規則と、`FOR TENANT` の値が `NULL` の場合の規則は、[`SEEK`](consumers.ja.md#seek) と同じである。
* `FOR TENANT` を省略した `TRUNCATE` は、そのトランザクションから見えるデータをすべて消す。消す範囲は、`WHERE` のない `DELETE` と同じである。
  * テナント ID を指定したトランザクションでは、`TENANT BY` を宣言したテーブルと Stream について、そのテナントのデータだけを消す。
  * テナント ID を指定していないトランザクションでは、すべてのテナントのデータと、テナントなしのデータを消す。`TENANT BY` を宣言したテーブルと Stream では、`CROSS TENANT` の権限が必要である（[トランザクションとテナント](#トランザクションとテナント)）。
* `TENANT BY` を宣言していないテーブルに `FOR TENANT` を書いた場合は、エラー（`INVALID_REQUEST`）とする。
* `TRUNCATE TABLE` は、採番のカウンタを戻さない。`FOR TENANT` の有無によらない。
* `TRUNCATE STREAM` は、まだ見えていないイベントと、その Stream の Consumer の DLQ にあるイベントも消す。
* `PURGE TENANT` は、そのテナントに関するすべてを消す。対象は次のとおりである。
  * `TENANT BY` を宣言した全テーブルの行
  * 全 Stream のイベント。まだ見えていないイベントと、DLQ に移されたイベントを含む
  * テナントごとの採番のカウンタ
  * テナントごとの監視指標と、Consumer の配信状態
  * そのテナントの冪等キー
  * そのテナント ID で登録したジョブ。キャンセルして、記録を消す（[ジョブ](jobs.ja.md)）
* 削除したイベントは、Seek や Replay でも、再投入でも現れない。処理中のイベントの `receipt` は無効になり、ACK は拒否される（`RECEIPT_INVALID`）。
* `TRUNCATE` と `PURGE TENANT` は、読んだ範囲を持たず、コミットの時点のデータを消す（[競合の条件](transactions.ja.md#競合の条件)）。消す量は、トランザクションの書き込みの上限に数えない（[大きさと時間の上限](limits.ja.md#大きさと時間の上限)）。
* どちらも、他の操作と同じトランザクションで確定できる。
* テナント ID を指定したトランザクションの中で、別の値を指定した場合はエラー（`TENANT_MISMATCH`）とする。

## テナントが関わる仕様

テナントの規則のうち、他の機能の仕様の一部として書いているものの索引である。

| 仕様 | 場所 |
| --- | --- |
| テナントが異なるトランザクションどうしの競合 | [競合の条件](transactions.ja.md#競合の条件) |
| DDL は、テナント ID を指定したトランザクションに書けない | [DDL とトランザクション](schema-changes.ja.md#ddl-とトランザクション) |
| テナント ID を指定して登録した DML のジョブ | [テナントと権限](jobs.ja.md#テナントと権限) |
| 冪等キーはテナントごとに一意 | [冪等キー](transactions.ja.md#冪等キーidempotency_key) |
| 自動採番はテナントごとに 1 から | [自動採番](tables.ja.md#自動採番) |
| テナントごとの容量の上限（`max_size_per_tenant`） | [`CREATE STREAM`](streams.ja.md#create-stream) |
| テナントごとの公平な配信と `max_inflight_per_tenant` | [`CREATE CONSUMER`](consumers.ja.md#create-consumer)、[公平スケジューラ](architecture.ja.md#ルーティング公平スケジューラ領域回収gc) |
| `EMIT` の `TENANT` 句 | [`EMIT`](streams.ja.md#emit) |
| テナントごとの `SEEK` | [`SEEK`](consumers.ja.md#seek) |
| テナントごとの DLQ の再投入 | [再投入](consumers.ja.md#再投入) |
| テナント ID に使える文字 | [名前の規則](limits.ja.md#名前の規則) |
| JWT によるテナント ID の固定 | [外部の認証基盤が発行する JWT](security.ja.md#外部の認証基盤が発行する-jwt) |
| テナントに対する権限 | [権限](security.ja.md#権限) |
| システムビューに見えるテナント | [システムビューの閲覧範囲](security.ja.md#システムビューの閲覧範囲) |
| キーの先頭にテナント ID を置く物理配置 | [ストレージ投影の2系統](architecture.ja.md#ストレージ投影の2系統) |
