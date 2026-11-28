# 設計の原則

仕様の各所で繰り返し使っている判断の基準を、ここにまとめる。新しい機能や仕様の変更は、これらの原則に照らして決める。原則から外れる仕様には、外れる理由を書く。

## 一つのトランザクション境界にまとめる

業務データとイベントを、単一の WAL と一つのトランザクション境界で確定する。Outbox、CDC、Inbox のような、複数のコンポーネントにまたがる整合の仕組みを利用者に組ませない。

* Table と Stream の更新、`ACK`、`SEEK`、冪等キーを、同じコミットで確定する（[概要](overview.ja.md#約束する保証)）。
* 高可用性構成でも、Table と全 Stream を1本の Raft ログで複製し、2PC を生じさせない（[内部アーキテクチャ](design/architecture.ja.md)）。

## 設定せずに使える

単一バイナリを引数なしで起動するだけで使い始められることを価値とする。利用者に判断を求める設定項目はなるべく作らず、作る場合もすべてに既定値を持たせる。

* サーバーの設定項目は、データディレクトリや TLS のような、環境によって必ず変わるものに限る（[起動と設定](design/operations.ja.md#起動と設定)）。
* Stream と Consumer は、名前だけで作れる（[`CREATE STREAM`](design/streams.ja.md#create-stream)）。
* ジョブの間の取り方のように、利用者が正しく決められない値は、設定項目にしない（[ジョブ](design/schema-changes.ja.md#ジョブ)）。

## 既定値と上限には根拠を書く

既定値と上限は、想定するユースケースと、その値が守るものから導き、導き方を仕様に書く。根拠のない値は置かない。

* 上限は、想定するユースケースと、上限が守るものから導く（[上限の決め方](design/limits.ja.md#上限の決め方)）。
* Consumer の既定値は、障害への対応にかかる時間や長期休暇の長さから導く（[`CREATE CONSUMER`](design/streams.ja.md#create-consumer)）。

## 安全な側を既定にする

既定の振る舞いでは、データを失わず、外部に開かない。危険な振る舞いは、利用者が明示的に選んだときだけにする。

* Stream が満杯になったときの既定は、古いイベントを消すことではなく、`EMIT` を拒否することとする（[`CREATE STREAM`](design/streams.ja.md#create-stream)）。
* 認証なしで動くのは `localhost` だけとし、TLS なしで外部に開くには `--insecure` を明示させる（[既定の状態](design/security.ja.md#既定の状態)）。
* `fsync` の失敗は再試行せずにプロセスを止める（[ディスクの空きと書き込みの失敗](design/operations.ja.md#ディスクの空きと書き込みの失敗)）。

## 値を黙って変えない

受け取った値を、利用者に知らせずに丸めたり、変換したりしない。表せない値や範囲を超えた値はエラーにする。

* 暗黙の型変換をしない（[NULL](design/data-model.ja.md#null)）。
* `DECIMAL` は黙って丸めない。整数の範囲の超過、`NaN` の保存はエラーとする（[データモデル](design/data-model.ja.md#型)）。
* JSON の数値は、書かれたままの値を保つ（[`JSON`](design/data-model.ja.md#json)）。
* 例外は、`TIMESTAMP` のマイクロ秒未満の切り捨てだけとする。理由は[時刻と期間の規則](design/data-model.ja.md#時刻と期間の規則)にある。

## 振る舞いを予測できるようにする

賢い最適化より、利用者が結果と実行のされ方を予測できることを優先する。実行時間が読めない機能は持たない。

* `JOIN` は書いた順に結合し、コストに基づいて並べ替えない（[SQL のスコープ](design/sql.ja.md#sql-のスコープ)）。
* `EXPLAIN` で、使う索引と、競合の判定に含まれる範囲を示す。
* 一括トランザクションは、競合しても、サーバーがやり直して必ず通す（[一括トランザクションのやり直し](design/transactions.ja.md#一括トランザクションのやり直し)）。

## 選択肢を増やさない

同じことを実現する方法を複数用意しない。選択肢は、利用者が選び方を学ぶ負担と、組み合わせの検証の負担を生む。

* 分離レベルは Serializable の一つだけとする（[トランザクション](design/transactions.ja.md)）。
* 文字列の照合順序は、バイト列の比較の一つだけとする（[文字列の比較](design/data-model.ja.md#文字列の比較)）。
* 使える機能のレベルは、インスタンス全体で一つとする（[アップグレード](design/operations.ja.md#アップグレード)）。

## DB の中には、データとイベントの仕組みだけを置く

業務のロジックはアプリに置き、DB はデータとイベントを確実に扱うことに専念する。トリガー、ストアドプロシージャ、ユーザー定義関数のような、DB の中でロジックを動かす仕組みは持たない。トリガーの役目は `EMIT` と Consumer が担う（[SQL のスコープ](design/sql.ja.md#sql-のスコープ)）。

## 決定論的な境界を守る

時刻、乱数、採番、時間の経過による状態の変化のような、実行するたびに変わりうる要素は、すべてリーダーが確定値にしてからログに記録する。State Machine は記録された結果を適用するだけにする。これにより、単一ノードから高可用性構成へ、エンジンを作り直さずに移れる（[レイヤ分離](design/architecture.ja.md#レイヤ分離と決定論的ステートマシン境界)）。

## 互換性は、足すことで保つ

一度公開した振る舞いは壊さない。変えたい場合は、既存のものを残して新しいものを足す。

* 上限は、上げることはできるが、下げることはできない。そのため、必要な範囲で控えめに決める（[上限の決め方](design/limits.ja.md#上限の決め方)）。
* gRPC の API は `v1` の中では追加だけを行い、SQL の振る舞いは原則として壊さない（[互換性](design/operations.ja.md#互換性)）。
* WAL やスナップショットの符号化は、項目を足しても古いバイナリが読み飛ばせる形にする（[アップグレード](design/operations.ja.md#アップグレード)）。

## 持たないもの

持たないことを選んだ機能と、その代わりの手段の一覧である。理由は、それぞれの仕様の場所に書く。

| 持たないもの | 代わりの手段 | 仕様 |
| --- | --- | --- |
| PostgreSQL / MySQL のワイヤプロトコルと `pg_catalog` の互換 | gRPC と HTTP/JSON | [プロダクトの立ち位置](overview.ja.md#プロダクトの立ち位置) |
| 分離レベルの選択肢 | すべて Serializable | [トランザクション](design/transactions.ja.md) |
| SAVEPOINT | — | [対話型トランザクションの結果](design/transactions.ja.md#対話型トランザクションの結果) |
| 一括トランザクションの中での条件分岐、前の文の結果の受け渡し | 副問い合わせ、`last_insert_value`、対話型トランザクション | [一括トランザクションの結果](design/transactions.ja.md#一括トランザクションの結果) |
| 1インスタンスの中の複数のデータベース | インスタンスを分ける | [インスタンスと名前空間](design/data-model.ja.md#インスタンスと名前空間) |
| 幅の違う整数型、Map 型、Struct 型 | `INT64` / `UINT64`、`JSON` | [型の一覧](design/data-model.ja.md#型の一覧) |
| 照合順序の設定 | `lower()`、`upper()` | [文字列の比較](design/data-model.ja.md#文字列の比較) |
| `INTERVAL` の「月」と「年」 | 秒・分・時間・日で書く | [時刻と期間の規則](design/data-model.ja.md#時刻と期間の規則) |
| `clock_timestamp()` に相当する関数、コミットの時刻を行に書く機能 | Stream でコミット順に追う | [`NOW()`](design/data-model.ja.md#now) |
| `VARCHAR(255)` のような長さの指定 | `CHECK` 制約 | [型の上限](design/limits.ja.md#型の上限) |
| ウィンドウ関数、再帰する `WITH`、`MERGE`、`RIGHT` / `FULL JOIN` | Stream から Read モデルに投影する | [SQL のスコープ](design/sql.ja.md#sql-のスコープ) |
| `UPDATE ... FROM`、`DELETE ... USING` | サブクエリ | [SQL のスコープ](design/sql.ja.md#sql-のスコープ) |
| `SELECT ... FOR UPDATE` / `SKIP LOCKED` | Serializable と Stream | [SQL のスコープ](design/sql.ja.md#sql-のスコープ) |
| ビュー、トリガー、ストアドプロシージャ、ユーザー定義関数、一時テーブル、シーケンス | `EMIT` と Consumer、アプリのロジック、自動採番 | [SQL のスコープ](design/sql.ja.md#sql-のスコープ) |
| 外部キー | テナントキー | [SQL のスコープ](design/sql.ja.md#sql-のスコープ) |
| 塊に分けて実行する、原子的でない更新と削除 | 対象を `LIMIT` で絞った文を繰り返す | [SQL のスコープ](design/sql.ja.md#sql-のスコープ) |
| コストに基づくオプティマイザ | 書いた順に結合する | [SQL のスコープ](design/sql.ja.md#sql-のスコープ) |
| `DROP ... CASCADE` の指定、削除の取り消し | `DROP` は常に属するものも消す。誤りは権限で防ぐ | [削除](design/schema-changes.ja.md#削除) |
| 一時的な Consumer | `SELECT ... FROM <stream>` | [`CREATE CONSUMER`](design/streams.ja.md#create-consumer) |
| 再投入の速さの制限 | 配信の速さはクレジットと `max_inflight_per_tenant` で決まる。様子を見るなら `LIMIT` | [速さの制限](design/streams.ja.md#速さの制限) |
| 接続ごとのテナント ID の変数 | `BEGIN TENANT` | [対話型トランザクションでの指定](design/tenants.ja.md#対話型トランザクションでの指定) |
| ユーザーというオブジェクト、トークンの入れ替えの機能 | トークンをロールに直接結び付ける。新しいトークンを作り、古いトークンを `DROP` する | [DB が発行するトークン](design/security.ja.md#db-が発行するトークン) |
| オブジェクトの所有者、`PUBLIC` の既定の権限、`SET ROLE` | 権限だけで判断する | [権限](design/security.ja.md#権限) |
| 監査ログの専用のテーブル | サーバーのログ | [監査](design/security.ja.md#監査) |
| 修正版の番号、Stream ごとのバージョン | 修正は次のリリースで出す。機能のレベルはインスタンス全体で一つ | [バージョンとアップグレード](design/operations.ja.md#バージョンとアップグレード) |
| YAML の設定ファイル | TOML | [起動と設定](design/operations.ja.md#起動と設定) |
