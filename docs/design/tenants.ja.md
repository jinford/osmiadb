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

トランザクションと `Query` には、テナント ID を一つ指定できる。値は開始時に決まり、途中で変更できない。

* テナント ID は、リクエストの `tenant` だけで決まる。認証情報からは、補わない。
* 認証情報と権限は、リクエストを通すか、断るかだけを決める。テーブルの行とイベントを対象にする文が成功したとき、その対象と結果は、認証情報によって変わらない。

### テナント ID を指定できる認証情報

| 認証情報 | `tenant` に値を指定した | `tenant` を省いた |
| --- | --- | --- |
| JWT がテナント T に縛られている | T なら通る。別の値は断る | 断る |
| 縛られていない。`ANY TENANT` を持つ | 通る | テナント ID を指定していないトランザクションになる |
| 縛られていない。`ANY TENANT` を持たない | 断る | テナント ID を指定していないトランザクションになる |

* 断る場合は、`PERMISSION_DENIED` を返す。開始時に判定し、文は 1 つも実行しない。
* 断るかどうかは、そのテナントのデータがあるかどうかに、よらない。他のテナントがあるかどうかを、エラーから分からないようにするためである。
* JWT がテナントに縛られる条件は、[外部の認証基盤が発行する JWT](security.ja.md#外部の認証基盤が発行する-jwt)にある。
* JWT がテナントに縛られていても、`tenant` を省いたリクエストに、その値を補わない。補うと、同じリクエストの対象が、認証情報によって変わるためである。認証なしで動かす開発環境と、JWT を使う本番で、同じコードが別の行を対象にしてしまう（[誤用できない構造にする](../principles.ja.md#誤用できない構造にする)）。

### 読み書きできる範囲

| データ | テナント ID を指定したトランザクション | 指定していないトランザクション |
| --- | --- | --- |
| `TENANT BY` を宣言していないテーブルの行 | 読み書きできる | 読み書きできる |
| `TENANT BY` を宣言したテーブルの行 | 指定した値の行だけを読み書きできる | すべての行を読み書きできる。横断の権限が要る |
| テナント ID を持つイベント | 指定した値のイベントだけを読み書きできる | すべてのイベントを読み書きできる。横断の権限が要る |
| テナントなしのイベント | 読み書きできない | 読み書きできる。横断の権限は要らない |

* 横断の権限とは、読むだけの文では `CROSS TENANT SELECT` または `CROSS TENANT`、書く文では `CROSS TENANT` である（[権限](security.ja.md#権限)）。
* 横断の権限が足りなければ、エラー（`PERMISSION_DENIED`）とする。対象を、黙って絞ることはしない。権限を後から与えたときに、動いている文の対象が、黙って広がるのを防ぐためである。
* `TENANT BY` の列の値は、`UPDATE` で変更できない。変更しようとした場合はエラー（`INVALID_REQUEST`）とする。

### テナント ID を指定したトランザクションの文

* **`INSERT`:** `TENANT BY` の列を省略すると、トランザクションのテナント ID が自動で設定される。
* **`EMIT`:** イベントに、必ずトランザクションのテナント ID が付く。
* **`FOR TENANT` 句を持つ文：** 句を省略すると、トランザクションのテナント ID が使われる。
* **`ACK` / `NAK` / `TERM`:** 同じテナント ID のイベントだけを、決着できる。テナントに縛られた JWT では、決着できない（[トランザクションの外の RPC](#トランザクションの外の-rpc)）。
* 列、`TENANT` 句、`FOR TENANT` 句に別の値を書いた場合、`FOR NO TENANT` 句を書いた場合、別のテナントのイベントやテナントなしのイベントの `receipt` を含めた場合は、エラー（`TENANT_MISMATCH`）とする。決着では、トランザクション全体をアボートする。
* `TENANT_MISMATCH` は、リクエストの中の値が、トランザクションのテナント ID と食い違う場合のエラーである。誰が送っても、通らない。

### テナント ID を指定していないトランザクションの文

Stream と Consumer への文の対象と、横断の権限が要るかどうかは、次のとおりである。

| 文 | 対象 | 横断の権限 |
| --- | --- | --- |
| 句のない `FROM <stream>`、`dead_letters()`、`scheduled_events()`、`REDRIVE`、`DELETE FROM dead_letters()`、`SEEK`、`TRUNCATE STREAM` | すべてのイベント | 対象に、テナント ID を持つイベントが 1 件でもあれば、要る。なければ、要らない |
| 上の文に、`FOR NO TENANT` 句、または `tenant IS NULL` の条件を書いたもの | テナントなしのイベント | 要らない |
| 上の文に、`FOR TENANT` 句、または `tenant` の値の条件を書いたもの | そのテナントのイベント | 要る。イベントがあるかどうかに、よらない |
| `TENANT` 句のない `EMIT`、`FOR TENANT` 句のない `CANCEL` | テナントなしのイベント | 要らない |
| `TENANT` 句のある `EMIT`、`FOR TENANT` 句のある `CANCEL` | そのテナントのイベント | 要る |
| `ACK` / `NAK` / `TERM` | テナントなしのイベントだけ。テナント ID を持つイベントの `receipt` は、エラー（`TENANT_MISMATCH`）とする | 権限があっても、同じである |
| `PURGE TENANT` | そのテナント | 要らない。`PURGE TENANT` の権限だけで判断する |

* 「対象に、テナント ID を持つイベントがあるか」は、その文が読む Stream、DLQ、または、まだ見えていないイベントの全体で判定する。判定に使う条件は、`tenant` の条件だけである。`type` や `seq` などの条件は、使わない。条件に一致するかどうかで判定すると、読めないイベントの中身や位置が、エラーの有無から分かるためである。
* 判定の時点は、文が働く時点である。読む文、`REDRIVE`、`DELETE FROM dead_letters()` は、スナップショットの時点で判定する。`SEEK` と `TRUNCATE STREAM` は、コミットの時点で判定する。
* テナントを使わないアプリは、横断の権限なしで、すべての文を書ける。テナント ID を持つイベントが、ないためである。
* `EMIT` と `CANCEL` は、1 件のイベントを指す文である。そのため、句を省くと、テナントなしのイベントを指す。

### トランザクションの外の RPC

`Consume`、`Settle`、`Control` は、テナント ID を持たない。

| RPC | `ANY TENANT` を持つ | `ANY TENANT` を持たない | JWT がテナントに縛られている |
| --- | --- | --- | --- |
| `Consume` | その Consumer のイベントを、すべて受け取る | 未処理のイベントが、すべてテナントなしであれば、受け取る。テナント ID を持つイベントが 1 件でもあれば、断る | 断る |
| `Settle` | どのイベントも決着できる | テナントなしのイベントだけを決着できる。テナント ID を持つイベントの `receipt` があれば、断る | 断る |
| `Control` | テナント ID では判断しない | テナント ID では判断しない | 自分のジョブとクエリを操作できる。`ALTER CLUSTER`、`PAUSE CONSUMER`、`RESUME CONSUMER` は実行できない |

* 断る場合は、`PERMISSION_DENIED` を返す。
* `Consume` は、配信するイベントを、認証情報によって絞らない。受け取れないイベントがある間は、購読を断る。購読の途中でそうなった場合は、ストリームを切る。権限の付け忘れに、エラーで気づけるようにするためである。「未処理」の意味は、[イベントの状態](consumers.ja.md#イベントの状態)にある。
* `Settle` は、操作を適用する前に、すべての操作について権限を確かめる。1 つでも足りなければ、RPC の全体を断り、何も適用しない。無効な `receipt` は、権限の判定に含めない。
* テナントに縛られた JWT では、購読できない。トランザクションの中の `ACK`、`NAK`、`TERM` も、エラー（`PERMISSION_DENIED`）とする。ワーカーは、アプリのプロセスだからである（[Stream と Consumer](objects.ja.md#stream-と-consumer)）。テナントに渡したトークンでは、自分のテナントのイベントを、`FROM <stream>` で読める。特定のテナントに専用の処理を割り当てるには、別の Stream と Consumer を使う（[配信と順序](consumers.ja.md#配信と順序)）。
* `Control` の文の権限は、文が名指しする対象で判断する（[システムビューの閲覧範囲](security.ja.md#システムビューの閲覧範囲)）。見えない対象を名指しした場合は、その対象がない場合と同じエラー（`OBJECT_NOT_FOUND`）とする。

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
* `TRUNCATE STREAM ... FOR NO TENANT` は、指定した Stream から、テナントなしのイベントを消す。`FOR TENANT` の値が `NULL` の場合の規則は、[`SEEK`](consumers.ja.md#seek) と同じである。
* `FOR TENANT` を省略した `TRUNCATE` は、そのトランザクションから見えるデータをすべて消す。消す範囲は、`WHERE` のない `DELETE` と同じである。
  * テナント ID を指定したトランザクションでは、`TENANT BY` を宣言したテーブルと Stream について、そのテナントのデータだけを消す。
  * テナント ID を指定していないトランザクションでは、すべてのテナントのデータと、テナントなしのデータを消す。要る権限は、[読み書きできる範囲](#読み書きできる範囲)と、[テナント ID を指定していないトランザクションの文](#テナント-id-を指定していないトランザクションの文)にある。
* `TENANT BY` を宣言していないテーブルに `FOR TENANT` を書いた場合は、エラー（`INVALID_REQUEST`）とする。
* `TRUNCATE TABLE` は、採番のカウンタを戻さない。`FOR TENANT` の有無によらない。
* `TRUNCATE STREAM` は、まだ見えていないイベントと、その Stream の Consumer の DLQ にあるイベントも消す。
* `PURGE TENANT` は、そのテナントに関するすべてを消す。対象は次のとおりである。
  * `TENANT BY` を宣言した全テーブルの行
  * 全 Stream のイベント。まだ見えていないイベントと、DLQ に移されたイベントを含む
  * テナントごとの採番のカウンタ
  * テナントごとの監視指標と、Consumer の配信状態
  * そのテナントの冪等キー
  * そのテナント ID で登録したジョブ。強制終了して、記録を消す（[ジョブ](jobs.ja.md)）
* 削除したイベントは、Seek や Replay でも、再投入でも現れない。処理中のイベントの `receipt` は無効になり、ACK は拒否される（`RECEIPT_INVALID`）。
* `TRUNCATE` と `PURGE TENANT` は、読んだ範囲を持たず、コミットの時点のデータを消す（[競合の条件](transactions.ja.md#競合の条件)）。消す量は、トランザクションの書き込みの上限に数えない（[大きさと時間の上限](limits.ja.md#大きさと時間の上限)）。
* どちらも、他の操作と同じトランザクションで確定できる。
* テナント ID を指定したトランザクションの中で、別の値を指定した場合はエラー（`TENANT_MISMATCH`）とする。
* `TRUNCATE TABLE` と `PURGE TENANT` は、消すキーの範囲を、そのコミットのエントリで消す。消し方と、それより前のスナップショットからの読み取りは、[スナップショットと範囲の削除](architecture.ja.md#スナップショットと範囲の削除)にある。
* `PURGE TENANT` が消したデータは、すぐには、ディスクとバックアップから消えない。キーの範囲がディスクから消える時点は、[スナップショットと範囲の削除](architecture.ja.md#スナップショットと範囲の削除)にある。バックアップには、保持の期間（`--backup-retention`）の間、残る（[バックアップと復元](operations.ja.md#バックアップと復元)）。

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
| テナント ID をテーブルの後に置くキーの配置 | [キーの種類](architecture.ja.md#キーの種類) |
