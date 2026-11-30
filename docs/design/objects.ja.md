# オブジェクトと名前空間

OsmiaDB では、名前空間の中に Table、Stream、Consumer を配置する。Table は可変ステートを、Stream は不変イベントログを保持し、Consumer は Stream からイベントを受け取る。

## インスタンスと名前空間

* インスタンスそのものを一つのデータベースとみなす。複数のデータベースを持つ仕組みは設けない。分離したい場合はインスタンスを分ける。
* オブジェクトの名前をまとめる単位として、名前空間（`SCHEMA`）を提供する。
* 既定の名前空間の名前は `public` とする。名前空間を書かずにオブジェクトを指定した場合は、常に `public` を指す。接続ごとに検索パスを切り替える仕組み（`search_path` など）は持たない。
* システムビュー用の読み取り専用の名前空間として `system` を予約する（[システムビュー](system-views.ja.md)）。
* `public` と `system` は削除できない（[削除](schema-changes.ja.md#削除)）。
* 名前空間はトランザクションの境界ではない。権限があれば、名前空間をまたぐトランザクションを実行できる。

```sql
CREATE SCHEMA [IF NOT EXISTS] <名前空間>;
```

```sql
CREATE SCHEMA billing;
CREATE TABLE billing.invoices ( ... );
CREATE STREAM billing.domain_events ( ... );
```

## 名前空間とテナント

* 名前空間（`SCHEMA`）は、テーブル、Stream、Consumer を業務領域ごと（`billing` など）に整理するための単位である。データの隔離には使わない。
* 顧客や組織ごとにデータを隔離する単位は、名前空間とは直交する「テナント」である。テナントを宣言したテーブルの行と、テナント ID を持つイベントは、名前空間をまたいで同じテナントに属する（[テナント](tenants.ja.md)）。
* どのテナントにも属さない行とイベントを、テナントなしのデータと呼ぶ。

## Table と Stream

Table（可変ステート）と Stream（不変イベントログ）は、それぞれ次の役割を持つ。

| 観点 | Table（可変ステート） | Stream（不変イベントログ） |
| --- | --- | --- |
| **役割** | 業務の現在状態（正規化スキーマ） | 状態遷移に伴う事実通知・非同期ジョブ |
| **定義** | `CREATE TABLE` | `CREATE STREAM` / `CREATE CONSUMER` |
| **書き込み** | `INSERT` / `UPDATE` / `DELETE` | `EMIT INTO <stream>`（存在しない Stream は `OBJECT_NOT_FOUND`）、`CANCEL` |
| **読み出し** | `SELECT`（`WHERE` 句 / 索引） | 配信は Consumer。調査や `JOIN` には `SELECT ... FROM <stream>` |
| **スキーマ方針** | 厳格な型付き列・制約 | ペイロードは不透明なバイト列（スキーマ検証はアプリ責務） |
| **テナント隔離** | `TENANT BY <列>` で宣言する | 各イベントが属性としてテナント ID を持つ |
| **仕様** | [テーブル](tables.ja.md) | [Stream](streams.ja.md)、[Consumer](consumers.ja.md) |

イベントは、業務の意図として、状態を更新するトランザクションの中で明示的に `EMIT` する。Table への書き込みを自動でイベントに変換する仕組み（CDC やトリガー）は持たない。DB が自分でイベントを出すのは、cron による合図だけである（[cron による合図](streams.ja.md#cron-による合図)）。

## Stream と Consumer

Stream はイベントを保持する不変のログであり、Consumer はそこからイベントを受け取って処理する窓口である。

* **Stream：** `EMIT` されたイベントを保持する。期間と容量の範囲で保持する `LIMITS`（1 対多の配信向け）と、消費されたら破棄する `WORKQUEUE`（1 対 1 のジョブ実行向け）の 2 つの保持方式を持つ（[Stream](streams.ja.md)）。
* **Consumer：** 1 つの Stream に結び付き、配信位置・処理中の状態・再配信を管理する。1 つの Stream に複数の Consumer を作れる。`LIMITS` では各 Consumer が独立してイベントを受け取り、`WORKQUEUE` ではフィルタが重ならないように役割を分ける（[Consumer](consumers.ja.md)）。
* **ワーカー：** アプリのプロセスが gRPC の `Consume` で Consumer に接続したものである。1 つの Consumer に複数のワーカーをつなぐと、配信を分け合って並行に処理する。
* **DLQ（Dead Letter Queue）：** Consumer ごとに自動で用意される退避先である。再配信の上限を超えたイベントや `TERM` されたイベントが移される。

イベントは、`EMIT` で Stream に入り、Consumer からワーカーへ配信され、`ACK` で完了するか、再配信（`NAK` または期限切れ）を経て DLQ へ移ることで、処理を終える。

## 名前の一意性

オブジェクトの名前は、次の範囲で一意とする。名前に使える文字と長さの規則は、[名前の規則](limits.ja.md#名前の規則)にある。

| オブジェクト | 一意性の範囲 |
| --- | --- |
| テーブル、Stream、Consumer | 名前空間の中で一意。種類が違っても、同じ名前は使えない |
| 列、索引、制約 | テーブルの中で一意 |
| ロール、トークン、トークンの発行元 | インスタンスの中で一意。名前空間には属さない |

* `CREATE TABLE` に同じ名前の列を 2 つ書いた場合は、エラー（`OBJECT_ALREADY_EXISTS`、`objectType` は `column`）とする。同じ名前のオブジェクトがすでにあるという点で、テーブルや索引の名前の重複と同じだからである。
* Consumer は、購読する Stream とは別の名前空間に置ける。その場合も、Consumer の名前は、Consumer を置いた名前空間の中で一意であればよい。
