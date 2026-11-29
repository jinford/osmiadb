# 運用

基本方針は「観測はSQLシステムビュー、厳密操作はSQLの専用文、対人オペレーションはCLIの安全ラッパー」とする。

## 起動と設定

| 用途 | 名前 |
| --- | --- |
| コマンド | `osmia` |
| データディレクトリの既定値 | `./osmia-data` |
| 環境変数の接頭辞 | `OSMIA_`（例：`--data-dir` は `OSMIA_DATA_DIR`） |
| gRPC のパッケージ | `osmia.v1` |
| 公式 SDK とリポジトリの名前 | `osmiadb` |

* 引数なしで実行すると、サーバーとして起動する。CLI の操作は、`osmia sql` や `osmia restore` のようにサブコマンドで行う。
* サーバーと CLI は、1つのバイナリ `osmia` にまとめる。`osmia restore`、`osmia finalize`、`osmia status`、`osmia upgrade-check`、`osmia create-admin-token`、`osmia cluster force-single` はデータディレクトリを直接操作するためストレージエンジンを必要とし、分けるとどちらのバイナリに何があるかを利用者が覚える必要が出るためである。
* CLI のうちリモートを操作するコマンド（`osmia sql`、`osmia jobs`、`osmia cluster` など）は、公開している gRPC の API だけを使い、内部専用の口を作らない。これにより、将来 CLI だけの軽いビルドが必要になっても、ビルドの設定だけで切り出せる。
* データディレクトリの既定値は、カレントディレクトリの `./osmia-data` とする。OS の一時ディレクトリは使わない。
* 1つのポートで、gRPC、HTTP/JSON（Connect）、`/metrics`、ヘルスチェック（`/healthz`、`/readyz`）をすべて受ける。高可用性構成では、`/readyz` はリーダーだけが `200` を返し、フォロワーは `503` を返す。これにより、通常のロードバランサ配下でもリーダーへ直接振り分けられる。
* 設定は、コマンドラインのフラグ、環境変数、設定ファイルで渡せる。優先順位は、フラグ、環境変数、設定ファイルの順とする。
* 設定ファイルは、`--config <パス>` で指定したときだけ読み込む。形式は TOML とし、フラグと同じ項目を同じ名前で書く。知らない項目はエラーとする。YAML は、暗黙の型変換（`no` が `false` になるなど）を起こすので使わない。
* Stream や Consumer などの設定は、すべて DDL で行う。サーバーの設定項目は、次のものに限る。

| フラグ | 内容 |
| --- | --- |
| `--config` | 設定ファイル |
| `--data-dir` | データディレクトリ |
| `--listen` | クライアントからの接続を待ち受けるアドレス |
| `--tls-cert`、`--tls-key` | TLS の証明書と鍵 |
| `--insecure` | TLS なしで、`localhost` 以外で待ち受ける（HA 構成のノード間通信も平文にする） |
| `--log-level` | ログの最小レベル（`debug`、`info`、`warn`、`error`。既定値は `info`） |
| `--backup-url` | バックアップの送り先 |
| `--backup-retention` | バックアップを残す期間 |
| `--node-id` | 高可用性構成でノードを識別する一意な ID |
| `--raft-listen` | 高可用性構成でノード間通信を待ち受けるアドレス |
| `--raft-advertise` | 高可用性構成で他ノードへ通知するアドレス（省略時は `--raft-listen` と同じ） |
| `--raft-peers` | 初回クラスタ形成時のメンバー一覧（`<node-id>=<アドレス>` のカンマ区切り） |
| `--raft-ca` | 高可用性構成のノード間 mTLS で検証する CA 証明書 |
| `--in-memory` | メモリだけで動かす |

* `SIGTERM` を受けたら、新しいリクエストを断り、実行中のトランザクションを最大25秒待ち（Kubernetes が既定で30秒後に `SIGKILL` を送るため、5秒の余裕を残す）、`Consume` ストリームを閉じてワーカーにつなぎ直させ、WAL を書き切ってから終わる。高可用性構成のリーダーは、可能ならフォロワーへリーダー権限を移譲してから終了する。

## ログ

