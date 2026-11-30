# 内部アーキテクチャ

この文書は、OsmiaDB の内部の構造を定める。節ごとに、規範か参考かを示す。

* **規範：** 実装が守らなければならない規則である。変えるには、仕様の変更の承認が要る。
* **参考：** 規範と、各設計書が定める振る舞いを、今の設計でどう実現するかの説明である。実装は、規範と振る舞いを守る限り、参考の内容と違ってよい。違っていても、仕様との食い違いとは扱わない。

| 節 | 位置づけ |
| --- | --- |
| [レイヤ分離と「決定論的ステートマシン」境界](#レイヤ分離と決定論的ステートマシン境界) | 規範 |
| [ストレージ投影の2系統](#ストレージ投影の2系統) | 参考 |
| [Table / State 層の符号化](#table--state-層の符号化) | 規範 |
| [ルーティング・公平スケジューラ・領域回収（GC）](#ルーティング公平スケジューラ領域回収gc) | 参考 |
| [バックアップ・復旧・スナップショット統一](#バックアップ復旧スナップショット統一) | 規範 |
| [不変条件](#不変条件) | 規範 |
| [技術選定](#技術選定) | 参考 |

* 参考の節には、振る舞いの説明も出てくる（公平な配信、保持の上限など）。振る舞いを定めるのは、各設計書である。食い違う場合は、各設計書が正しい。

## レイヤ分離と「決定論的ステートマシン」境界

位置づけ：規範

単一ノードのローカル WAL と高可用性構成の分散 Raft を、エンジン本体を変えずに差し替えられるようにするため、合意・永続化層（Log Layer）と状態適用層（State Machine）を厳密に分離する。

1. **Client / Leader 前処理層**
   * クライアント要求を受け、SQL 内の非決定要素（`NOW()`、`uuidv7()`、`uuidv4()` など）を確定値へ解決する。
   * 自動採番の値、`event_id`・`emitted_at`、リース期限切れ、時刻指定イベントの可視化、cron による合図の発行といった時間駆動の遷移も、すべてリーダー側で確定エントリ（leader entry）として生成する。
   * フォーマットの切り替えとデータの移行も、リーダーが確定エントリとして生成する（[アップグレード](operations.ja.md#アップグレード)）。
   * トランザクションは、リーダーがスナップショット（MVCC）に対して並行に実行する。コミットの検証（[競合の条件](transactions.ja.md#競合の条件)）と `LSN` の採番だけを直列に行い、確定した書き込みの結果を Log Layer へ渡す。State Machine は SQL を再実行せず、書き込みの結果を適用するだけにする。これにより、フォロワーが SQL の再実行で遅れるのを防ぎ、バージョンの異なるノードが混在しても、古い WAL を新しいバージョンで復元しても、状態が一致する。
   * リーダーは、エントリを、Log Layer へ 1 回だけ渡す。確定を返さなかったエントリを、渡し直さない。エントリの書き込みは絶対値である（[適用の冪等性](#整合性性能運用を支える内部設計と周辺部品)）。渡し直したエントリが、同じキーに書いた別のエントリより後に確定すると、新しい値を古い値で上書きする。すべてのノードが同じ誤った状態になるので、ノードの状態を比べても見つからない。
   * Log Layer がエントリを受け取らなかった場合は、そのエントリは確定しない。リーダーは、エントリを作り直してよい。トランザクションでは、コミットを、検証からやり直してよい。Log Layer がエントリを受け取った後に確定を返さなかった場合は、確定したかどうかが分からない。そのトランザクションには、`COMMIT_RESULT_UNKNOWN` を返す。公式 SDK は、冪等キーで結果を確かめてからやり直す（[冪等キー](transactions.ja.md#冪等キーidempotency_key)）。
   * 新しいリーダーは、リーダーになってから最初のエントリが確定し、それより前のエントリをすべて適用してから、コミットの検証を始める。リーダーになった後に適用したエントリは、前のリーダーが作ったものも、確定した書き込みの履歴に入れる。前のリーダーのエントリは、新しいリーダーのログにあっても、まだ確定していないことがあるためである。それらが確定するかどうかは、新しいリーダーの最初のエントリが確定するまでに決まる。
   * 新しいリーダーは、同じ位置から、`Query` とトランザクションの読み取りに答える。それまでは、リーダーを選び終えていない間と同じく、`LEADER_UNAVAILABLE` を返す。リクエストは実行していないので、公式 SDK はやり直す。読み取りは、リーダーになった後、およそノード間の 1 往復の間、止まる。理由：最初のエントリが確定するまでは、前のリーダーのエントリが確定したかどうかが、新しいリーダーには分からない。それより前に答えると、前のリーダーが成功を返したコミットを含まない状態を返しうる。これは、始める前に終わったコミットをすべて読むという規則（[読み取りの一貫性](transactions.ja.md#読み取りの一貫性)）を、黙って破る。
   * コミットの検証と読み取りを始める位置の規則は、リーダーを選び直したときにも、リーダーを移譲したとき（`ALTER CLUSTER TRANSFER LEADER`）にも、当てはまる。

2. **Log Layer（単一 WAL ＋ グループコミット）**
   * 複数トランザクションの「Table 差分＋Stream イベント群＋決着・`SEEK` 操作＋冪等キー＋定義の変更」を束ね、CRC チェックサム付きで 1 回のシーケンシャル `write` と明示的 `fsync` で確定させ、グローバル `LSN` を採番する。非同期フラッシュによる永続性の欠損は許容しない。
   * **単一ノード構成：** ローカル WAL セグメントに書き込み、オブジェクトストレージへ非同期で WAL をアーカイブする（[バックアップと復元](operations.ja.md#バックアップと復元)）。
   * **高可用性構成：** 単一の Raft グループ（3 台または 5 台）に差し替える。Table とすべての Stream を 1 本の Raft ログで複製し、2 相コミット（2PC）の発生を構造的に防ぐ（[高可用性構成](high-availability.ja.md)）。
   * **`--in-memory`：** 永続化しない Log Layer を使う。プロセスが動いている間は、下の約束を守る（[開発とテスト](operations.ja.md#開発とテスト)）。
   * Log Layer は、どの構成でも、次のことを約束する。
     * エントリに、受け取った順に `LSN` を採番する。
     * エントリを受け取らなかった場合は、そのことを、渡した側に返す。受け取らなかったエントリは、確定しない。
     * 確定を返したエントリを、失わない。再起動の後も、リーダーが替わった後も、同じである。
     * State Machine には、確定したエントリだけを、`LSN` の順に、1 回ずつ渡す。確定しなかったエントリは、渡さない。
     * 再起動した State Machine と、新しいノードの State Machine には、スナップショットと、それより後のエントリを、同じ順で渡す。

3. **Deterministic State Machine（二股投影）**
   * Log Layer から確定済みエントリを `LSN` 順に受け取り、副作用なく完全に決定論的に、Table / State 層と Stream 層の 2 系統へ反映する。

## ストレージ投影の2系統

位置づけ：参考

| 投影先 | 物理構造 | 設計規律と最適化 |
| --- | --- | --- |
| **Table / State 層** | ソート済み KV へのエンコード。キーの種類と形は、[キーの種類](#キーの種類)にある。 | トランザクションと `Query` のために任意の `LSN` 時点のスナップショット（MVCC）を提供する。添付ファイルなどの大きな値は KV 本体とは別の領域へ分離し、コンパクションでの書き直しを抑える。 |
| **Stream 層** | Stream 別の追記専用セグメントファイル（`.seg`）＋ メタデータ | ペイロード本体はアプリヒープに展開せず、不透明なバイト列のまま OS ページキャッシュを活用して運ぶ（gRPC・TLS・フィルタリングと両立しない `sendfile` は使わない）。過去ログの大量読み取り時は `posix_fadvise(DONTNEED)` 等で OLTP キャッシュの汚染を防ぐ。セグメント単位の独立 RW ロックと同時 I/O 上限で、バックグラウンド I/O が OLTP を圧迫しないようにする。 |

## Table / State 層の符号化

位置づけ：規範

Table / State 層の、キーと値の符号化を定める。符号化は、ディスク上のフォーマットの一部である。

### キーの種類

<!-- defgen begin: defs/keys.txtpb -->
| 種類 | タグ | タグの後の部分 | 値 | 内容 |
| --- | --- | --- | --- | --- |
| `table_row` | `01` | table ID, tenant ID, primary key | The row | One row of a table |
| `index_entry` | `02` | table ID, index ID, tenant ID, indexed values, primary key | Empty | One entry of an index: the values of the indexed columns of one row, and the primary key of the row |
| `unique_entry` | `03` | table ID, constraint ID, tenant ID, constrained values, primary key | Empty | One entry of a unique constraint: the values of the constrained columns of one row, and the primary key of the row |
| `auto_increment` | `04` | table ID, column ID, tenant ID | The counter of the column | The counter of one `AUTO_INCREMENT` column. A table with `TENANT BY` has one counter for each tenant |
| `idempotency_key` | `05` | tenant ID (empty for a transaction with no tenant ID), idempotency key | The hash of the request, the commit time, and the first response | One idempotency key that a committed transaction recorded |
| `job` | `06` | job ID | The statement, the state, and the progress of the job | One registered job |
| `statement_stats` | `07` | start of the period, tag, fingerprint, gRPC code, reason | The counts and the times of the row | One row of the statement statistics |
| `descriptor` | `08` | object ID | The definition of the object. The definition of a table holds its columns, indexes, constraints, highest IDs, and key encoding versions. The definition of a Consumer holds whether it is paused | The definition of one namespace, table, Stream, or Consumer |
| `name` | `09` | namespace ID (empty for the name of a namespace), name | The kind and the ID of the object | One name of a namespace, table, Stream, or Consumer |
| `id_counter` | `0a` | None | The highest object ID that the instance gave | The counter of the object IDs. The instance has one key of this kind |
| `consumer_state` | `0b` | consumer ID, tenant ID (empty for state that belongs to no tenant), unspecified parts | One part of the state of the Consumer | The state of one Consumer: the positions of the events, the receipts, and the DLQ |
| `stream_state` | `0c` | stream ID | The last scheduled time of the cron that the DB counted | The state of one Stream that the Table / State layer keeps |
| `role` | `0d` | unspecified parts | The definition of the role | One role |
| `grant` | `0e` | unspecified parts | The privileges or the role that the grant gives | One grant of privileges or of a role to a role |
| `token` | `0f` | token ID | The definition of the token: its name, its role, its expiry, and the hash of its value | One token that the DB issued |
| `issuer` | `10` | unspecified parts | The settings of the token issuer | One token issuer |
| `token_hash` | `11` | hash of the value of a token | The token ID | The token that has the hash. Authentication uses it to find the token of the value that a request sends |
| `reclaim` | `12` | LSN of the entry that made the ranges unneeded | The ranges of keys to delete | The ranges of keys that one entry made unneeded, such as the keys of a dropped table |
| `cluster_state` | `13` | None | The disk format that the cluster writes, and how far the data migrations have gone | The result of finalize that all the nodes share. The instance has one key of this kind |
<!-- defgen end: defs/keys.txtpb -->

* Table / State 層のキーは、どれも、その種類のタグで始まる。タグの後には、表の部分が、表の順に続く。タグは、16 進数で書いたバイト列である。
* どのタグも、他のタグの先頭の部分ではない。そのため、キーの種類は、キーの先頭のバイト列で決まる。利用者が選ぶ値は、タグの後にだけ現れるので、キーの種類を変えない。
* どのタグも、`ff` でないバイトを持つ。そのため、1 つの種類のキーの範囲には、上限のキーがある。1 つの種類のキーを読む走査と、消す範囲の削除は、上限を持つ。
* `tools/defgen` は、上の 2 つの規則を破る定義ファイルから、生成しない（[定義ファイル](#定義ファイル)）。
  * 理由：2 つの種類のキーが重なると、1 つの種類の走査が別の種類のキーを返し、範囲の削除が別の種類のキーを消す。エラーにはならない。重なりが一部の値でだけ起きる場合は、レビューでも見つけられない。
* 部分が `None` の種類は、タグだけでできたキーを 1 つだけ持つ。
* 一覧は、どの種類についても、少なくともタグと先頭の部分を決める。先頭の部分とは、オブジェクトの ID と、テナント ID である。表の `unspecified parts` は、その後の、決めていない部分である。この部分は、その機能を作る Milestone で決め、そのときに定義ファイルに足す。
  * 理由：一覧が今守らなければならないことは、2 つだけである。種類が重ならないことと、`DROP` と `PURGE TENANT` が 1 つのオブジェクトに 1 つの範囲を使うことである。どちらも、タグと先頭の部分で決まる。Consumer と認証の中の状態の形は、まだ設計していない。今それを決めると、それらの設計を早く決めることになる。一方、定義ファイルを正本にする規則は、一覧のすべての項目を一度に移す（[定義ファイルを正本にする一覧](../roadmap.ja.md#定義ファイルを正本にする一覧)）。
* 部分は、値の順を保つ符号化で書く。1 つの部分の、ある値の符号化は、同じ部分の別の値の符号化の先頭の部分にならない。そのため、タグと、先頭からいくつかの部分の値で決まる範囲は、その値を持つキーだけを含む。
* テナント ID の符号化は、終わりの印で終わる。終わりの印は、テナント ID の中には現れない。そのため、あるテナント ID の範囲は、それで始まる長いテナント ID のキーを含まない。
* `TENANT BY` を宣言していないテーブルのキーは、テナント ID の部分を持たない。
* キーは、テーブル、索引またはユニーク制約、テナント ID の順に絞れる。そのため、1 つのテーブルの、行、索引のエントリ、ユニーク制約のエントリ、採番のカウンタは、それぞれ 1 つの範囲である。1 つの索引のエントリと、1 つのユニーク制約のエントリも、それぞれ 1 つの範囲である。1 つのテーブルの行、1 つの索引のエントリ、1 つのユニーク制約のエントリのうち、1 つのテナントの分も、それぞれ 1 つの範囲である。テーブルへの操作が使う範囲の数は、カタログにあるテーブル、索引、ユニーク制約、`AUTO_INCREMENT` の列の数で決まり、テナントの数によらない。
  * `DROP TABLE`、`DROP INDEX`、ユニーク制約の削除、索引の作成、ユニーク制約の追加、`FOR TENANT` のない `TRUNCATE TABLE`、テナント ID を指定していないトランザクションの走査、`system.table_tenants` の 1 行が、これに当たる。`DROP TABLE` は、そのテーブルの、行、索引のエントリ、ユニーク制約のエントリ、採番のカウンタの 4 つの範囲を消す。
  * `PURGE TENANT` は、`TENANT BY` を宣言したテーブルごとに、行、索引、ユニーク制約、`AUTO_INCREMENT` の列のそれぞれについて、そのテナントの範囲を 1 つ使う。冪等キーについては、そのテナントの範囲を 1 つ使う。
  * 理由：テーブルの数は、スキーマで決まり、運用者が管理する。テナントの数は、データで決まり、上限がない。上限のない単位をキーの先頭に置くと、1 つのテーブルへの操作の費用が、データベースの全体のテナントの数に比例する。
* Consumer の状態のキーは、Consumer の ID、テナント ID の順に絞れる。そのため、1 つの Consumer の状態は、1 つの範囲である。そのうち、1 つのテナントの分も、1 つの範囲である。`DROP CONSUMER` は、その Consumer の範囲を 1 つ消す。`PURGE TENANT` は、Consumer ごとに、そのテナントの範囲を 1 つ使う。
  * 理由：状態のキーが Consumer の名前を持つと、同じ名前で作り直した Consumer が、古い状態を読む。Consumer の ID を先頭に置くと、`DROP CONSUMER` が 1 つの範囲で済む。テナント ID を次に置くと、`PURGE TENANT` が 1 つの Consumer に 1 つの範囲で済む。テーブルのキーと同じ考え方である。
* Stream の最後に数えた予定の時刻（[出す規則](streams.ja.md#出す規則)）は、`stream_state` のキーに、Stream の ID で持つ。
  * 理由：キーが Stream の名前を持つと、同じ名前で作り直した Stream が、古い Stream の時刻を引き継ぐ。CR-3 は、その Stream に `cron` を設定している間の予定の時刻を、1 回ずつ数える。古い時刻を引き継ぐと、新しい Stream が、古い Stream の予定の時刻を数える。
* ユニーク制約のエントリのキーは、索引のエントリと同じく、行の主キーで終わる。そのため、制約の列に `NULL` を持つ行も、1 つのエントリを持つ。
* 一意性は、制約の列の値がどれも `NULL` でない行についてだけ確かめる。確かめることは、その値の範囲に、その行のエントリのほかにエントリがないことである。値の範囲は、タグ、テーブルの ID、制約の ID、テナント ID、制約の列の値で決まる。
  * 理由：`NULL` を持つ行は、特別な扱いのない 1 つのエントリになる。値の範囲の読み取りは、競合の判定に使う、読んだ範囲でもある（[競合の条件](transactions.ja.md#競合の条件)）。そのため、同じ値の並行の挿入は、競合する。費用は、1 回のシークである。
  * `NULL` を持つ行をユニーク制約のエントリに入れない設計は、とらない。[索引の選び方](sql.ja.md#索引の選び方)は、`IS NULL` を等しい条件として数える。そのため、制約を使った読み取りが、`NULL` を持つ行を読み落とし、[不変条件](#不変条件)の TX-5 を破る。

### カタログ

* カタログは、名前空間、テーブル、Stream、Consumer の定義と、ロール、権限、トークン、トークンの発行元である。カタログのキーの種類は、`descriptor`、`name`、`id_counter`、`role`、`grant`、`token`、`issuer`、`token_hash` である。どれも、テナント ID の部分を持たない。
  * 理由：カタログは、どのテナントにも属さない（[DDL とトランザクション](schema-changes.ja.md#ddl-とトランザクション)）。
* 名前空間、テーブル、Stream、Consumer の定義は、`descriptor` のキーに、その ID で持つ。テーブルの定義は、列、索引、制約、最大の ID、キーの符号化の版を持つ。
  * 理由：DDL は、DML と混ぜたトランザクションで動く。DML は、読み書きするテーブルの定義を、自分のスナップショットで読む。定義を行と同じ KV のキーに置くと、定義の変更は、行の変更と同じエントリでコミットする。同じ定義を変える 2 つのトランザクションは、普通の競合の条件で競合する（[競合の条件](transactions.ja.md#競合の条件)）。特別な仕組みは要らない。
* 名前は、`name` のキーに持つ。キーは、名前空間の ID と名前である。値は、オブジェクトの種類と ID である。名前空間の名前は、名前空間の ID の部分が空のキーに持つ。
  * 理由：名前を定義とは別のキーにすると、名前の変更は、小さな書き込み 1 つで済む。行と索引のエントリのキーは、名前ではなく ID を持つので、変わらない。テーブル、Stream、Consumer は、1 つの名前空間の中で、名前を共有する（[名前の一意性](objects.ja.md#名前の一意性)）。そのため、名前の種類は 1 つでよい。
* Consumer の定義は、止めているかどうかを持つ（[一時停止](consumers.ja.md#一時停止)）。
  * 理由：止めた状態は、再起動、リーダーの交代、復元の後も変わらない。カタログは、Table / State 層の状態なので、これを満たす。
* ロール、権限、トークン、トークンの発行元は、カタログの一部である。
  * 理由：これらは、トランザクションの中の文で変わる。定義と同じキーの空間に置くと、`REVOKE` と、同じ権限を変える、または確かめる並行の文は、普通の競合の条件で競合する（[競合の条件](transactions.ja.md#競合の条件)）。
* DB が発行したトークンは、値のハッシュから、`token_hash` のキーで引く。
  * 理由：認証は、リクエストごとに行い、メモリにキャッシュする。キャッシュにないときは、リクエストが送った値から、トークンを引くキーが要る。

### キーの符号化の版

* キーの符号化には、版がある。テーブル、索引、ユニーク制約は、そのキーの符号化の版を、定義に持つ。版は、カタログの一部である。
* DB は、テーブルの行、索引のエントリ、ユニーク制約のエントリのキーを、そのテーブル、索引、ユニーク制約の定義が持つ版で読み書きする。リリースが変わっても、既存のテーブル、索引、ユニーク制約の版は変わらない。そのため、DB は、それらが持つ、すべての版を読み書きできる。
  * 理由：キーの符号化の不具合を直すと、すでにあるキーのバイト列が変わる。古い形のキーは、新しい形のキーと正しく並ばない。新しい形で探すと、古い形のキーは見つからない。索引を使った読み取りが、使わない読み取りより少ない行を返す。ユニーク制約は、重複を見逃す。どちらも、[不変条件](#不変条件)の TX-5 を破る。
* 新しい版でキーを書くことは、フォーマットを変えることである。新しい版は、finalize の後に作るテーブル、索引、ユニーク制約から使う（[アップグレード](operations.ja.md#アップグレード)）。
* 既存の索引とユニーク制約は、DDL のジョブで新しい版に移る。ジョブは、同じ定義の索引またはユニーク制約を新しい版で作り、成功したときに、古いものと入れ替える。入れ替えは、名前と定義を変えない。ジョブが失敗した場合と、強制終了した場合は、古いものが、古い版のまま残る（[ジョブの種類](jobs.ja.md#ジョブの種類)）。
  * 理由：直す単位を、インスタンスの全体ではなく、1 つの索引またはユニーク制約にするためである。インスタンスに 1 つのフォーマットの版だけで直すと、すべてのテーブルのすべてのキーを、一度に変換することになる。
* 新しい版へ移るジョブは、`ALTER INDEX <索引> ON <テーブル> REBUILD` と `ALTER TABLE <テーブル> REBUILD CONSTRAINT <制約>` で登録する（[変更できるもの](schema-changes.ja.md#変更できるもの)）。DB は、このジョブを自分では始めない。
  * 理由：作り直しは、索引の全体を書き直し、しばらくの間、2 つ分の領域を使う。そのため、いつ行うかは、運用者が選ぶ（[明示的であり、驚かせない](../principles.ja.md#明示的であり驚かせない)、[運用を設計の一部に含める](../principles.ja.md#運用を設計の一部に含める)）。新しい索引を作って古い索引を消す方法では、名前が変わる。宣言的なマイグレーションの `diff` は、それを別の索引と見る。
* 作り直しの用途は、新しい版へ移ることだけである。このストレージでは、作り直しに、ほかの利点はない。そのため、運用者が定期的に実行するものではない。
* 索引またはユニーク制約が、すでに最新の版を持っていても、文は同じように作り直す。特別な扱いはない。
* テーブルの行のキーは、新しい版へ移らない。テーブルは、作ったときの版を持ち続ける。新しい版の行のキーを使うには、新しいテーブルを作り、`INSERT ... SELECT` で行を写す。
  * 理由：DB は、どの版のキーも正しく読み書きできるので、移さなくても誤りは起きない。索引とユニーク制約のエントリは、行の主キーを含む。そのため、行のキーを移すと、そのテーブルのすべての索引とユニーク制約も書き直すことになる。めったに要らない、最も重い操作を、文として約束しない。
* 索引とユニーク制約の版は、[`system.indexes`](system-views.ja.md#systemindexes) と [`system.constraints`](system-views.ja.md#systemconstraints) で見られる。キーの符号化の不具合を直すリリースは、影響を受ける索引とユニーク制約を、リリースノートに書く。

### 値の符号化

* `DECIMAL` の値の符号化は、キーでも行でも、小数点以下の桁数が同じであれば、宣言した全体の桁数によらず同じである。
  * 理由：`DECIMAL` の全体の桁数を広げる変更を、テーブルの大きさによらず、すぐ終わらせるためである（[変更できるもの](schema-changes.ja.md#変更できるもの)）。符号化が全体の桁数を持つと、この変更は、すべての行と索引のエントリの書き直しになる。

### ID の規則

* 名前空間、テーブル、列、索引、制約、Stream、Consumer、トークンは、作るときに ID を受け取る。一度与えた ID は、別のオブジェクトに与えない。オブジェクトを削除した後も、同じである。
  * 理由：行は、値を列の ID の下に持つ。削除した列の値は、すぐには消えず、領域を後で回収する。新しい列が同じ ID を受け取ると、古い値が、新しい列の値として現れる。型が違えば、古いバイト列を、新しい列の型で読む。索引、制約、テーブルの ID も、そのキーを回収するまでは、同じである。どの場合も、エラーにはならない。
* テーブルごとに、そのテーブルが列、索引、制約のそれぞれに与えた最大の ID を持つ。名前空間、テーブル、Stream、Consumer、トークンの ID については、インスタンスが、これらに与えた最大の ID を 1 つ持つ（`id_counter`）。これらの値は、増えるだけである。新しい ID は、この値より大きい。
  * 理由：次の ID を、使っている ID の最大に 1 を足して決めると、最後の列を削除した後に、その列の ID をもう一度与える。
* これらの値は、カタログの一部であり、スナップショットに入る。そのため、復元の後も、リーダーが替わった後も、戻らない。

## ルーティング・公平スケジューラ・領域回収（GC）

位置づけ：参考

### `TYPE` ルーティングと即時起床

* Consumer の購読フィルタをメモリ上の Radix Tree に保持する。
* コミット確定時に、該当する `TYPE` で待機中の Pull Consumer をメモリ通知で即座に起床させ、ポーリング遅延をなくす。

### テナント数に依存しない公平スケジューリング

* 未完了イベントの `(テナント ID, 順序キー, seq)` だけを記録する軽量な Pending Index を持つ。
* メモリ上の Active Tenant Scheduler には、「現在未処理イベントが 1 件以上あるテナント」だけをリングキューとして保持する。アイドル状態のテナントはメモリを消費しないため、稼働中のテナント数 $O(\text{Active Tenants})$ に比例してスケールする。
* 配信時はリングを巡回し、`inflight < max_inflight_per_tenant` のテナントから順に `seq` を払い出す。`inflight` には `NAK` されて再配信を待っているイベントも含める。
* テナント内では順序キーごとの待ち行列を持つ。処理中のイベントがある順序キーは、そのイベントが決着するまで払い出しの対象から外す。払い出すのは、止められていない順序キーと順序キーのないイベントのうち最も古い `seq` とする。メモリ消費量は未処理イベントを持つ順序キーの数に比例する。
* テナントなしのイベントはリングの中で 1 枠として扱い、`max_inflight_per_tenant` の制限をかけない。

### 時刻指定イベント

* まだ見えていない時刻指定イベントは、時刻順の索引と名前の索引で管理する。
* 指定時刻を迎えると、リーダーが「見えるようになった」という確定エントリを生成し、該当するテナントの待ち行列へ加える。
* コミット時刻が T のトランザクションを確定する前に、`visible_at` が T 以前のイベントをすべて待ち行列へ加える。これにより、待ち行列の順が `visible_at` と `seq` の順（[時刻指定のイベント](streams.ja.md#時刻指定のイベント)）と一致する。

### 順不同の `ACK` とセグメント回収

* 公平配信により時系列とは異なる順序で `ACK` が返るため、先頭ポインタ単体ではなくセグメント単位の未完了カウント（またはビットマップ）で回収を管理する。
* 未完了数が 0 になったセグメントは順不同で $O(1)$ に `unlink` する。`max_age` を超過したセグメントは未完了数にかかわらず削除する。
* `'WORKQUEUE'` で歯抜け残存が長期化した場合は、生きているイベントが 50% 未満になったセグメントだけをブロック単位コンパクションで回収する。50% を閾値とすることで、Stream が使用するディスク容量を保持イベント量の最大およそ 2 倍以内に抑えつつ、詰め直しの書き込み負荷を抑制する。

## バックアップ・復旧・スナップショット統一

位置づけ：規範

Table・セカンダリ索引・Stream セグメント・Consumer の状態・Stream ごとの最後に数えた予定の時刻・採番カウンタ・冪等キー・ジョブの状態・文の統計・最後の照合の時刻・フォーマットの版と移行の進み具合のすべてを、「単一の `LSN = N` 時点の一貫したスナップショット」として書き出せる設計にする。

* **単一ノード構成（PITR）：** 定期ベーススナップショットと確定済み WAL セグメントのオブジェクトストレージ退避により、任意時点への復元を実現する。
* **高可用性構成（Raft）：** 同一のスナップショット機構を Raft の `InstallSnapshot` にそのまま用いる。
* **状態の要約：** スナップショットが含むすべての状態から計算する値である。2 つの状態が同じであれば、同じ値になる。状態が違えば、違う値になる。[検証ハーネス](../roadmap.ja.md#検証ハーネス)の照合と、高可用性構成のノードの照合（[状態の照合](high-availability.ja.md#状態の照合)）に使う。

## 不変条件

位置づけ：規範

不変条件は、[保証](../guarantees.ja.md)と各設計書の約束を、照合できる形で書いたものである。どのような障害の下でも、破ってはならない。表は、検証ハーネスが照合する範囲を示す。表にない約束も、破ってはならない。

| 番号 | 不変条件 | 定義の場所 |
| --- | --- | --- |
| TX-1 | 成功を返したトランザクションの効果は、失われない。再起動とリーダーの交代の後も、読み取りに現れる。復元した DB の状態は、OP-2 が定める | [保証](../guarantees.ja.md#原子性分離性永続性) |
| TX-2 | トランザクションの効果（行、イベント、決着、`SEEK`、`REDRIVE`、冪等キー、定義の変更、権限の変更、ジョブの登録）は、すべて現れるか、まったく現れないかの、どちらかである。エラーを返したトランザクションの効果は、現れない。結果が分からないトランザクションも、どちらか一方になる | [保証](../guarantees.ja.md#原子性分離性永続性) |
| TX-3 | コミットしたトランザクションの読み取りと書き込みの結果は、コミット順に 1 つずつ実行した場合と一致する | [トランザクション](transactions.ja.md) |
| TX-4 | あるトランザクションが成功を返した後に始めたトランザクションと `Query` は、その効果を読む | [読み取りの一貫性](transactions.ja.md#読み取りの一貫性) |
| TX-5 | コミット済みの状態は、主キー、ユニーク制約、`CHECK` 制約、`NULL` を許さない列の規則を満たす。索引を使った読み取りは、索引を使わない読み取りと同じ結果を返す | [制約](tables.ja.md#制約)、[索引](tables.ja.md#索引) |
| TX-6 | 同じテナント ID と同じ冪等キーを持つトランザクションは、TTL の間、多くても 1 回だけ効く。再送には、最初の応答を返す | [冪等キー](transactions.ja.md#冪等キーidempotency_key) |
| TX-7 | コミット時刻は、コミット順に並べたとき、戻らない | [トランザクションの時刻](transactions.ja.md#トランザクションの時刻) |
| EV-1 | `event_id` と `seq` は一意で、変わらない。同じテナントのイベントの中と、テナントなしのイベントの中で、`seq` はコミット順に増える | [識別子](streams.ja.md#識別子) |
| EV-2 | コミットしたイベントは、フィルタが一致する各 Consumer で、完了か DLQ になるまで、配信の対象であり続ける。その前になくなるのは、仕様が定めた削除のときだけである | [イベントの状態](consumers.ja.md#イベントの状態) |
| EV-3 | `ACK` をコミットしたイベントは、`SEEK` をしない限り、その Consumer に再び配信しない。DLQ のイベントは、`REDRIVE` をしない限り、配信しない | [イベントの状態](consumers.ja.md#イベントの状態) |
| EV-4 | 1 つの Consumer で、1 つのイベントの有効な `receipt` は、同時に 1 つまでである。無効な `receipt` による決着と `EXTEND` は、成功しない | [`receipt`](consumers.ja.md#receipt) |
| EV-5 | イベントは、`visible_at` より前に、配信されず、`FROM <stream>` に現れない。`CANCEL` をコミットしたイベントは、配信されない。同じ Stream、同じテナント、同じ名前の、まだ見えていないイベントは、1 つまでである | [時刻指定のイベント](streams.ja.md#時刻指定のイベント) |
| EV-6 | 1 つの Consumer で、同じ順序キーのイベントが、同時に 2 件以上、処理中にならない。同じ順序キーのイベントは、見えるようになった順に配信する | [順序キーによる直列配信](consumers.ja.md#順序キーによる直列配信) |
| EV-7 | テナントごとの処理中のイベントの数は、`max_inflight_per_tenant` を超えない | [配信と順序](consumers.ja.md#配信と順序) |
| EV-8 | 配信できるイベントを持ち続けている 2 つのテナント（テナントなしのイベントは、1 つのテナントとして数える）について、その間に配信した件数の差は、1 を超えない | [配信と順序](consumers.ja.md#配信と順序) |
| EV-9 | Stream が保持する容量は `max_size` を、テナントごとの容量は `max_size_per_tenant` を、DLQ の容量は `dead_letter_max_size` を超えない | [`CREATE STREAM`](streams.ja.md#create-stream) |
| EV-10 | `PAUSE CONSUMER` が成功を返した後、`RESUME CONSUMER` まで、その Consumer は配信しない | [一時停止](consumers.ja.md#一時停止) |
| CR-1 | 合図の `emitted_at` は、`_scheduled_at` 以後である。`_scheduled_at` は、合図を出した時点の `cron` と `cron_time_zone` が表す予定の時刻である | [出す規則](streams.ja.md#出す規則) |
| CR-2 | 1 つの Stream で、合図の `_scheduled_at` は、出した順に増える。同じ予定の時刻の合図は、再起動、リーダーの交代、復元をまたいでも、2 件出ない | [出す規則](streams.ja.md#出す規則) |
| CR-3 | `cron` を設定している間に過ぎた予定の時刻は、合図になったか、出さなかった回に数えたか、出せずに待っているかの、どれか 1 つである | [出す規則](streams.ja.md#出す規則) |
| TN-1 | テナント ID を指定したトランザクションは、他のテナントの行とイベントを、読まず、書かない | [トランザクションとテナント](tenants.ja.md#トランザクションとテナント) |
| TN-2 | `PURGE TENANT` をコミットした後、そのテナントの、それまでの行とイベントは、読み取りにも配信にも現れない | [`TRUNCATE` と `PURGE`](tenants.ja.md#truncate-と-purge) |
| TN-3 | テーブルの行とイベントを対象にする文が成功したとき、その対象と結果は、リクエストと DB の状態だけで決まる。認証情報と権限は、成功するかどうかだけを変える | [トランザクションとテナント](tenants.ja.md#トランザクションとテナント) |
| OP-1 | オンラインのスキーマ変更の間も、この表の不変条件が成り立つ。失敗または強制終了した DDL のジョブの後は、変更前のスキーマの状態になる | [スキーマの変更](schema-changes.ja.md)、[ジョブ](jobs.ja.md) |
| OP-2 | ある時点への復元の結果は、その時点までにコミットしたトランザクションを、コミット順に実行した状態と一致する。Consumer の状態、最後に数えた予定の時刻、採番のカウンタ、冪等キー、その時点までに保存した文の統計を含む | [バックアップと復元](operations.ja.md#バックアップと復元) |
| OP-3 | 高可用性構成のすべてのノードは、同じ位置まで適用したとき、同じ状態になる | [高可用性構成](high-availability.ja.md) |
| JB-1 | 1 つの DML のジョブは、それぞれの主キーに、文を多くても 1 回だけ当てる。成功したジョブは、ジョブの間ずっと存在し、他のトランザクションが書き換えなかった行に、文をちょうど 1 回当てている。`INSERT ... SELECT` のジョブでは、読む元のテーブルの主キーと行を指す | [処理のしかた](jobs.ja.md#処理のしかた)、[読む元と入れる先](jobs.ja.md#読む元と入れる先) |
| JB-2 | DML のジョブの塊について、行の変更と、ジョブが進んだ位置は、どちらも現れるか、どちらも現れないかである | [処理のしかた](jobs.ja.md#処理のしかた) |
| JB-3 | `PAUSE JOB` または `KILL JOB` が成功を返した後は、そのジョブの塊は、確定しない | [状態と操作](jobs.ja.md#状態と操作) |
| JB-4 | DML のジョブのそれぞれの塊は、TX-1 から TX-5 と、TN-1 を満たす | [ジョブ](jobs.ja.md) |
| EL-1 | エラーとログに、秘密とデータの値は現れない | [エラーとログに書かないもの](errors-and-logs.ja.md#エラーとログに書かないもの) |
| EL-2 | エラー 1 つの大きさは、上限を超えない | [大きさ](errors-and-logs.ja.md#大きさ) |
| EL-3 | プロセスを止めると定めた場合には、必ず止まる。再起動した後の状態は、この表の不変条件を満たす | [プロセスを止める場合](errors-and-logs.ja.md#プロセスを止める場合) |
| EL-4 | ログの各行は、JSON として読める。`info` 以上の行は、一覧にある `event` を持つ | [ログ](errors-and-logs.ja.md#ログ) |

検証ハーネスは、障害を注入しながら、並行の更新・対話型トランザクション・一括トランザクション・冪等キーの再送・テナント隔離と `PURGE TENANT`・`EMIT`・公平消費・`SEEK`・`REDRIVE`・cron による合図・Consumer の一時停止・オンラインのスキーマ変更・DML のジョブを回し、この表の不変条件が 1 件も破られないことを確かめ続ける。注入する障害、照合の方法、合格の基準、作る時期は、[ロードマップ](../roadmap.ja.md#検証ハーネス)にある。新しく機能を追加するときは、その機能の不変条件をこの表に足し、検証ハーネスに加える。

## 技術選定

位置づけ：参考

この節は、実装に使う言語、主要な部品、最初の公式 SDK の言語の選定結果と、その理由、およびリポジトリの構成を示す。選ぶ条件には、[設計原則](../principles.ja.md)と、ディスク、時計、ネットワークをテストから差し替えられることを含める。

### 実装言語と最初の公式 SDK

| 対象 | 選定 | 主な理由 |
| --- | --- | --- |
| **サーバー・CLI・検査基盤** | **Go 1.27**（`go.mod` の `toolchain` でパッチ版まで固定。`CGO_ENABLED=0`） | サーバーと CLI を 1 つの静的バイナリにまとめやすい（[起動と設定](operations.ja.md#起動と設定)）。単一ポートでの gRPC / Connect 多重化、Pure Go のソート済み KV、Raft、AWS SDK の基盤が揃っている。標準ライブラリに `encoding/json/jsontext`、`uuid`、`log/slog`、`http.Protocols`（`h2c`）、`testing/synctest`、`unicode` があり、外部依存を抑えられる |
| **最初の公式 SDK** | **Go**（`sdk/go`） | サーバーとツールチェーンを共有でき、検証ハーネスへそのまま組み込める |

* Unicode のデータの版は、Go の版で決まる（`unicode.Version`）。そのため、Go の版を上げることは、組み込みのデータの版を変えることとして扱う（[組み込みのデータ](operations.ja.md#組み込みのデータ)）。Go の版は、リリースのときだけ上げる。
* `CGO_ENABLED=0` では、Pebble の zstd 圧縮は Pure Go の実装になる。cgo の実装より遅いので、圧縮の方式は性能を測ってから決める。

Go の型検査では防げない誤りを抑えるため、CI の静的解析で次を強制する。

* エラーの無視（`errcheck`、`errorlint`）と、列挙の型の分岐漏れ（`exhaustive`）を禁止する。
* `internal/statemachine` から、`os`、`net`、`runtime`、`math/rand`、`math/rand/v2`、`crypto/rand` を参照することを禁止する（`depguard`）。
* 時計の抽象を通さない時刻の取得と待ち（`time.Now`、`time.Since`、`time.Until`、`time.After`、`time.AfterFunc`、`time.NewTimer`、`time.NewTicker`、`time.Tick`、`time.Sleep`）と、`fmt.Print*` を禁止する（`forbidigo`）。`time.Time` と `time.Duration` の型は使ってよい。
* `internal/statemachine` で、UUID の生成（`uuid.New*`）を禁止する（`forbidigo`）。生成はリーダーの前処理で行う。
* `internal/statemachine` で、`map` の巡回順に依存する処理、goroutine の起動、`select` を禁止する。`map` を巡回するときは、キーを並べ替えてから巡回する。Go の `map` の巡回順と `select` の選択は実行ごとに変わり、`golangci-lint` の既存の検査では防げないため、自作の analyzer（`tools/detcheck`）で検査する。
* エラーとログを組み立てる呼び出し（`dberr.New`、`dberr.Field`、`logging` の `Debug`、生成した `event` の関数）で、`message` を定数に限り、引数を定数と整数・浮動小数点数・真偽値の型に限る（自作の analyzer `tools/msgcheck`）。データの値が入らないことを、テストが通らない経路も含めて確かめるためである（[エラーとログに書かないもの](errors-and-logs.ja.md#エラーとログに書かないもの)）。名前など書いてよい値を渡す場所には、理由を添えた印（`//msgcheck:allow`）を付ける。
* パッケージの依存方向は、自作の検査（`tools/archcheck`）で強制する。`go list -deps` の結果を、[ディレクトリ構成](#ディレクトリ構成)の依存方向と照合する。`depguard` は許可と禁止の一覧であり、層の方向を表しにくいためである。

### 主要な部品

| 部品 | 選定 | 理由と設計方針 |
| --- | --- | --- |
| **SQL のパーサ** | **自作**（字句解析器＋再帰下降＋Pratt パーサ） | OLTP に絞った構文、[予約語](sql.ja.md#予約語)、`EMIT` や `TENANT BY` などの独自の文、リテラル値をエラー文面に書かない規則（[エラーとログに書かないもの](errors-and-logs.ja.md#エラーとログに書かないもの)）をそのまま実装できる。既存の OSS SQL パーサは他 DB の方言が大きく、予約語やエラー処理で衝突する |
| **ソート済みの KV**（Table / State 層） | 内部の `KVStore` 抽象 ＋ **`github.com/cockroachdb/pebble/v2`**（将来自作 LSM-Tree へ差し替え可） | Pure Go で OLTP の実績があり、範囲削除（`PURGE TENANT` 用）、ハードリンクによる静止点（`Checkpoint`）、VFS の差し替え、大きな値の分離を備える。永続化は Log Layer の単一 WAL が担うため、Pebble 側は `DisableWAL: true` とする |
| **大容量値の分離** | **Pebble の値の分離**（`ValueSeparationPolicy`） | 閾値（目安 16 KiB）を超える値を、Pebble が blob ファイルへ分離する。大きな値はコンパクションで書き直されず、[行の上限](limits.ja.md#大きさと時間の上限)いっぱいの行でもコンパクションと GC を圧迫しない。blob ファイルは Pebble の一部なので、チェックポイントと復旧で別の系統として扱わなくてよい。この機能は Pebble では Experimental であり、カラム形式のブロックを使うフォーマットの版を要する。使うフォーマットの版は固定する。足りないと分かった場合に限り、`KVStore` の外側に自作の `BlobStore` を足す |
| **Log Layer と Raft** | 単一 WAL（グループコミット・同期 `fsync`・CRC32C）は**自作**。高可用性構成は **`go.etcd.io/raft/v3`** | `etcd/raft` はネットワークとストレージを持たない純粋なステートマシン実装であり、[レイヤ分離](#レイヤ分離と決定論的ステートマシン境界)にそのまま収まる。`ReadIndex`、リーダー移譲、Learner 経由のメンバー変更に対応する。ノード間通信は mTLS 付き gRPC とする。Raft ログの保存とスナップショットの転送は、[Raft の Log Layer](#raft-の-log-layer) にある |
| **Stream 層** | **自作**（`.seg` セグメント＋疎索引＋順不同 `ACK` 回収・コンパクション） | OS ページキャッシュの活用と、VFS 経由の `Fadvise(DONTNEED)`、セグメント単位の回収とブロックコンパクションを仕様どおりに制御する。`Fadvise` は Linux では `golang.org/x/sys/unix` を使い、それ以外の OS では何もしない。何もしなくても、変わるのはキャッシュの効率だけである |
| **gRPC と Connect** | **`buf`** ＋ **`google.golang.org/protobuf`** ＋ **`connectrpc.com/connect`** ＋ 標準 `net/http` | 1 つのポートで gRPC（双方向ストリーム含む）、Connect の HTTP/JSON、`/metrics`、`/healthz`、`/readyz`、`/leaderz` をすべて受けられる（[エンドポイントと認証](operations.ja.md#エンドポイントと認証)）。`google.rpc.ErrorInfo` も両プロトコルでそのまま返せる。双方向ストリームを gRPC 専用に絞る規則はインターセプタで強制する。gRPC の受信上限（既定 4 MiB）と Connect の `ReadMaxBytes` は、[リクエストと応答の上限](limits.ja.md#大きさと時間の上限)に、エンコードの余白を足した値に設定する |

### Raft の Log Layer

* **Raft ログの保存：** `etcd/raft` の `Storage` は、自作の Raft ログで実装する。Raft ログは、単一 WAL と同じセグメントの形式、CRC32C、グループコミット、同期 `fsync` の実装を共有する。違いは、まだ確定していない末尾を切り詰めて書き直せることと、`HardState` を保存することである。単一 WAL は確定したエントリだけを追記するので、この 2 つを持たない。
* **スナップショットの転送：** `raftpb.Snapshot.Data` はメモリ上のバイト列なので、統一スナップショットの本体を入れない。`Data` には、スナップショットの `LSN`、ファイルの一覧、各ファイルの大きさとチェックサムだけを入れる。ファイルの本体は、ノード間の gRPC ストリームで塊に分けて送る。受け取る側は、一時ディレクトリに受けてチェックサムを確かめてから、状態を置き換える。
* **大きなエントリ：** `MaxSizePerMsg`、`MaxCommittedSizePerReady`、`MaxUncommittedEntriesSize` は、[トランザクションの書き込みの上限](limits.ja.md#大きさと時間の上限)を持つエントリが 1 つで通る値に設定する。
* **WAL のアーカイブ：** 高可用性構成では、リーダーが確定したエントリだけをアーカイブする（[バックアップとアップグレード](high-availability.ja.md#バックアップとアップグレード)）。
* **捨てられた提案：** `etcd/raft` の `Propose` がエラーを返したエントリは、ログに入っていない。これが、Log Layer が受け取らなかったエントリである。ログに入った後にリーダーが替わったエントリが確定するかどうかは、新しいリーダーのログに残るかどうかで決まる。前のリーダーには、どちらになるかが分からない。
* **リーダーになってから最初のエントリ：** `etcd/raft` が、リーダーになったときに足す空のエントリである。これが確定すると、それより前のエントリもすべて確定する。
* **状態の照合：** 各ノードは、照合のエントリを適用した後、次のエントリを適用する前に、読み取りの視点を作る（[状態の照合](high-availability.ja.md#状態の照合)）。視点は、Table / State 層の、その `LSN` の時点の Pebble のスナップショットと、Stream 層の各セグメントの、その位置での有効長である。どちらも、データを書かずに作れる。要約は、この視点から、State Machine の外で計算するので、適用は止まらない。計算の間、Pebble は、スナップショットから見える古い版を、コンパクションで消さずに残す。計算を終えたら、視点を放す。要約は、ノード間の gRPC でリーダーに伝える。

### 整合性・性能・運用を支える内部設計と周辺部品

* **適用の冪等性：** State Machine への適用は、絶対値の書き込み（キーへの値の Put と Delete、セグメントの決まった位置への追記）だけで行う。今の値に足す形の適用（カウンタの加算など）は使わない。カウンタ、未完了の数、処理中の数、採番の値は、リーダーが計算した結果の値をエントリに入れる。復旧のとき、Pebble の状態がチェックポイントより先に進んでいても、再適用で正しい状態に戻すためである。Recording VFS による復旧の総当たりで、この性質を検証する。
* **2 系統ストレージのチェックポイントと復旧：** Pebble の自動フラッシュは、いつでも起こる。そのため、Pebble の永続化された状態は、`.seg` の `fsync` より先に進むことがある。これに備えて、独立した `checkpoint.meta` を持つ。チェックポイント時は「`.seg` の `fsync` → Pebble のフラッシュ → `checkpoint.meta`（`checkpoint_lsn`、`checkpoint_lsn` のエントリのリーダーの時刻、各セグメントの有効バイト長）の原子的更新と `fsync`」の順に確定する。Pebble の各バッチには、そのバッチの `LSN`（`applied_lsn`）を入れる。復旧時は、各セグメントを有効長へ切り戻し、`checkpoint_lsn + 1` から WAL を再適用する。リーダーの時刻が戻らないことの検査は、`checkpoint.meta` のリーダーの時刻から始める。WAL の該当するセグメントは消えていることがあり、Pebble の状態はチェックポイントより先に進んでいることがあるためである。Pebble の `applied_lsn` が `checkpoint_lsn` より小さい場合は、ディスクの状態が壊れているので、プロセスを止める。WAL は `checkpoint_lsn` 以下のセグメントだけを消してよい。
* **配信状態と時間駆動遷移の永続化：** リーダーが替わっても `receipt` と `ack_wait` を引き継ぐため（[リーダーが替わるとき](high-availability.ja.md#リーダーが替わるとき)）、配信、`EXTEND`、期限切れ、時刻指定イベントの可視化、cron の合図も、グループコミットに乗る確定エントリとして Log Layer を通す。
* **Stream の回収とスナップショット：** `Query` とトランザクションは、スナップショットを保持している間、その時点のイベントを読む。状態の照合の視点も、同じである。そのため、`ACK` による `unlink`、`max_age` による削除、ブロックコンパクションで消すデータは、それより古い `LSN` のスナップショットと視点がすべて解放されるまで、ディスクに残す。`Query` とトランザクションのために待つ時間は、長くても[スナップショットを保持できる時間](limits.ja.md#大きさと時間の上限)までである。照合の視点のために待つ時間は、要約の計算を終えるまでである。
* **内部シリアライズ（前方互換と順序保存）：** KV キーは自前の順序保存エンコーディング、WAL メタ・カタログ・スナップショットメタは内部 Protobuf、Table 行本体はカラム ID タグ付き TLV とする。キーと値の符号化の規則は、[Table / State 層の符号化](#table--state-層の符号化)にある。WAL 内の大容量ペイロードはメタ Protobuf の後ろへ生バイト列として分散書き出しし、コピーを抑える。
* **競合検証（OCC）：** `github.com/tidwall/btree/v2` で、直近の確定書き込みの履歴（`CommitHistory`）を保持する。
  * 履歴には、[競合の条件](transactions.ja.md#競合の条件)が書き込みとして数えるものをすべて入れる。Table と索引のキー、Stream のイベントが足される・消える・見えるようになる範囲、`NAMED` の名前、定義の変更である。
  * 履歴は、生きている最古のスナップショットより後の分を、キーの粒度のまま保持する。粗い区間へ畳み込まない。畳み込むと、競合の条件にない競合が起き、テナントが異なる `TENANT BY` のテーブルどうしの競合も起きるためである。
  * 保持する期間は、[スナップショットを保持できる時間](limits.ja.md#大きさと時間の上限)で上限が決まる。履歴がメモリの予算を超えた場合は、古い部分を VFS 上の一時領域へ退避し、検証のときに読み出す。
* **大容量行とメモリの予算管理：** 一括トランザクションは入口の重み付きセマフォ（`golang.org/x/sync/semaphore`）で同時作業メモリを制限し、空きを待つ（仕様外のエラーは増やさない）。対話型トランザクションの大容量書き込みは VFS 上の一時ファイルへステージングし、セマフォのデッドロックとヒープ占有を防ぐ。読み取り・ソート・結合では、大きな値を Pebble の `LazyValue` のまま運び、出力直前に実体化する。`sync.Pool` は 256 KiB 以下に限定し、Go のランタイムのメモリの上限は、OS ページキャッシュ用に余白を残して決める（[メモリの上限](operations.ja.md#メモリの上限)）。冪等キーの同一性比較は、`tag` を除いたリクエストの SHA-256 ハッシュだけを保存して行う。
* **書き込みの帯域：** 大きな値は、WAL に 1 回、Pebble のフラッシュで blob ファイルに 1 回、合わせて 2 回書く。[トランザクションの書き込みの上限](limits.ja.md#大きさと時間の上限)が見積もる待ち時間は WAL の直列の書き込みだけだが、フラッシュも同じディスクの帯域を使う。固定した版の Pebble には、フラッシュとコンパクションの書き込みの速さを制限する設定がない。そのため、次の設定で、フラッシュとコンパクションが WAL の書き込みを圧迫するのを和らげる。
  * `BytesPerSync`：Pebble は、データのファイル（SST と blob）を書く途中で、このバイト数ごとに同期する。OS がたまった書き込みをまとめて書き戻し、ディスクを長く占めるのを防ぐ。
  * `CompactionConcurrencyRange`：同時に走るコンパクションの数を抑える。
  * `TargetByteDeletionRate`：Pebble が古い SST ファイルを消す速さを抑える。まとめて消すと、SSD の遅延が増えることがあるためである。
  * これらは、帯域の上限ではない。大きな値のフラッシュの間は、コミットの待ち時間が、上限が見積もる待ち時間より長くなりうる。
* **型・組み込みデータ・`cron`：**
  * `DECIMAL(38, s)` は `github.com/cockroachdb/apd/v3` を使う（128 ビット相当の 0 alloc 経路と、38 桁乗除の中間精度を安全に扱うため）。文字列構文と桁の規則は薄いラッパーで検証する。
  * `JSON` は標準 `encoding/json/jsontext` の `Decoder` / `Encoder` で厳密検証・重複キー拒否・孤立サロゲート拒否・最小エスケープを行う。数値の元の表記とキーの UTF-8 バイト順を守るため、`Canonicalize()` は使わない。
  * `UUID` は標準 `uuid` を基底型・`uuidv4()`・出力・比較に使い、小文字 36 文字の厳密パースと、単調なリーダー時計に連動する `uuidv7()` 生成だけを薄いヘルパーで持つ。標準の `uuid.Parse` は波括弧、`urn:uuid:`、ハイフンなしの形も受け付けるので、パースの前に形を確かめる。
  * IANA Time Zone Database（`zoneinfo.zip` と版番号）は `internal/tzdata/` に同梱して `//go:embed` で組み込む。`time.Time.ZoneBounds()` を使った共通のローカル時刻解決ヘルパーを置き、`TIMESTAMP`、`DATE` 変換、`cron` の夏時間規則を統一して扱う。`cron` のパーサとスケジュール計算はビットマスク表現で自作する。
* **認証・観測・バックアップ・CLI：**
  * JWT / JWKS：`github.com/lestrrat-go/jwx/v4` のコア（`jwk`、`jws`、`jwt`。`jwt.WithClock` で時計を注入）と、`golang.org/x/sync/singleflight` を使った自前 JWKS キャッシュ。
  * 監視・ログ：`github.com/prometheus/client_golang`（独自 `Registry` で仕様外の指標を出さない）と、標準 `log/slog` の専用ラッパー。
  * バックアップ：`github.com/aws/aws-sdk-go-v2`（`config` と `service/s3`）およびローカル `file://` を共通の `BackupStore` で抽象化する。
  * CLI・設定：`github.com/spf13/cobra`、`github.com/pelletier/go-toml/v2`（`DisallowUnknownFields`）＋自前設定ローダー、`github.com/reeflective/readline`、`github.com/mattn/go-runewidth`。
* **依存の管理：** CI で、すべての依存のライセンスを許可の一覧と照合する。リリースのときに、SBOM を作ってバイナリに添える。
  * ワークフローは、リポジトリの外の action を、コミットのハッシュで指定し、同じ行のコメントにタグを書く。タグは、action の持ち主が別のコードへ動かせるためである。動いたコードは、ワークフローの権限で CI の中で動く。CI は、`tools/pincheck` で、ハッシュのない指定を拒む。
  * CI で、`govulncheck` を使い、リポジトリの各モジュールの依存を、既知の脆弱性の一覧と照合する。依存の版は、ワークスペースではなく、各モジュールの `go.mod` から読む。利用者は、その版でモジュールをビルドするためである。

### テストでの差し替えと検査基盤

テスト専用のビルドは、Go のビルドタグ（`//go:build osmiatest`）で分離する。障害注入の口、場面カウンタ、欠陥スイッチはリリースするバイナリに含めず、公開 RPC にも足さない。外部プロセスからの操作には、`osmiatest` ビルド時だけ開く制御用の Unix ドメインソケットを使う。

* **ディスクの差し替え：** WAL、Raft ログ、Pebble（`pebble/vfs.FS` アダプタ経由）、Stream、一時ファイル、`Statfs` のすべてを共通の `VFS` インターフェースに通す。通常 OS、`--in-memory` 用のメモリ実装、障害注入と空き容量操作、すべての `Write` / `Sync` 境目を記録して復旧を総当たりする Recording VFS を切り替えられる。Recording VFS は、`fsync` していない書き込みの消失、書きかけの書き込み、ディレクトリの `fsync` 前のファイルの作成と名前の変更の消失を再現する。
* **時計の差し替え：** すべての時刻参照を `Clock` インターフェースに集約する。`--in-memory` の仮想時計と、ディスク永続・高可用性構成への時計注入の両方に対応する。
* **ネットワークの差し替え：** Raft ノード間通信（gRPC のダイヤラとリスナ）、S3 バックアップ（`http.RoundTripper`）、JWKS 取得のすべてで、切断・遅延・分断を注入できる。
* **ファズテスト：** SQL のパーサ、`JSON`・`DECIMAL`・`UUID`・`TIMESTAMP` のパース、`cron` のパーサ、WAL とセグメントの読み込みに、Go 標準のファズテストを置く。
  * ディスクのバイト列を読む復号の対象は、次の 2 つの性質を確かめる。1 つ目は、受け付けたバイト列を符号化し直すと、同じバイト列になることである。この版が読み飛ばす拡張の部分を持つ入力は、1 つ目の性質から除く。2 つ目は、復号が割り当てるメモリが、入力の 1 バイトあたりの上限に収まることである。
    * 理由：ディスクのバイト列は、壊れることがある。入力の中の長さで割り当てる復号は、数バイトの破損から、すべてのメモリを使い切る。そのときプロセスは、`data_corrupted` で止まる代わりに、メモリ不足で落ちる。1 つの値に 2 つのバイト列を受け付ける復号は、同じ内容を持つ 2 つのストアのバイト列を、違うものにする。
  * 定期のジョブ（`.github/workflows/fuzz.yml`）が、毎日、それぞれの対象を決まった時間だけ動かす。このジョブは、必須のチェックではない。
    * 理由：CI のテストは、残した入力だけを流す。残した入力は、一度見つけたものを再生するだけで、新しい入力を探さない。
  * 対象を壊す入力を見つけたジョブは、失敗し、その入力を実行の成果物に残す。不具合を直す変更は、その入力を、その対象の `testdata/fuzz` に足す。以後のテストの実行は、毎回それを再生する。
* **検査ツールと外部基準：** 文書の検査・規則の台帳・網羅の検査は Go と `github.com/yuin/goldmark` で実装する。独立したテスト用基準として、10 進数には Go 標準 `math/big.Rat`、JSON には公開テスト集を使う。Unicode には、`unicode.Version` と同じ版の Unicode Character Database のファイル（`test/testdata/ucd/`）を使う。タイムゾーンには、`internal/tzdata/` に同梱したデータの元ファイルを使う。
* **SDK の契約テスト：** `spec/sdk-contract/` には、言語に依存しない形（入力、サーバーの応答、期待する SDK の振る舞い）でケースを置く。Go の実行器は `test/sdkcontract/` に置く。2 つ目以降の言語の SDK は、同じケースを自分の言語の実行器で流す。

### 定義ファイル

[定義ファイルを正本にする一覧](../roadmap.ja.md#定義ファイルを正本にする一覧)は、言語に依存しない定義ファイルに書き、そこから各言語のコードと設計書の表を生成する。定義ファイルの形には、API と同じ Protobuf を使う。スキーマを `.proto` のメッセージで書き、データを Protobuf のテキスト形式（`.txtpb`）で書く。`osmia.v1` だけは、`.proto` ファイルそのものを定義とする。

```text
proto/osmia/defs/v1/<一覧>.proto  # スキーマ（項目の型）
defs/<一覧>.txtpb                 # データ（項目の並び）
        │
        └─ tools/defgen（読み込み → 検証 → 生成）
              ├──▶ サーバーの Go のコード（internal/…/zz_generated.go）
              ├──▶ 公式 SDK のコード（api/go/…/zz_generated.go。他の言語の SDK も同じ）
              └──▶ 設計書の生成した範囲（.ja.md と .md）
```

* **Protobuf を選ぶ理由：** 新しい形式も依存も増えない。読み込みには、API のためにすでに依存している `google.golang.org/protobuf/encoding/prototext` を使う。列挙、真偽値、整数は、スキーマの型どおりにしか読めず、知らないフィールドはエラーになる。そのため、別のスキーマ言語も、その検証ライブラリも要らない。スキーマには、API と同じく `buf lint` が効く。API と定義を、1 つの仕組みで扱える（[やり方はひとつだけ](../principles.ja.md#やり方はひとつだけ)）。
  * YAML は選ばない。暗黙の型変換があり、スキーマを別に持つ必要があるためである。TOML と JSON も、スキーマを別に持つ必要がある。CUE は、広く使われておらず、覚えることと依存が増える。
* **定義ファイル：** 一覧ごとに、スキーマの `.proto` と、データの `.txtpb` を 1 つずつ置く。データは、項目を表の行の順に並べる。`.txtpb` の先頭には、`# proto-file:` と `# proto-message:` のコメントで、スキーマを示す。エディタは、これを見て補完と検査を行う。
  * 定義のスキーマは、公開 API ではない。そのため、`osmia.v1` とは別のパッケージ（`osmia.defs.v1`）に置き、Go のコードは `internal/gen` に生成する。
* **生成：** `tools/defgen` が、すべての出力を生成する。検証を 1 か所にまとめるため、生成の道具は 1 つだけにする。
  * 生成する前に、型で表せない規則を確かめる。名前が一意であること、一覧どうしの参照（`reason` が使う `metadata` の項目など）が解決すること、一覧の全体に当てはまる規則（指標の名前の付け方、1 つの `reason` を常に同じ gRPC コードで返すこと、など）である。従わない場合は、何も生成しない。
  * 一覧のメッセージは、退役した名前のフィールド（`repeated string retired`）を持つ。退役した名前とは、一覧から消した項目が持っていた名前である。終了コードの一覧では、名前の代わりに、10 進数の終了コードを書く。一覧から項目を消すときは、その名前を、このフィールドに移す。`tools/defgen` は、退役した名前を持つ項目を拒む。
    * 理由：消した名前を別の意味で使い直すと、古いクライアント、アラート、ダッシュボードが、新しい項目を古い意味で読む。道具から見ると、使い直した名前は新しい名前なので、他の検査は通る。名前を持つ定義ファイルに退役した名前も置き、生成のときに拒めば、この誤りは通らない（[誤用できない構造にする](../principles.ja.md#誤用できない構造にする)）。
  * 生成したコードは、リポジトリに入れる。`go build` だけでビルドできるようにするためである。CI は、生成し直した結果に差分がないことを確かめる。
  * 設計書では、生成した範囲の始まりと終わりを、HTML のコメントの印で示す。表の見出しの行は、設計書の言語で人が書き、`tools/defgen` は見出しの下の行だけを書き直す。日本語版と英語版の行は、同じ内容になる。
* **公式 SDK：** 公式 SDK が使う一覧（`reason`、gRPC コードとの対応、やり直しの分類、`metadata` の項目）は、SDK 用のコードにも生成する。Go の SDK には `api/go` に生成する。他の言語の SDK を作るときは、`tools/defgen` に、その言語の出力を足す。どの SDK も、やり直しの判断を、生成したコードだけで行い、手で分岐を書かない。
* **定義にない項目を出せない構造：** 生成した Go のコードは、項目を、外のパッケージから値を作れない型で持つ。外のパッケージが作れるのはゼロ値だけであり、ゼロ値はどの関数も受け付けない。
  * `event` は、項目ごとに生成した関数でだけログに書ける。関数の引数は、その `event` のフィールドだけである。
  * 指標は、生成したコードだけが、独自 `Registry` に登録できる。
  * RPC、CLI のコマンド、システムビューのように実装を結び付ける項目は、生成したインターフェースを実装して結び付ける。実装していない項目は、`UNIMPLEMENTED` を返す、生成した `Unimplemented` の型を埋め込んで満たす（gRPC の Go のコードと同じ形である）。網羅の検査は、`Unimplemented` から来たメソッドを、実装にない項目として数える。
* **文：** 定義ファイルの文は英語で書く（[AGENTS.md](../../AGENTS.md)）。同じ文を、プログラムの出力にもそのまま使う。指標の文は `/metrics` の `# HELP` に、フラグと CLI のコマンドの文は `--help` に出る。
* **仕様へのリンク：** 定義ファイルの文は、仕様の節を参照しない（[AGENTS.md](../../AGENTS.md)）。表の中にあるリンクは、定義ファイルに移すとき、生成した範囲の外の本文へ移す。
* **承認：** `defs/` と `proto/` を変えることは、設計書を変えることである。`.github/CODEOWNERS` で、この 2 つのディレクトリの変更に、メンテナーのレビューを必須にする。レビューでは、生成し直した表の差分を見る。
* **Protobuf の互換性：** `buf breaking` で、直前のリリースの定義と比べ、`osmia.v1` に追加だけを行っていることを確かめる（[互換性](operations.ja.md#互換性)）。
  * 内部の符号化（`proto/internal`）は、ディスクに残るデータである。古いバイナリと新しいバイナリが、同じデータを読む（[アップグレード](operations.ja.md#アップグレード)）。CI は、変更のたびに、`buf breaking` の WIRE の規則で、変更の前の定義と比べる。フィールドの番号を使い直す変更と、フィールドの型を変える変更は、失敗する。
  * 変更の前からあるメッセージに足すフィールドには、コメントに `Skip:` で始まる行を書く。この行は、古いバイナリがそのフィールドを読み飛ばしても何も失わない理由を述べる。フィールドを足す人が、状態を変えないかという問いに答え、レビューする人が差分でその答えを読むためである。CI は、`tools/protonote` で、この行があることを確かめる。

### ディレクトリ構成

```text
osmiadb/
├── go.mod                          # サーバー・CLI・検査基盤のモジュール
├── go.work                         # 開発用。本体・api/go・sdk/go の 3 モジュールを束ねる
├── buf.yaml / buf.gen.yaml         # Protobuf 定義の管理とコード生成（公開 API は api/go、内部用は internal/gen）
├── .golangci.yml                   # 静的解析ルール（depguard / forbidigo / errcheck / exhaustive）
├── .github/CODEOWNERS              # defs/ と proto/ の変更にメンテナーのレビューを必須にする
├── Makefile                        # ビルド・検査・完了判定コマンドの窓口
├── docs/                           # 設計書（仕様の正本。生成した範囲の正本は defs/ と proto/）
├── defs/                           # 定義ファイルのデータ（一覧ごとの .txtpb）
├── proto/
│   ├── osmia/v1/                   # 公開 API 定義
│   ├── osmia/defs/v1/              # 定義ファイルのスキーマ
│   └── internal/v1/                # 内部永続化用（WAL / Catalog / Snapshot / Raft RPC）
├── api/go/                         # 公開 osmia.v1 と、SDK が使う一覧の生成コード（独立 go.mod）
├── cmd/osmia/                      # 単一バイナリ entrypoint（サーバー / CLI）
├── internal/
│   ├── gen/                        # buf 生成コード（internalv1 / defsv1）
│   ├── vfs/                        # VFS 抽象（OS / Mem / Fault / Recording）＋ Statfs / Flock / Fadvise
│   ├── clock/                      # Clock 抽象（単調 LeaderClock / VirtualClock / 注入時計）
│   ├── testctl/                    # //go:build osmiatest の制御ソケット・場面カウンタ・欠陥スイッチ
│   ├── dberr/                      # AIP-193 reason・metadata・上限・秘密非混入ガード
│   ├── logging/                    # slog JSON ラッパー（event 定数制約・監査ログ）
│   ├── metrics/                    # 独自 Prometheus Registry
│   ├── tzdata/                     # //go:embed する zoneinfo.zip・version.txt・共通ローカル時刻解決
│   ├── types/                      # 型・apd DECIMAL・jsontext JSON・厳密 UUID+v7・順序保存エンコード
│   ├── cron/                       # ビットマスク cron パーサ・DST 対応スケジュール計算
│   ├── sql/                        # lexer / ast / parser / plan / eval
│   ├── loglayer/                   # Log Layer インターフェース ＋ wal / mem / raft
│   ├── storage/                    # kv（Pebble v2・値の分離）/ stream / checkpoint（checkpoint.meta）
│   ├── statemachine/               # 決定論的ステートマシン（os / net / rand / 時刻の取得を禁止）
│   ├── engine/                     # tx / commithistory / scheduler / jobs / auth
│   ├── backup/                     # BackupStore（S3/R2 + file://）・WAL アーカイブ・PITR 復元
│   ├── server/                     # 単一ポート HTTP/gRPC/Connect 多重化・TestService
│   ├── cli/                        # サブコマンド群
│   └── config/                     # 設定の読み込みと検証（TOML は DisallowUnknownFields）
├── sdk/go/                         # 公式 Go SDK（独立 go.mod、package osmiadb、driver/）
├── spec/                           # 検証の基準データ（ledger.toml / compat/ / sdk-contract/）
├── tools/                          # 生成と検査のコマンド（defgen / doccheck / specaudit / compatcheck / archcheck / detcheck）
└── test/                           # conformance / harness / scale / sdkcontract / testdata
```

* 公開 `osmia.v1` の生成コードは、`api/go` の 1 か所だけに置く。サーバーと `sdk/go` は、どちらも `api/go` に依存する。同じ proto の型を 2 か所に生成すると、両方を読み込むプロセス（検証ハーネスなど）で、型の登録が衝突して起動に失敗するためである。
* `sdk/go` は独立した `go.mod` とし、利用者のアプリへサーバー側の依存を引き込まない。開発中は `go.work` で 3 つのモジュールを束ね、`replace` は使わない。リリースでは、`api/go` を先にタグ付けし、本体と `sdk/go` はそのタグを参照する。
* `internal/` の依存方向は、次の表のとおりとする。`tools/archcheck` は、`go list -deps` の結果をこの表と照合し、表に合わない依存があると失敗する。照合するのは、テストのファイルを除くコードである。通常のビルドと `osmiatest` のビルドの両方を照合する。
  * パッケージは、自分より番号の大きい層のパッケージだけを使う。同じ層のパッケージどうしは、互いに使わない。
  * 表のパッケージの下にあるパッケージ（例：`loglayer/wal`）は、そのパッケージと同じ層に属する。同じパッケージの下にあるパッケージどうしは、互いに使える。
  * 層が「テスト」のパッケージは、テストのファイルからだけ使う。
  * 表にないパッケージが `internal/` にあると、`tools/archcheck` は失敗する。
  * `statemachine` は、`sql`、`engine`、`loglayer` より下の層に置く。SQL を再実行せず、確定した書き込みの結果を適用するだけだからである。
  * `gen` は、`testport` より下の層に置く。`testport` は、口が受け付ける名前の一覧を、生成したコードから読む（[テスト専用のビルド](../roadmap.ja.md#テスト専用のビルド)）。生成したコードは、`internal/` の他のパッケージを使わない。
  * 番号が 8 以上の層のパッケージは、どの層からも使える。

| 層 | パッケージ |
| --- | --- |
| 1 | `server`、`cli` |
| 2 | `engine`、`backup`、`config`、`halt` |
| 3 | `sql`、`cron` |
| 4 | `loglayer` |
| 5 | `statemachine` |
| 6 | `storage` |
| 7 | `types` |
| 8 | `dberr`、`logging`、`metrics` |
| 9 | `clock` |
| 10 | `vfs`、`diskerr`、`tzdata`、`version`、`testport`、`memlimit` |
| 11 | `gen` |
| テスト | `testworkers`、`leakcheck` |
