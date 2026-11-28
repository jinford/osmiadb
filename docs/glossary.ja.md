# 用語集

仕様で使う用語と、その英語の名前の一覧である。英語の名前は、コード、SQL、API、英語の文書で使う。同じものには、常に同じ名前を使う。

用語の意味は、リンク先の仕様で定義する。ここでの説明は、その要約である。

## データとトランザクション

| 日本語 | 英語 | 意味 |
| --- | --- | --- |
| 主DB | primary database | アプリの業務データを持つ、正本となるデータベース（[概要](overview.ja.md#プロダクトの立ち位置)） |
| テーブル | table | 業務の現在の状態を持つ、可変のオブジェクト（[データモデル](design/data-model.ja.md#table-と-stream)） |
| Stream | stream | 不変のイベントのログ（[データモデル](design/data-model.ja.md#table-と-stream)） |
| 名前空間 | namespace | 名前をまとめる単位。SQL のキーワードは `SCHEMA`（[インスタンスと名前空間](design/data-model.ja.md#インスタンスと名前空間)） |
| 一括トランザクション | batch transaction | すべての文を1回の RPC で送るトランザクション（[トランザクション](design/transactions.ja.md)） |
| 対話型トランザクション | interactive transaction | 文を一つずつ送り、途中の結果を見て次の文を決めるトランザクション（[トランザクション](design/transactions.ja.md)） |
| 競合 | conflict | 読んだ範囲に、他のトランザクションが先にコミットしていたこと（[競合の条件](design/transactions.ja.md#競合の条件)） |
| アボート | abort | トランザクションを取り消して終えること（[アボートの種類](design/transactions.ja.md#アボートの種類)） |
| 冪等キー | idempotency key | クライアントのやり直しで二重に実行しないためのキー（[冪等キー](design/transactions.ja.md#冪等キーidempotency_key)） |
| 自動採番 | auto-increment | `AUTO_INCREMENT` の列に、1 から増える値を付けること（[自動採番](design/sql.ja.md#自動採番)） |
| 生成列 | generated column | 同じ行の他の列から計算した値を持つ列（[生成列](design/sql.ja.md#生成列)） |
| ジョブ | job | バックグラウンドで動く、時間のかかる処理（[ジョブ](design/schema-changes.ja.md#ジョブ)） |
| システムビュー | system view | DB の状態を見せる仮想テーブル（`sys_*`）（[監視](design/operations.ja.md#監視システムビュー)） |

## テナント

| 日本語 | 英語 | 意味 |
| --- | --- | --- |
| テナント | tenant | アプリのデータを分ける一番上の単位。同じテナント ID を持つデータとイベントのまとまり（[テナント](design/tenants.ja.md)） |
| テナントキー | tenant key | テーブルの行をテナントに分けるための列。宣言は `TENANT BY`（[宣言](design/tenants.ja.md#宣言)） |
| テナント ID | tenant ID | 一つのテナントを表す文字列（[テナント ID](design/tenants.ja.md#テナント-id)） |
| 共有データ | shared data | テナント ID を持たないデータとイベントのまとまり（[共有データ](design/tenants.ja.md#共有データ)） |
| テナントをまたぐ | cross-tenant | テナント ID を指定せずに、複数のテナントを読み書きすること。権限は `CROSS TENANT`（[権限](design/security.ja.md#権限)） |

## イベントと配信

| 日本語 | 英語 | 意味 |
| --- | --- | --- |
| イベント | event | Stream に出す、一件の出来事（[`EMIT`](design/streams.ja.md#emit)） |
| イベントを出す | emit | トランザクションの中で、イベントを Stream に加えること（[`EMIT`](design/streams.ja.md#emit)） |
| Consumer | consumer | Stream のイベントを受け取る購読者（[`CREATE CONSUMER`](design/streams.ja.md#create-consumer)） |
| 配信 | delivery | Consumer にイベントを渡すこと（[`CREATE CONSUMER`](design/streams.ja.md#create-consumer)） |
| 処理中 | in flight | 配信して、まだ決着していない状態。`NAK` されて再配信を待つイベントも含む（[`CREATE CONSUMER`](design/streams.ja.md#create-consumer)） |
| 決着 | settlement | 受け取ったイベントを `ACK`、`NAK`、`TERM` のどれかで終えること（[`ACK` / `NAK` / `TERM`](design/streams.ja.md#ack--nak--term)） |
| receipt | receipt | 配信のたびに発行する、決着のための証票（[`ACK` / `NAK` / `TERM`](design/streams.ja.md#ack--nak--term)） |
| 世代番号 | epoch | Seek のたびに増え、古い receipt を無効にする番号（[`SEEK`](design/streams.ja.md#seek)） |
| 見えるようになる | become visible | イベントを Consumer に配信できる状態になること（[時刻指定のイベント](design/streams.ja.md#時刻指定のイベント)） |
| 順序キー | ordering key | テナントの中で、一件ずつ順番に処理するイベントをまとめる値（[順序キー](design/streams.ja.md#順序キー)） |
| 時刻指定のイベント | scheduled event | 指定した時刻に見えるようになるイベント（[時刻指定のイベント](design/streams.ja.md#時刻指定のイベント)） |
| イベントの名前 | event name | `NAMED` で付ける名前。まだ見えていないイベントを取り消すのに使う（[時刻指定のイベント](design/streams.ja.md#時刻指定のイベント)） |
| 保持方式 | retention | Stream がイベントをいつまで持つか。`LIMITS` か `WORKQUEUE`（[`CREATE STREAM`](design/streams.ja.md#create-stream)） |
| DLQ | dead letter queue (DLQ) | 配信に失敗し続けたイベントを移す、Consumer ごとの置き場所（[DLQ](design/streams.ja.md#dlq)） |
| 再投入 | redrive | DLQ のイベントを Consumer に戻すこと（[再投入](design/streams.ja.md#再投入)） |
| 巻き戻し | seek | Consumer の受け取る位置を変えること（[`SEEK`](design/streams.ja.md#seek)） |
| 公平な配信 | fair delivery | テナントの間で、順番にイベントを配ること（[ルーティング・公平スケジューラ・領域回収](design/architecture.ja.md#ルーティング公平スケジューラ領域回収gc)） |

## 内部の仕組み

| 日本語 | 英語 | 意味 |
| --- | --- | --- |
| リーダー | leader | トランザクションを実行し、コミットの順番を決めるノード（[レイヤ分離](design/architecture.ja.md#レイヤ分離と決定論的ステートマシン境界)） |
| 確定エントリ | leader entry | 時刻や採番のような、実行するたびに変わりうる要素を、リーダーが確定値にしてログに記録したエントリ（[レイヤ分離](design/architecture.ja.md#レイヤ分離と決定論的ステートマシン境界)） |
| 不変条件 | invariant | どのような障害の下でも破ってはならない性質（[不変条件](design/architecture.ja.md#不変条件)） |

## リリースと互換性

| 日本語 | 英語 | 意味 |
| --- | --- | --- |
| 安定版 | stable release | 互換性の約束を適用し始めるリリース（[互換性](design/operations.ja.md#互換性)） |
| 互換モード | compatibility mode | 新しいバイナリが、古いフォーマットで書き続ける期間（[アップグレード](design/operations.ja.md#アップグレード)） |
| 機能のレベル | feature level | インスタンスで使える機能の段階。finalize すると上がる（[アップグレード](design/operations.ja.md#アップグレード)） |