* サーバーのログは、すべて標準エラー出力（`stderr`）へ構造化 JSON（JSON Lines、1行1 JSON）で出力する。ログ形式の切り替え設定や、DB 内部でのファイルローテーションは持たない。
* 各行には、時刻（RFC 3339）、レベル、メッセージ、構造化フィールドを含める。
* 監査イベント（[監査](security.ja.md#監査)）は、同じストリームに `category: "audit"` と認証情報名・操作内容を付けて出力する。

## 監視（システムビュー）

システムビューを仮想テーブルとして公開し、標準クエリおよび Prometheus エクスポーター（`/metrics`）から直接参照可能にする。全体集計とテナント別のビューを分けることで、`SUM()` による二重計上を防ぎ、認証情報ごとの閲覧範囲（[システムビューに見える範囲](security.ja.md#システムビューに見える範囲)）を明確にする。

### サーバー・クラスタ

**`sys_server`**（常に1行）

| 列 | 型 | 内容 |
| --- | --- | --- |
| `version` | `STRING` | サーバーのバージョン（例：`'26.2'`） |
| `format_version` | `UINT64` | 現在書き込んでいるディスクフォーマットの版 |
| `feature_level` | `UINT64` | finalize 済みの機能レベル |
| `finalized` | `BOOL` | 現在のバイナリのフォーマットへ切り替え済みか |
| `min_downgrade_version` | `STRING` | 戻せる最も古いリリース番号 |
| `disk_free_bytes` | `UINT64` | データディレクトリの空き容量（バイト） |
| `disk_write_stop_bytes` | `UINT64` | 書き込みを断る閾値（バイト） |
| `backup_pending_wal_bytes` | `UINT64` | バックアップ未送信の WAL の量（バイト） |
| `backup_lag` | `Nullable(INTERVAL)` | 最後にバックアップ送信が完了してからの遅れ。バックアップ未設定なら `NULL` |

**`sys_cluster`**（クラスタの各ノードにつき1行。単一ノードでは自ノードの1行）

| 列 | 型 | 内容 |
| --- | --- | --- |
| `node_id` | `STRING` | ノード ID |
| `raft_address` | `STRING` | ノード間通信のアドレス |
| `client_address` | `STRING` | クライアント向けアドレス |
| `role` | `STRING` | `'LEADER'` または `'FOLLOWER'` |
| `healthy` | `BOOL` | 直近の応答があるか |
| `last_contact_at` | `Nullable(TIMESTAMP)` | リーダーから最後に応答を確認した時刻 |
| `log_lag_entries` | `UINT64` | リーダーのログからの遅れ（エントリ数） |

### テーブル・Stream・Consumer

**`sys_tables`**（テーブルごとに1行）

| 列 | 型 | 内容 |
| --- | --- | --- |
| `schema_name` | `STRING` | 名前空間 |
| `table_name` | `STRING` | テーブル名 |
| `tenant_column` | `Nullable(STRING)` | `TENANT BY` で宣言した列名。共有テーブルなら `NULL` |
| `row_count` | `UINT64` | 行数（概算） |
| `size_bytes` | `UINT64` | テーブルと索引の合計容量（バイト） |

**`sys_table_tenants`**（`TENANT BY` テーブル × テナントごとに1行）

| 列 | 型 | 内容 |
| --- | --- | --- |
| `schema_name` | `STRING` | 名前空間 |
| `table_name` | `STRING` | テーブル名 |
| `tenant` | `STRING` | テナント ID |
| `row_count` | `UINT64` | 行数（概算） |
| `size_bytes` | `UINT64` | 容量（バイト） |

**`sys_streams`**（Stream ごとに1行）

| 列 | 型 | 内容 |
| --- | --- | --- |
| `schema_name` | `STRING` | 名前空間 |
| `stream_name` | `STRING` | Stream 名 |
| `retention` | `STRING` | `'LIMITS'` または `'WORKQUEUE'` |
| `event_count` | `UINT64` | 保持しているイベント数 |
| `size_bytes` | `UINT64` | 保持している容量（バイト） |
| `utilization_pct` | `Nullable(FLOAT64)` | `max_size` に対する使用率（0〜100）。上限なしなら `NULL` |
| `unmatched_count` | `UINT64` | `WORKQUEUE` でどの Consumer のフィルタにも一致していないイベント件数 |
| `oldest_unmatched_age` | `Nullable(INTERVAL)` | 上記のうち最も古いイベントの経過時間。なければ `NULL` |

**`sys_stream_tenants`**（Stream × テナントごとに1行。共有データは `tenant IS NULL`）

| 列 | 型 | 内容 |
| --- | --- | --- |
| `schema_name` | `STRING` | 名前空間 |
| `stream_name` | `STRING` | Stream 名 |
| `tenant` | `Nullable(STRING)` | テナント ID。共有データなら `NULL` |
| `event_count` | `UINT64` | 保持しているイベント数 |
| `size_bytes` | `UINT64` | 保持している容量（バイト） |
| `utilization_pct` | `Nullable(FLOAT64)` | `max_size_per_tenant` に対する使用率。共有データまたは上限なしなら `NULL` |
| `unmatched_count` | `UINT64` | `WORKQUEUE` で未一致のイベント件数 |
| `oldest_unmatched_age` | `Nullable(INTERVAL)` | 上記のうち最も古いイベントの経過時間 |

**`sys_consumers`**（Consumer ごとに1行）

| 列 | 型 | 内容 |
| --- | --- | --- |
| `schema_name` | `STRING` | 名前空間 |
| `consumer_name` | `STRING` | Consumer 名 |
| `stream_schema` | `STRING` | 購読する Stream の名前空間 |
| `stream_name` | `STRING` | 購読する Stream 名 |
| `lag_count` | `UINT64` | 未処理イベントの件数 |
| `inflight_count` | `UINT64` | 処理中（`NAK` 待ちを含む）のイベント件数 |
| `oldest_pending_age` | `Nullable(INTERVAL)` | 最古の未処理イベントの滞留時間。未処理がなければ `NULL` |
| `blocked_ordering_keys` | `UINT64` | 前のイベントの決着を待って止まっている順序キーの数 |
| `dropped_unconsumed_count` | `UINT64` | `max_age` や `DROP_OLDEST` により未消費のまま削除された累計件数 |
| `dead_letter_count` | `UINT64` | 現在の DLQ のイベント件数 |
| `dead_letter_size_bytes` | `UINT64` | 現在の DLQ の容量（バイト） |
| `dead_letter_dropped_count` | `UINT64` | `dead_letter_max_age` や `dead_letter_max_size` により DLQ から自動削除された累計件数 |

**`sys_consumer_tenants`**（Consumer × テナントごとに1行。共有データは `tenant IS NULL`）

| 列 | 型 | 内容 |
| --- | --- | --- |
| `schema_name` | `STRING` | 名前空間 |
| `consumer_name` | `STRING` | Consumer 名 |
| `tenant` | `Nullable(STRING)` | テナント ID。共有データなら `NULL` |
| `lag_count` | `UINT64` | 未処理イベントの件数 |
| `inflight_count` | `UINT64` | 処理中（`NAK` 待ちを含む）のイベント件数 |
| `oldest_pending_age` | `Nullable(INTERVAL)` | 最古の未処理イベントの滞留時間 |
| `blocked_ordering_keys` | `UINT64` | 決着待ちで止まっている順序キーの数 |
| `dead_letter_count` | `UINT64` | 現在の DLQ のイベント件数 |
| `dead_letter_size_bytes` | `UINT64` | 現在の DLQ の容量（バイト） |

**`sys_inflight`**（現在処理中または `NAK` 再配信待ちのイベントごとに1行）

| 列 | 型 | 内容 |
| --- | --- | --- |
| `schema_name` | `STRING` | Consumer の名前空間 |
| `consumer_name` | `STRING` | Consumer 名 |
| `event_id` | `UUID` | イベント ID |
| `seq` | `UINT64` | Stream 内の `seq` |
| `tenant` | `Nullable(STRING)` | テナント ID。共有データなら `NULL` |
| `ordering_key` | `Nullable(STRING)` | 順序キー |
| `deliver_count` | `UINT64` | これまでの配信回数 |
| `delivered_at` | `TIMESTAMP` | 直近に配信した時刻 |
| `ack_deadline_at` | `TIMESTAMP` | 処理期限（`NAK` 待ち中は再配信予定時刻） |
| `state` | `STRING` | `'INFLIGHT'` または `'NAK_WAITING'` |

### ジョブ・実行中クエリ・トークン

**`sys_jobs`**（バックグラウンド DDL ジョブごとに1行。[ジョブ](schema-changes.ja.md#ジョブ)）

| 列 | 型 | 内容 |
| --- | --- | --- |
| `id` | `UUID` | ジョブ ID |
| `statement` | `STRING` | 実行した DDL 文 |
| `state` | `STRING` | `'RUNNING'`、`'PAUSED'`、`'SUCCEEDED'`、`'FAILED'`、`'CANCELLED'` |
| `processed_rows` | `UINT64` | 処理済みの行数 |
| `started_at` | `TIMESTAMP` | 開始日時 |
| `finished_at` | `Nullable(TIMESTAMP)` | 終了日時 |
| `error` | `Nullable(STRING)` | 失敗時のエラー内容 |
| `role_name` | `STRING` | 登録したロール |

**`sys_queries`**（現在実行中の `Query`・一括トランザクション・対話型トランザクションごとに1行）

| 列 | 型 | 内容 |
| --- | --- | --- |
| `id` | `UUID` | 実行 ID |
| `kind` | `STRING` | `'QUERY'`、`'BATCH_TX'`、`'INTERACTIVE_TX'` |
| `tenant` | `Nullable(STRING)` | トランザクションまたはクエリのテナント ID |
| `role_name` | `STRING` | 実行しているロール |
| `token_name` | `Nullable(STRING)` | DB 発行トークン名。JWT や認証なしなら `NULL` |
| `started_at` | `TIMESTAMP` | 開始日時 |
| `sql` | `STRING` | 実行中の SQL 文（一括の場合は先頭の文） |

```sql
SELECT * FROM sys_queries;
CANCEL QUERY ?;
```

* `CANCEL QUERY <id>` で、実行中の `Query` またはトランザクションを強制終了できる。終了されたクライアントには `CANCELLED`（`QUERY_CANCELLED`）を返し、トランザクションはアボートする。
* 自分が開始したものだけが見えて強制終了できる。`admin` はすべてを見て強制終了でき、`monitor` はすべてを閲覧できる。

**`sys_tokens`**（DB が発行したトークンごとに1行。[DB が発行するトークン](security.ja.md#db-が発行するトークン)）

| 列 | 型 | 内容 |
| --- | --- | --- |
| `name` | `STRING` | トークン名 |
| `role_name` | `STRING` | 結び付けられたロール |
| `created_at` | `TIMESTAMP` | 作成日時 |
| `expires_at` | `Nullable(TIMESTAMP)` | 有効期限 |
| `last_used_at` | `Nullable(TIMESTAMP)` | 最後に使われた日時 |

## ディスクの空きと書き込みの失敗

* 空き容量が「ストレージエンジンが最悪の場合に一時的に使う量（コンパクションの作業領域など）に、トランザクションの上限（64 MiB）を足した量」を下回ったら、書き込みを `RESOURCE_EXHAUSTED`（`DISK_FULL`）で断る。具体的な値は、実装するストレージエンジンで決まる。本当に満杯になってからでは、コンパクションや WAL の書き込みが途中で失敗し、復旧が難しくなるためである。
* その状態でも、容量を空ける操作（`DELETE`、`TRUNCATE`、`DROP`、`PURGE TENANT`）と、`ACK` / `NAK` / `TERM` は受け付ける。読み取りも止めない。
* 空き容量が戻ったら、自動で書き込みを再開する。
* 空き容量を監視の指標に出す。今の増え方が続くと72時間以内に書き込みを断る閾値に達する見込みになったら、ログに警告を出す。週末（約64時間）をまたいでも、次の営業日に対応すれば間に合うようにするためである。
* `fsync` が失敗した場合は、再試行せずにプロセスを止める。`fsync` が一度失敗すると、書けなかったデータがページキャッシュから捨てられることがあり、再試行が成功してもデータは保存されていない場合がある（PostgreSQL の fsyncgate の教訓）。起動し直して WAL から復旧する。

## バックアップと復元

* 送り先は `--backup-url` の1つだけで決める（例：`s3://bucket/prefix`）。R2 などの S3 互換のサービスや、ローカルの `file:///path` も使える。
* 認証情報は、AWS SDK の標準の探し方（環境変数、インスタンスのロールなど）に従う。
* WAL を1秒ごとに送る。単一ノードでディスクが物理破損した場合、失うデータは最大で約1秒分になる（[原子性・分離性・永続性](../guarantees.ja.md#原子性分離性永続性)）。高可用性構成では、リーダーだけが WAL とベースのスナップショットを送信する。
* ベースのスナップショットは、前回のスナップショット以降の WAL が DB の大きさを超えたら送る。復元にかかる時間（スナップショットの読み込みと WAL の再生の合計）を、DB の大きさに比例する範囲に収めるためである。
* コミットは、送信を待たない。送れていない WAL はローカルに残して後で送り、遅れを監視の指標に出す。溜まってディスクの空きが減れば、[ディスクの空きと書き込みの失敗](#ディスクの空きと書き込みの失敗)の振る舞いになる。
* 既定で14日分を残す（`--backup-retention`）。この期間の中の任意の時点に戻せる。誤った削除のような論理的な事故に、長期休暇をまたいで気づいた場合でも戻せるようにするためである。
* 復元は `osmia restore --from <URL> [--to-time <時刻>] --data-dir <新しいディレクトリ>` で行う。時刻を省略すると、最新の状態に戻す。新しいディレクトリに復元するので、今のデータは壊さない。

## バージョンとアップグレード

### バージョンの付け方

* バージョンは `YY.N`（例：`26.1`、`26.2`、`27.1`）とする。年と、その年の何回目のリリースかを表す。
* 修正版の番号は持たない。サポートするのは最新のリリースだけとし、不具合の修正も次の番号のリリースとして出す。
* バージョンの番号に、互換性の意味は持たせない。互換性は、下の約束で保証する。
* gRPC のパッケージ名の `v1` は、製品の番号ではなく API の版である。

### アップグレード

* 手順は、バイナリを差し替えて再起動するだけとする。単一ノードで止まるのは再起動の数秒で、公式 SDK は `UNAVAILABLE` を受けたら自動でやり直す（[エラー](api.ja.md#エラー)）。
* どれだけ古いリリースのデータでも、最新のリリースへ直接アップグレードできることを目指す。データの移行の手順は消さずに残し、起動したときに自動でつなげて実行する。CI で、過去の各リリースのデータから移行できることを確かめる。
* ディスク上のフォーマットを変えないリリースは、古いバイナリに戻すのも自由である。
* フォーマットを変えるリリースは、起動しても、しばらくは古いフォーマットで書き続ける（互換モード / compatibility mode）。この間は古いバイナリに戻せる。`osmia finalize` を実行するか、次にフォーマットを変えるリリースへ上げたときに、新しいフォーマットに切り替わる。
* 新しいフォーマットを前提にした機能は、finalize するまで使えない。使おうとした場合は、finalize が必要であることをエラーで伝える。互換モードの間に新しいフォーマットで書いてしまい、古いバイナリに戻せなくなることを防ぐためである（MongoDB の featureCompatibilityVersion と同じ考え方）。
* 戻せるのは、直前のフォーマットを扱えるリリースまでとする。古いリリースから一気に上げた場合、途中のフォーマットへの切り替えは自動で済ませる。
* フォーマットを変えるリリースそのものを減らすため、WAL、スナップショット、KV の符号化は、後から項目を足しても古いバイナリが読み飛ばせる形にする（Protobuf の未知のフィールドと同じ考え方）。項目の追加程度の変更では、フォーマットの切り替えも finalize も要らない。
* 今のフォーマット、finalize が済んでいるか、どのリリースまで戻せるかを、`sys_server` と `osmia status` で表示する。
* `osmia upgrade-check` で、新しいバイナリで移行できるかを、データを変えずに事前に確かめられる。
* 使える機能のレベルは、インスタンス全体で1つとする。NATS のように Stream や Consumer ごとにバージョンを持つことはしない。すべてのテーブルと Stream が1本の WAL を共有し、オブジェクトをまたいでトランザクションを確定するため、一部のオブジェクトだけを古いバイナリで扱うことはできないからである。
* クライアントは `GetServerInfo` で、サーバーのバージョンと使える機能のレベルを取得できる。公式 SDK は、つないだときにこれを取得し、サーバーが対応していない機能が呼ばれた場合は、送る前に分かりやすいエラーを返す。互換モードの間は古いレベルを返すので、新しい SDK でも、finalize 前のサーバーで新しい機能を使ってしまうことはない。
* 高可用性構成では、同じ仕組みで1台ずつアップグレードでき、止まらない。WAL には書き込みの結果を記録する（[レイヤ分離](architecture.ja.md#レイヤ分離と決定論的ステートマシン境界)）ので、バージョンの違うノードが混在しても状態はずれない。

### 互換性

* 安定版を宣言したリリースから、次の約束を適用する。それより前は変わることがある。ただし、ディスク上のデータの自動移行は、最初のリリースから守る。
* gRPC の API は、`v1` の中では追加だけを行う。古い SDK は、新しいサーバーでもそのまま動く。壊す変更が必要になったら、`v2` のパッケージを新しく作り、`v1` も残す。
* SQL の方言と振る舞いは、原則として壊さない。振る舞いを変えたい場合は、既存のものを残して、新しい構文や関数を追加する。
* やむを得ず互換性を保てない場合（直接アップグレードできず、途中のリリースを経由する必要がある場合を含む）は、リリースノートとアップグレードのガイドに、影響と移行の手順を明記する。

## 高可用性構成（Raft）

高可用性構成では、3台または5台のノードで1つの Raft グループを組む（[レイヤ分離](architecture.ja.md#レイヤ分離と決定論的ステートマシン境界)）。

### 起動と通信

* 各ノードは、`--node-id`、`--raft-listen`、`--raft-peers` を指定して起動する。`--raft-peers` は初回のクラスタ形成時にだけ使い、起動後は Raft ログに永続化されたメンバー構成を正とする。
* ノード間通信（`--raft-listen`）は、クライアント向けの `--listen` とは別ポートに分ける。既定では `--tls-cert`、`--tls-key`、`--raft-ca` による mTLS を必須とし、`--insecure` を明示したときだけ平文を許す。

### クライアントからの接続

* フォロワーにクライアントのリクエストが届いた場合は、処理せず `UNAVAILABLE`（`NOT_LEADER`、`metadata` にリーダーのアドレス）を返す。公式 SDK は、これを受け取ると自動でリーダーへ切り替えてやり直す。
* 通常のロードバランサ配下では、リーダーだけが `200` を返す `/readyz` を使ってリーダーへ振り分けられる。

### メンバー変更とリーダー移譲

```sh
osmia cluster add <node-id> <raft-address>
osmia cluster remove <node-id>
osmia cluster transfer-leader <node-id>
```

* クラスタの状態は `sys_cluster` で確認できる。
* ノードの追加と削除は1台ずつ行い、過半数を割る操作はサーバーが拒否する。

### 過半数喪失時の復旧

* 過半数のノードが同時に失われた場合、クラスタは自動復旧せず書き込みと読み取りを止める（スプリットブレインを防ぐため）。
* 復旧は、バックアップから新しいクラスタへ `osmia restore` で復元することを基本とする。
* 生き残った最新のノードから最後の1秒も含めて取り戻す必要がある場合は、そのノードを停止した状態で `osmia cluster force-single --data-dir <ディレクトリ>` を実行し、確認のうえで単一ノード構成へ切り戻す。その後、新しいフォロワーを追加して冗長性を回復する。

## 開発とテスト

* **超高速エフェメラル起動:** `--in-memory` や一時ディレクトリ指定で、数十ミリ秒で起動・破棄できる。結合テストで実DBをそのまま回せる。
* **`--in-memory` の振る舞い:** 一切永続化しない。`fsync` も行わず、プロセスが終わればデータは消える。起動時に、永続化しないことをログで警告する。`--backup-url` との組み合わせはエラーとする。それ以外の振る舞いは通常と同じにし、テストで本物と同じ挙動を確かめられるようにする。
* **テスト用フック:** 仮想時計を進める制御（時刻指定イベントや `ack_wait` のタイムアウトを、実時間を待たずに検証する）、および `EMIT` 内容を検証できるテストヘルパーを、公式SDKに同梱する。仮想時計を進める操作は、`--in-memory` で起動したインスタンスでのみ許可し、通常起動のサーバーでは拒否する。
