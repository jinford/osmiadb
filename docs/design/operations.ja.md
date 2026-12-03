# 運用

基本方針は「観測は `system` 名前空間のシステムビュー、厳密な操作は SQL の専用文、対人オペレーションは CLI の安全ラッパー」とする。システムビューの詳細は[システムビュー](system-views.ja.md)に、CLI のサブコマンドと共通オプションは[CLI](cli.ja.md)に、クラスタ構成の運用は[高可用性構成](high-availability.ja.md)にある。

## 起動と設定

| 用途 | 名前 |
| --- | --- |
| コマンド | `osmia` |
| データディレクトリの既定値 | `./osmia-data` |
| 待ち受けアドレスの既定値 | `127.0.0.1:7600` |
| 環境変数の接頭辞 | `OSMIA_`（例：`--data-dir` は `OSMIA_DATA_DIR`） |
| gRPC のパッケージ | `osmia.v1` |
| 公式 SDK とリポジトリの名前 | `osmiadb` |

* 引数なしで実行すると、サーバーとして起動する。CLI の操作は、`osmia sql` や `osmia restore` のようにサブコマンドで行う。
* サーバーと CLI は 1 つのバイナリ `osmia` にまとめる。データディレクトリを直接操作するサブコマンド（`restore`、`status`、`upgrade-check`、`create-admin-token`、`cluster force-single`）はストレージエンジンを必要とし、バイナリを分けると利用者が使い分けを覚える負担が増えるためである。
* リモートサーバーを操作するサブコマンド（`sql`、`migrate up`、`migrate status`、`schema inspect`、`jobs`、`dlq`、`cluster`、`finalize`）は、公開している gRPC API だけを使い、内部専用の口を持たない。
* `migrate diff`、`migrate new`、`migrate rebase`、`migrate validate` は、サーバーにも、データディレクトリにも、触れない。同じバイナリの中のエンジンを、メモリだけで動かす（[マイグレーション](migrations.ja.md#全体の形)）。
* データディレクトリの既定値はカレントディレクトリの `./osmia-data` とし、OS の一時ディレクトリは使わない。
* 設定は、コマンドラインのフラグ、環境変数、設定ファイルで渡せる。優先順位はフラグ、環境変数、設定ファイルの順とする。
* 設定ファイルは `--config <パス>` で指定したときだけ読み込む。形式は TOML とし、フラグと同じ項目を同じ名前で書く。知らない項目はエラーとする（暗黙の型変換を起こす形式は使わない）。
* `--config` は、環境変数 `OSMIA_CONFIG` でも渡せる。設定ファイルには、`config` の項目を書けない。書いた場合は、エラーとする。
* 設定ファイルの項目の名前は、フラグの名前から `--` を除いたものである（例：`--data-dir` は `data-dir`）。
* 設定ファイルの値の型は、厳密に合わせる。`bool` の項目は、TOML の真偽値で書く。それ以外の項目は、TOML の文字列で書く。型が合わない値は、エラーとする。
* 空の環境変数は、空の値を設定する。空の値がそのフラグで有効でない場合は、エラーとする。
* `bool` のフラグの環境変数は、`true` か `false` だけを受け付ける。それ以外の値は、エラーとする。
* コマンドラインのフラグは、`--` で始める。`-name` のように `-` 1 つで始まる引数は、フラグではない。フラグでない引数は、エラーとする。
* `bool` 以外のフラグの値は、`--name value` と `--name=value` のどちらの形でも書ける。
* `bool` のフラグは、`--name`、`--name=true`、`--name=false` のどれかで書く。`--name` だけのときは、`true` とする。それ以外の書き方は、エラーとする。
* 同じフラグを 2 回以上渡すと、エラーとする。
* コマンドラインの書き方の誤りでは、起動しない。終了コードは `3` である（[終了コード](errors-and-logs.ja.md#終了コード)）。
* 値は、すべての出所のものを確かめる。優先順位の高い出所が上書きした値も、確かめる。有効でない値が 1 つでもあれば、起動しない（例：`--in-memory` と、`OSMIA_IN_MEMORY=yes`）。
* `--listen` のホストは、IP アドレスで書く。`localhost` のような名前は、エラーとする。
* Stream や Consumer などの設定はすべて DDL で行う。サーバーの設定項目は次のものに限る。

<!-- defgen begin: defs/serverflags.txtpb -->
| フラグ | 種類 | 既定値 | 内容 |
| --- | --- | --- | --- |
| `--config` | path | none | The path of the TOML configuration file |
| `--data-dir` | path | `./osmia-data` | The data directory |
| `--listen` | address | `127.0.0.1:7600` | The address on which the server listens for connections from clients |
| `--tls-cert` | path | none | The TLS certificate |
| `--tls-key` | path | none | The TLS key |
| `--insecure` | bool | `false` | Listen without TLS on an address other than `localhost` (the communication between the nodes of a high availability configuration is also plain text) |
| `--auth` | bool | `false` | Enable authentication also when the server listens on `localhost` |
| `--admin-token` | string | none | The value of the token of the first `admin` |
| `--log-level` | log level | `info` | The minimum level of the logs (`debug`, `info`, `warn`, `error`). The server writes audit events regardless of this setting |
| `--backup-url` | URL | none | The URL of the destination of the backups |
| `--backup-retention` | interval | `14 days` | The period for which the backups are kept |
| `--node-id` | string | none | The unique ID that identifies the node in a high availability configuration |
| `--raft-listen` | address | none | The address on which the node listens for the communication between nodes in a high availability configuration (example: `10.0.0.11:7601`) |
| `--raft-advertise` | address | the same as `--raft-listen` | The address that the node announces to the other nodes in a high availability configuration |
| `--raft-peers` | peers | none | The members for the first formation of the cluster (`<node-id>=<address>`, separated by commas) |
| `--raft-ca` | path | none | The CA certificate that verifies the node-to-node mTLS in a high availability configuration |
| `--in-memory` | bool | `false` | Run only in memory (do not persist the data) |
<!-- defgen end: defs/serverflags.txtpb -->

* 表のフラグに関わる規則は、次の節にもある。`--auth` は[既定の状態](security.ja.md#既定の状態)、`--admin-token` は[最初の管理者](security.ja.md#最初の管理者)、`--log-level` と監査イベントは[監査](errors-and-logs.ja.md#監査)にある。
* `--backup-retention` の値は、`14 days` のように、`INTERVAL` のリテラルと同じ書式で書く（[`INTERVAL`](types.ja.md#interval)）。1 秒以上でなければならない。上限は設けない。範囲の外の値と、書式に合わない値では、起動しない。
* `SIGTERM` を受けたら、新しいリクエストを断ってから、終了する。
  * 新しいリクエストを断った後、実行中のトランザクションを最大 25 秒待つ（一般的なコンテナ環境の停止猶予 30 秒に対して 5 秒の余裕を残す）。
  * トランザクションでない実行中のリクエストも、同じ上限まで待つ。上限を過ぎたら、残った接続を閉じて、終了コード `0` で終了する。
  * 上限を過ぎた時点で Journal の確定を待っているコミットには、接続を閉じる前に、`COMMIT_RESULT_UNKNOWN` を返す。Journal がエントリを受け取った後なので、確定したかどうかが分からないためである（[責務と、その境界](architecture.ja.md#責務とその境界)）。
  * トランザクションを待った後、`Consume` ストリームを閉じて、ワーカーにつなぎ直させる。
  * `Consume` ストリームを閉じた後、WAL を書き切ってから終了する。
  * 高可用性構成のリーダーは、可能ならフォロワーへリーダー権限を移譲してから終了する。
* `SIGINT` は、`SIGTERM` と同じに扱う。端末の Ctrl-C でも、`SIGINT` を送るプロセスの管理の仕組みでも、同じ止まり方にするためである。
* 止まる途中で、2 回目の `SIGTERM` か `SIGINT` を受けたら、待たずに、すぐにプロセスを終える。プロセスは、そのシグナルで終わり、終了コードを持たない。残ったリクエストの接続は切れる。WAL を書き切る処理と、チェックポイントは、行わない。それでもデータは失わない。コミットは、応答を返す前に永続化しているためである。
* `SIGQUIT` は、Go のランタイムの振る舞いのままにする。ランタイムは、goroutine のスタックを `stderr` に書き、終了コード `2` でプロセスを終える（[終了コード](errors-and-logs.ja.md#終了コード)）。止まらなくなった Go のプロセスのスタックを取る、標準の手段を残すためである。
* サーバーが自分でプロセスを止める場合と、終了コードは、[プロセスを止める場合](errors-and-logs.ja.md#プロセスを止める場合)にある。

## メモリの上限

* サーバーは、起動するときに、Go のランタイムのメモリの上限を決める。上限は、使えるメモリの 75% である。残りは、OS のページキャッシュと、Go のヒープの外のメモリに残す。
* 使えるメモリは、プロセスの cgroup と、その親の cgroup のメモリの上限のうち、最も小さいものである。cgroup の版 2 と、版 1 のメモリのコントローラを読む。どの cgroup にも上限がない場合と、ホストのメモリの方が小さい場合は、ホストのメモリとする。
  * 理由：Go のランタイムは、cgroup のメモリの上限を読まない。コンテナでメモリの上限だけを設定すると、ヒープが上限を超え、カーネルがプロセスを止める。何も設定しない状態で安全にするためである（[既定値を有用かつ安全にする](../principles.ja.md#既定値を有用かつ安全にする)）。
* 75% は、決まった値である。設定項目にしない。
* 環境変数 `GOMEMLIMIT` がある場合は、その値を上限とし、サーバーは上限を変えない。Go の標準の操作を、そのまま使えるようにするためである。
* 上限を決めるのは、Linux だけである。他の OS では、`GOMEMLIMIT` がなければ、上限を設けない。
* cgroup やホストのメモリを読めない場合は、起動しない（`startup_failed`）。終了コードは `3` である（[終了コード](errors-and-logs.ja.md#終了コード)）。
* 運用者は、上限を `osmia_memory_limit_bytes`（[監視指標](#監視指標)）と `system.server` の `memory_limit_bytes`（[`system.server`](system-views.ja.md#systemserver)）で読める。
* 作業用のメモリの予算は、この上限から決める。

## 証明書の入れ替え

* サーバーは、`--tls-cert`、`--tls-key`、`--raft-ca` のファイルを、1 分ごとに読み直す。証明書を入れ替える道具は、人の手を介さずに、ファイルを書き直すためである。入れ替えのたびに再起動すると、高可用性構成では、リーダーが替わる。
  * 理由：接続ごとにファイルを読むと、すべてのクライアントの経路で、ディスクを読むことになる。間隔は、設定項目にしない。
* 中身が前に読んだものと同じファイルは、使い直さない。
* `--tls-cert` と `--tls-key` は、組で使う。新しい証明書を読めて、その公開鍵が新しい鍵と組になる場合に限り、新しい組を使う。そうでない場合は、前の組を使い続ける。道具は 2 つのファイルを順に書くため、サーバーが、新しい証明書と古い鍵を同時に見ることがあるためである。
* `--raft-ca` は、新しいファイルを CA の証明書として読める場合に限り、新しいものを使う。そうでない場合は、前のものを使い続ける。
* 新しい組と CA は、その後に張る接続から使う。すでに張られている接続は、そのまま続ける。
* クライアント向けの待ち受けと、ノード間通信（[起動と通信](high-availability.ja.md#起動と通信)）で、同じ規則に従う。どちらも、同じ組を使う。
* 読み直しが失敗し始めたら、`tls_reload_failing` の行を出す。失敗が続く間は、行を出し直さない。読み直しが成功したら、`tls_reload_recovered` の行を出す（[`event` の一覧](errors-and-logs.ja.md#event-の一覧)）。`certificate` は、`server`（`--tls-cert` と `--tls-key`）か `raft_ca`（`--raft-ca`）である。
* 使っている証明書の期限は、`osmia_tls_certificate_expiry_timestamp_seconds` で読める（[監視指標](#監視指標)）。ラベルの `certificate` の値は、行と同じである。TLS を使っていない場合は、系列を出さない。期限の前に警告を出せるようにするためである。
* 起動のときに、これらのファイルを使えない場合は、起動しない。終了コードは `3` である（[終了コード](errors-and-logs.ja.md#終了コード)）。

## エンドポイントと認証

1 つのポート（`--listen`）で、gRPC、HTTP/JSON（Connect プロトコル）、メトリクス、ヘルスチェックをすべて受ける。

| エンドポイント | 認証（認証有効時） | 内容 |
| --- | --- | --- |
| gRPC / HTTP/JSON RPC | 必須（`Authorization: Bearer <token>`） | データベース操作（[API](api.ja.md)） |
| `/metrics` | 表の下に書く | Prometheus 形式の監視指標 |
| `/healthz` | 不要 | プロセスの生存確認（ステータスコードのみ返す） |
| `/readyz` | 不要 | このノードが、構成の一員としてリクエストを受け付けられるか（ステータスコードのみ返す） |
| `/leaderz` | 不要 | このノードが、リーダーとしてリクエストを受け付けられるか（ステータスコードのみ返す） |

* `/healthz`、`/readyz`、`/leaderz` はロードバランサやオーケストレータから認証なしで呼び出せるよう、内部情報を返さずステータスコードだけで応答する。
* 3 つのエンドポイントが、サーバーの状態ごとに返すものは、次の表のとおりである。

| 状態 | ポート | `/healthz` | `/readyz` | `/leaderz` |
| --- | --- | --- | --- | --- |
| 起動中（WAL の再生と、データの移行） | 開いている | `200` | `503` | `503` |
| 単一ノードで、リクエストを受け付けている | 開いている | `200` | `200` | `200` |
| `DISK_FULL` で書き込みを断っている | 開いている | `200` | `200` | リーダーなら `200` |
| 高可用性構成のリーダー | 開いている | `200` | `200` | `200` |
| 高可用性構成の、追いついているフォロワー | 開いている | `200` | `200` | `503` |
| 高可用性構成の、追いついていないフォロワー。クラスタに足されるのを待つノードと、リーダーがいないノードを含む | 開いている | `200` | `503` | `503` |
| `SIGTERM` の後 | 閉じている。新しい接続を断る | — | — | — |
| サーバーが自分でプロセスを止めた後 | 閉じている | — | — | — |

* ポートは、WAL の再生の前に開く。プローブが、起動中のサーバーと、動いていないサーバーを見分けられるようにするためである。再生が長いときに、オーケストレータが、復旧の途中のサーバーを止め直すことがない。
* 起動中は、RPC を処理せず、`LEADER_UNAVAILABLE` を返す。`/metrics` は、起動中も答える。
* `/readyz` が `200` を返すのは、`server_started` の行を書いた後である（[`event` の一覧](errors-and-logs.ja.md#event-の一覧)）。
* 追いついているフォロワーとは、リーダーと通信できていて、リーダーが確定したエントリのうち、まだ適用していないものが 1,000 以下のフォロワーである。
* `/readyz` は、オーケストレータに「このノードは構成の一員として動いている」ことを伝える。フォロワーが `200` を返さないと、1 台ずつ更新するローリングアップデートが、最初のフォロワーで止まるためである。
* `/leaderz` は、リーダーにだけリクエストを送りたいロードバランサのためのものである。公式 SDK は `NOT_LEADER` に従ってリーダーへ切り替えるが、HTTP/JSON のクライアントと、ロードバランサの先のノードに直接つなげないクライアントは、切り替えられないためである。
* `/readyz` と `/leaderz` は、2 つの別の問い（構成の一員として動いているか、リーダーか）に答えるので、同じことの 2 つのやり方ではない。
* `DISK_FULL` の間も、`/readyz` は `200` を返す。読み取りと、空きを作る削除は続けられる。ロードバランサから外すと、書き込みのクライアントは、理由の分かる `DISK_FULL` の代わりに、接続の失敗を受けることになるためである。
* `/metrics` はオブジェクト名や稼働量を含むため、認証有効時は `monitor` または `admin` ロールのトークンを必須とする（[既定値を有用かつ安全にする](../principles.ja.md#既定値を有用かつ安全にする)）。
* `/metrics` は全体集計の指標だけを出力し、テナント ID をラベルに含めない（テナント数が増えたときのカーディナリティ爆発を防ぐため）。テナント別の監視指標は `system.table_tenants`、`system.stream_tenants`、`system.consumer_tenants` で参照する（[システムビュー](system-views.ja.md)）。

## 監視指標

`/metrics` は、次の指標を Prometheus の形式で返す。この表にない指標は、約束しない（[互換性](#互換性)）。

* 名前は、Prometheus の命名の慣習に従う。`osmia_` で始める。単位は秒とバイトを使い、名前の末尾に書く。増え続ける値（カウンタ）は、`_total` で終える。
* プロセスの標準の指標（`process_start_time_seconds`、`process_cpu_seconds_total`、`process_resident_memory_bytes`、`process_open_fds`、`process_max_fds`）は、`osmia_` で始めない。これらは、Prometheus のクライアントが出す標準の名前のまま返す（[広く定着した標準に従う](../principles.ja.md#広く定着した標準に従う)）。監視の道具は、この名前で、再起動、メモリの増加、ファイル記述子の不足を見るためである。
* プロセスの標準の指標は、Linux で返す。値は、`/proc` から読む。読めない場合は、`/metrics` が `500` を返す。
* Go のランタイムの指標（`go_*`）は、返さない。その名前と意味は、Go のバージョンで変わるためである。
* システムビューにある量は、システムビューと同じ言葉で名付ける。ラベルの名前は、システムビューの列の名前と同じにする。
* テナント ID は、ラベルに含めない（[エンドポイントと認証](#エンドポイントと認証)）。
* システムビューで `NULL` になる値（上限なし、該当するイベントなし）は、その系列を出さない。
* カウンタは、そのノードが数え始めてからの数である。再起動やリーダーの交代で、0 に戻る。
* ヒストグラムの区切りの値は、約束しない。
* 高可用性構成では、各ノードが自分の指標を返す。「返すノード」が `leader` の指標は、リーダーだけが返す。すべてのノードが返すと、合計が重複するためである。

<!-- defgen begin: defs/metrics.txtpb -->
| 指標 | 種類 | ラベル | 内容 | 返すノード |
| --- | --- | --- | --- | --- |
| `osmia_build_info` | gauge | `version`, `commit`, `go_version` | Always 1. The labels describe the build of the binary | all |
| `osmia_log_write_failures_total` | counter | — | The number of log lines that the server could not write | all |
| `osmia_disk_free_bytes` | gauge | — | The free space of the data directory | all |
| `osmia_disk_write_stop_bytes` | gauge | — | The threshold at which the server refuses writes | all |
| `osmia_disk_space_low` | gauge | — | 1 if the free space is expected to reach the threshold within 72 hours, otherwise 0 | all |
| `osmia_backup_pending_wal_bytes` | gauge | — | The amount of WAL that the backup has not sent | leader |
| `osmia_backup_lag_seconds` | gauge | — | The delay since the last send completed | leader |
| `osmia_cluster_leader` | gauge | — | 1 if this node is the leader, otherwise 0 | all |
| `osmia_cluster_node_healthy` | gauge | `node_id` | 1 if the node gave a recent response, otherwise 0 | leader |
| `osmia_cluster_log_lag_entries` | gauge | `node_id` | The lag behind the log of the leader | leader |
| `osmia_shards` | gauge | `role` | The number of the shards that this node holds. `role` is `leader`, `follower`, or `learner` | all |
| `osmia_shard_epoch` | gauge | `shard_id` | The current `epoch` of the `ShardMap` of the shard | all |
| `osmia_shard_split_in_progress` | gauge | — | The number of the splits of shards in progress | meta_leader |
| `osmia_catalog_version` | gauge | `role` | The version of the catalog. `role` is `meta` or `local` | all |
| `osmia_catalog_sync_lag_versions` | gauge | `shard_id` | The lag of the sync of the local catalog from the Meta Raft, in versions | all |
| `osmia_commitlog_fsync_duration_seconds` | histogram | — | The time that one `fsync` of the CommitLog that the node shares took | all |
| `osmia_commitlog_group_size` | histogram | — | The number of the entries of shards that one `fsync` groups | all |
| `osmia_rpc_requests_total` | counter | `method`, `grpc_code`, `reason` | The number of RPCs that ended. `reason` is the empty string when there is no reason | all |
| `osmia_rpc_request_duration_seconds` | histogram | `method` | The time that an RPC took. `Transaction` and `Consume` are not included | all |
| `osmia_tx_commits_total` | counter | `kind` | The number of committed transactions | leader |
| `osmia_tx_conflicts_total` | counter | `kind` | The number of detected conflicts. Conflicts of batches that the server retried are also counted | leader |
| `osmia_tx_commit_duration_seconds` | histogram | — | The time from the request to commit until the commit is final | leader |
| `osmia_tx_history_bytes` | gauge | — | The size of the history of the committed writes that the leader keeps to check conflicts, counted as its limit counts it | leader |
| `osmia_tx_history_limit_conflicts_total` | counter | `kind` | The number of conflicts because the history of the committed writes dropped an entry at its limit. `osmia_tx_conflicts_total` also counts them | leader |
| `osmia_queries_active` | gauge | `kind` | The number of running `Query` calls and transactions | leader |
| `osmia_snapshot_oldest_age_seconds` | gauge | — | The age of the oldest live snapshot of a transaction or a `Query`, in the time of the leader. 0 when no snapshot is live | leader |
| `osmia_catalog_versions` | gauge | — | The number of catalog versions whose decoded catalog the leader keeps: the newest one, and each one that a live snapshot of a transaction or a `Query` holds | leader |
| `osmia_catalog_bytes` | gauge | — | The encoded size in bytes of the newest catalog version: the sum of the encoded sizes of its definitions. The limit of the size of the catalog is on this number | leader |
| `osmia_idempotency_records` | gauge | — | The number of records of idempotency keys (approximate). A record counts after its expiry time until the DB removes it | leader |
| `osmia_idempotency_record_bytes` | gauge | — | The size of the records of idempotency keys (approximate): the bytes of their keys and values. A record counts after its expiry time until the DB removes it | leader |
| `osmia_jobs_active` | gauge | `state` | The number of jobs that are not complete (`RUNNING`, `PAUSED`, and `FAILED` of DML jobs) | leader |
| `osmia_table_rows` | gauge | `schema_name`, `table_name` | The number of rows (approximate) | leader |
| `osmia_table_size_bytes` | gauge | `schema_name`, `table_name` | The size of the table and its indexes | leader |
| `osmia_stream_events` | gauge | `schema_name`, `stream_name` | The number of events that the stream keeps | leader |
| `osmia_stream_size_bytes` | gauge | `schema_name`, `stream_name` | The size that the stream keeps | leader |
| `osmia_stream_max_size_bytes` | gauge | `schema_name`, `stream_name` | The value of the `max_size` setting | leader |
| `osmia_stream_unmatched_events` | gauge | `schema_name`, `stream_name` | The number of events that match no Consumer | leader |
| `osmia_stream_oldest_unmatched_age_seconds` | gauge | `schema_name`, `stream_name` | The age of the oldest of those events | leader |
| `osmia_stream_emitted_events_total` | counter | `schema_name`, `stream_name` | The number of `EMIT` events that commits made final. Signals are also counted | leader |
| `osmia_stream_cron_overdue_seconds` | gauge | `schema_name`, `stream_name` | The time since the scheduled time, when a signal waits because it cannot be emitted. 0 when no signal waits | leader |
| `osmia_stream_cron_skipped_total` | counter | `schema_name`, `stream_name` | The number of scheduled signals that were not emitted | leader |
| `osmia_consumer_workers` | gauge | `schema_name`, `consumer_name` | The number of connected `Consume` streams | leader |
| `osmia_consumer_lag_events` | gauge | `schema_name`, `consumer_name` | The number of unprocessed events | leader |
| `osmia_consumer_inflight_events` | gauge | `schema_name`, `consumer_name` | The number of events in processing | leader |
| `osmia_consumer_oldest_pending_age_seconds` | gauge | `schema_name`, `consumer_name` | How long the oldest unprocessed event has waited | leader |
| `osmia_consumer_blocked_ordering_keys` | gauge | `schema_name`, `consumer_name` | The number of ordering keys that are stopped while they wait for a settlement | leader |
| `osmia_consumer_delivered_events_total` | counter | `schema_name`, `consumer_name` | The number of deliveries. Redeliveries are included | leader |
| `osmia_consumer_settled_events_total` | counter | `schema_name`, `consumer_name`, `action` | The number of settlements. `action` is `ACK`, `NAK`, or `TERM` | leader |
| `osmia_settle_failures_total` | counter | `action`, `reason` | The number of operations that failed in `Settle`. `action` is `ACK`, `NAK`, `TERM`, or `EXTEND`. When the whole RPC is refused, `osmia_rpc_requests_total` counts it | leader |
| `osmia_consumer_expired_deliveries_total` | counter | `schema_name`, `consumer_name` | The number of deliveries that passed `ack_wait` | leader |
| `osmia_consumer_dropped_unconsumed_events_total` | counter | `schema_name`, `consumer_name` | The number of events that were deleted before they were consumed | leader |
| `osmia_consumer_dead_letter_events` | gauge | `schema_name`, `consumer_name` | The number of events in the DLQ | leader |
| `osmia_consumer_dead_letter_size_bytes` | gauge | `schema_name`, `consumer_name` | The size of the DLQ | leader |
| `osmia_consumer_dead_lettered_events_total` | counter | `schema_name`, `consumer_name`, `dead_letter_reason` | The number of events that were moved to the DLQ | leader |
| `osmia_consumer_dead_letter_dropped_events_total` | counter | `schema_name`, `consumer_name` | The number of events that were deleted from the DLQ automatically | leader |
| `osmia_consumer_redriven_events_total` | counter | `schema_name`, `consumer_name` | The number of redriven events | leader |
| `osmia_consumer_paused` | gauge | `schema_name`, `consumer_name` | 1 if the Consumer is paused, otherwise 0 | leader |
| `osmia_memory_limit_bytes` | gauge | — | The memory limit of the Go runtime of the server | all |
| `osmia_checkpoint_pending_wal_bytes` | gauge | — | The size of the entries that the node applied after its last checkpoint. 0 after each checkpoint | all |
| `osmia_auth_failures_total` | counter | `cause` | The number of failed authentications. `cause` is a cause of the list of the causes of a failed authentication | all |
| `osmia_tls_certificate_expiry_timestamp_seconds` | gauge | `certificate` | The time when the certificate in use expires, in seconds since the Unix epoch | all |
| `process_start_time_seconds` | gauge | — | The time when the process started, in seconds since the Unix epoch | all |
| `process_cpu_seconds_total` | counter | — | The CPU time that the process used, in user mode and in kernel mode | all |
| `process_resident_memory_bytes` | gauge | — | The resident memory of the process | all |
| `process_open_fds` | gauge | — | The number of file descriptors that the process has open | all |
| `process_max_fds` | gauge | — | The largest number of file descriptors that the process can open | all |
| `osmia_storage_write_buffer_bytes` | gauge | — | The memory of the batches of the KV Store that are not in a file yet: the active memtable and the memtable that waits for its flush | all |
| `osmia_storage_write_stall_seconds_total` | counter | — | The time for which the writes of the KV Store waited for the flush of a memtable | all |
| `osmia_storage_write_buffer_range_deletions` | gauge | — | The number of the range deletions of the active memtable of the KV Store | all |
| `osmia_storage_level0_runs` | gauge | — | The number of the runs of level 0 of the storage engine | all |
| `osmia_storage_merge_pending_bytes` | gauge | — | The sum of the bytes by which each level from 1 to 5 of the storage engine is larger than its target | all |
| `osmia_storage_extra_slices` | gauge | — | The number of the slices of the storage engine beyond one slice for each data file | all |
| `osmia_storage_manifest_bytes` | gauge | — | The size of the manifest of the storage engine | all |
| `osmia_storage_step_bytes_total` | counter | `kind` | The bytes that the steps of the storage engine wrote. `kind` is the kind of the step: `flush`, `level0_merge`, `push_down`, `data_file_rewrite`, or `value_file_rewrite` | all |
| `osmia_storage_pinned_bytes` | gauge | `kind` | The bytes that snapshots and copies of the durable state keep out of the current state of the storage engine. `kind` is `memory` for the memtables in memory, and `disk` for the files | all |
| `osmia_storage_cache_bytes` | gauge | — | The memory of the block cache of the storage engine | all |
| `osmia_storage_open_files` | gauge | — | The number of the files that the storage engine has open | all |
| `osmia_storage_deleted_data_oldest_age_seconds` | gauge | — | The age of the oldest range deletion whose data a file of the storage engine still holds, or 0 when no file holds such data | all |
| `osmia_storage_deleted_data_files` | gauge | — | The number of the data files and the value files of the storage engine that hold the data of a range deletion and wait for their rewrite | all |
| `osmia_storage_value_garbage_bytes` | gauge | — | The bytes of the values of the value files of the storage engine that no reference refers to, by the estimate of the manifest | all |
| `osmia_storage_files` | gauge | `kind` | The number of the files of the state of the storage engine. `kind` is `data` or `value` | all |
| `osmia_columnar_write_buffer_bytes` | gauge | — | The memory of the MemParts of the Columnar Store | all |
| `osmia_columnar_write_stall_seconds_total` | counter | — | The time for which writes stopped while they waited for a flush or a merge of the Columnar Store | all |
| `osmia_columnar_parts` | gauge | — | The number of the live `.cpart` files | all |
| `osmia_columnar_max_parts_per_partition` | gauge | — | The most `.cpart` files that one partition has and that are not merged | all |
| `osmia_columnar_size_bytes` | gauge | `schema_name`, `table_name` | The size of the `.cpart` files of the Append-Only table | all |
| `osmia_columnar_step_bytes_total` | counter | `kind` | The bytes that the steps of the Columnar Store wrote. `kind` is `flush`, `merge`, or `rewrite` | all |
| `osmia_columnar_deleted_data_parts` | gauge | — | The number of the `.cpart` files that hold deleted data and wait for their rewrite | all |
| `osmia_columnar_deleted_data_oldest_age_seconds` | gauge | — | The age of the oldest `.cpart` file that holds deleted data | all |
| `osmia_columnar_expired_parts_total` | counter | — | The number of the `.cpart` files that `TTL` deleted after they expired | all |
<!-- defgen end: defs/metrics.txtpb -->

* `osmia_build_info` のラベルは、[`osmia version`](cli.ja.md#osmia-version) の同じ名前の項目と同じ値である。障害の報告で、どのビルドかを、動いているサーバーから答えられるようにするためである。
* `kind` の値は、[`system.queries`](system-views.ja.md#systemqueries-と-kill-query) の `kind` と同じである。ジョブの塊のトランザクションは、`'JOB'` とする。
* `method` の値は、RPC の名前である（`ExecuteTx` など）。
* `state`、`action`、`dead_letter_reason` の値は、システムビューと SQL での書き方と同じである。
* `osmia_disk_space_low` の見込みの立て方は、[ディスクの空きと書き込みの失敗](#ディスクの空きと書き込みの失敗)にある。
* `osmia_stream_cron_skipped_total` が数える、出さなかった回は、[出す規則](streams.ja.md#出す規則)にある。
* 削除されたテーブルに書き込んだトランザクションのコミットの失敗（[実行中のトランザクションへの影響](schema-changes.ja.md#実行中のトランザクションへの影響)）は、`osmia_tx_conflicts_total` に数えない。スキーマの変更による失敗は、競合ではないためである。
* 一括トランザクションは、競合をクライアントに見せない。そのため、conflict history の上限（[大きさと時間の上限](limits.ja.md#大きさと時間の上限)）が競合を起こしていることは、`osmia_tx_history_limit_conflicts_total` だけが示す。

## ログ

* サーバーのログは、すべて標準出力（`stdout`）へ構造化 JSON（JSON Lines、1 行 1 JSON）で出力する。ログ形式の切り替え設定や、DB 内部でのファイルローテーションは持たない。
* `stdout` は、プロセスが機械向けに出す JSON Lines の出力である。サーバーのログと、CLI の `--format json`（[CLI](cli.ja.md)）が、これに当たる。`stderr` は、人と、Go のランタイムのためのものである。Go のランタイムは、クラッシュの出力を、必ず `stderr` に書く。そのため、`stdout` には、JSON の行だけが出る。
* 行の形、`event` の一覧、監査イベントは、[ログ](errors-and-logs.ja.md#ログ)にある。

## ディスクの空きと書き込みの失敗

* 空き容量が「ストレージエンジンが最悪の場合に一時的に使う量（コンパクションの作業領域など）に、トランザクションの上限（64 MiB）を足した量」を下回ったら、書き込みを `DISK_FULL` で断る。具体的な値はストレージエンジンで決まる。本当に満杯になってからでは、コンパクションや WAL の書き込みが途中で失敗し復旧が難しくなるためである。
* その状態でも、容量を空ける操作（`DELETE`、`TRUNCATE`、`DROP`、`PURGE TENANT`）と、`ACK` / `NAK` / `TERM` は受け付ける。読み取りも止めない。
  * 消したデータの空きが戻るまでの上限は、[消したデータが残る時間](#消したデータが残る時間)にある。
* 空き容量が戻ったら、自動で書き込みを再開する。
* 高可用性構成での判定は、[ディスクの空き](high-availability.ja.md#ディスクの空き)にある。
* 空き容量を監視の指標に出す。現在の増え方が続くと 72 時間以内に書き込みを断る閾値に達する見込みになったら、ログに警告を出す。この見込みは、`system.server` の `disk_space_low` でも見られる。週末（約 64 時間）をまたいでも次の営業日に対応すれば間に合うようにするためである。
* `fsync` が失敗した場合は、再試行せずにプロセスを止める。OS のページキャッシュから未書き込みデータが破棄されることがあり、再試行が成功しても永続化が保証できないためである。再起動して WAL から復旧する。
* 書き込みと `fsync` が、60 秒たっても返らない場合も、プロセスを止める。止まったディスクでは、エラーが返らず、コミットが終わらないまま待つためである。`fsync` の失敗と同じく、データが永続化したかを知れないので、動き続けない。止まれば、プロセスを管理する仕組みが再起動でき、高可用性構成では他のノードがリーダーになれる。
  * 60 秒は、固定の値で、設定はない。Linux のブロック層は、ディスクへの 1 回の命令を、既定で 30 秒で時間切れにする。60 秒は、その時間切れを 1 回やり直しても返らない長さである。遅いが正常なディスクで、再起動を起こさないためである。
  * 時間は、VFS で測る（[テストでの差し替えと検査基盤](architecture.ja.md#テストでの差し替えと検査基盤)）。WAL、Stream Store、KV Store のすべてのファイルに、同じ規則が当たる。
* 書き込みの I/O エラーでも、プロセスを止める。空きが尽きて、書き込みが失敗した場合を含む。閾値は、これが起きる前に、書き込みを断るためのものである。他のプロセスがディスクを使い切った場合などには、閾値で断っていても、起きうる。その場合は、ディスクの空きを作ってから、起動する。
* DB が書くファイル（WAL、Stream のセグメント、ストレージエンジンのファイル）は、ファイルシステムが同じディレクトリの中の名前の変更を行った順に残すことに頼らない。名前を変えた後は、ディレクトリを `fsync` する。

## バックアップと復元

* 送り先は `--backup-url` の 1 つだけで決める（例：`s3://bucket/prefix`）。S3 互換オブジェクトストレージや、ローカルの `file:///path` も使える。
* 認証情報は、AWS SDK の標準の解決順（環境変数、インスタンスのロールなど）に従う。
* WAL を 1 秒ごとに送る。単一ノードでディスクが物理破損した場合に失うのは、まだ送れていない WAL の分である。送信が追いついている間は、約 1 秒分になる（[原子性・分離性・永続性](../guarantees.ja.md#原子性分離性永続性)）。
* ベースのチェックポイントは、前回のチェックポイント以降の WAL が DB の大きさを超えたら送る。復元にかかる時間（チェックポイントの読み込みと WAL の再生の合計）を DB の大きさに比例する範囲に収めるためである。
* 前回のベースのチェックポイントから 7 日たった場合も、ベースのチェックポイントを送る。その間のエントリの有無によらない。
  * 理由：消したデータが送り先に残る時間に、上限を設けるためである（[消したデータが残る時間](#消したデータが残る時間)）。WAL の量だけで決めると、書き込みの少ない DB では、次のベースのチェックポイントを送らない。そのため、消したデータを持つ古いチェックポイントが、復元の起点として残り続ける。7 日は、書き込みの少ない大きな DB でも、DB の全体を送る回数を、週に 1 回に抑える長さである。
* コミットは送信を待たない。送れていない WAL はローカルに残して後で送り、遅れを監視の指標に出す。溜まってディスクの空きが減れば、[ディスクの空きと書き込みの失敗](#ディスクの空きと書き込みの失敗)の振る舞いになる。
* 既定で 14 日分を残す（`--backup-retention`）。この期間の中の任意の時点に戻せる。
* 保持の期間の中のどの時点への復元にも使わないファイルは、消す。
* 復元は `osmia restore --from <URL> [--to-time <時刻>] --data-dir <新しいディレクトリ>` で行う。時刻を省略すると、送り先にある最後のエントリまでを戻す。新しいディレクトリに復元するため、既存のデータは壊さない。
* Multi-Raft 構成では、Meta Raft と各 Data Shard のリーダーが、それぞれ `--backup-url` 配下のシャード別領域（`shards/<shard_id>/...`）へベースチェックポイントと WAL を退避する。時刻 `T` への復元は、Meta とすべてのシャードをそれぞれ時刻が `T` 以前のエントリまで適用した状態にそろえる。各シャード内はコミット順と一致するが、異なるシャード間の厳密な同時点は約束しない（[保証](../guarantees.ja.md#同一テナント内での順序)）。
* 時刻 `T` への復元は、時刻が `T` 以前のエントリを、すべて適用した状態を作る。エントリの時刻は、そのエントリのシャードリーダーの時刻である（[トランザクションの時刻](transactions.ja.md#トランザクションの時刻)）。ベースのチェックポイントの時刻は、その位置のエントリの時刻である。
* 復元は、時刻が `T` 以前のベースのチェックポイントのうち、最も新しいものから始める。その後のエントリを、`T` まで再生する。
* 戻せる時刻の範囲は、送り先にある最も古いベースのチェックポイントの時刻から、最後のエントリの時刻の前までである。最後のエントリの時刻は、範囲に含めない。同じ時刻を持つ次のエントリが、まだ送れていないことがあるためである。最後のエントリまで戻すには、時刻を省略する。
* 送るベースのチェックポイントと WAL のセグメントは、どれも、DB の ID を持つ。DB の ID は、空のデータディレクトリで DB を作ったときに決まる。高可用性構成では、すべてのノードが同じ ID を持つ。
* `osmia restore` で作った DB は、新しい ID を持つ。復元した時点より後の変更は、元の DB とは別の歴史になるためである。復元した DB を起動するときは、元の DB と別の送り先を `--backup-url` に指定する。元の DB の送り先では、起動しない。
* 1 つの送り先は、1 つの DB だけが使う。送り先には、それを使う DB の ID を持つ印のファイルを置く。
  * サーバーは、起動のときに、印を読む。印がなければ、ないときだけ作る条件付きの作成で、自分の DB の ID の印を作る。S3 では `If-None-Match: *` を付けた `PUT` で、`file://` では、ないときだけ作る排他的な作成で作る。2 つの DB が同時に起動しても、印を作れるのは一方だけである。
  * 印が他の DB の ID を持つ場合は、起動しない。終了コードは `3` である（[終了コード](errors-and-logs.ja.md#終了コード)）。エラーには、自分の DB の ID と、印の ID を書き、別の送り先を指定するように書く。
  * 送り先に届かず、起動のときに印を読めなかった場合は、起動する。印を確かめるまでは、何も送らない。送るのに失敗したときと同じく、WAL はローカルに残り、`backup_failing` を出す。後で読んだ印が他の DB の ID を持っていた場合は、`backup_destination_in_use` を出し、その送り先には何も送らない。
  * ないときだけ作る条件付きの作成ができない送り先は、使えない。2 つの DB がどちらも印を作れてしまい、1 つの DB だけが使うことを確かめられないためである。
  * 保持の期間を過ぎたファイルを消すときは、自分の DB の ID を持つファイルだけを消す。
  * 理由：`--backup-retention` は古いファイルを消すので、2 つの DB が 1 つの送り先を使うと、互いのバックアップを消しうる。よくある経路は、`osmia restore` で新しい ID の DB を作り、同じ `--backup-url` で起動することである。混ざったことは、復元するときに初めて分かり、そのときには遅い。バックアップは永続性の保証の一部なので、バックアップなしで動くより、起動しないほうが安全である。
* `osmia restore` は、次のことを確かめる。1 つでも満たさなければ、終了コード `1` で失敗する（[安全規則と終了コード](cli.ja.md#安全規則と終了コード)）。

| 確かめること | 失敗する場合 | エラーに書くこと |
| --- | --- | --- |
| 送り先のファイルが、1 つの DB のものである | ファイルが、2 つ以上の DB の ID を持つ | 見つけた DB の ID と、ID ごとの、戻せる時刻の範囲 |
| 戻す時刻が、戻せる範囲の中にある | `--to-time` が、戻せる範囲の外にある | 指定した時刻と、戻せる時刻の範囲 |
| 再生するエントリが、抜けずにそろっている | 始めるベースのチェックポイントの次から、戻す時刻までのエントリで、`LSN` に抜けがある | 抜けている `LSN` の範囲と、その前後のエントリの時刻 |

* 読んだファイルのチェックサムが合わない場合も、終了コード `1` で失敗する。エラーには、ファイルと、その中の位置を書く。
* 失敗した復元は、サーバーが起動できるデータを、`--data-dir` に残さない。頼んだ時点と違う状態で、サーバーが起動するのを防ぐためである。
* 理由：違う DB のファイル、欠けたエントリ、送り先にない時刻から、黙って別の時点の状態を作ると、OP-2（[不変条件](architecture.ja.md#不変条件)）を破る。復元は、急ぐ場面で人が行う。運用者はその結果を正しいと思って使い、失ったことに気づくのは、WAL が保持の期間を過ぎた後になる。
* 元の構成が高可用性構成であっても、`osmia restore` は古い Raft メンバー構成を引き継がず**単一ノード構成として復元する**（復元ノードが本番クラスタへ誤接続する事故を防ぐため）。高可用性構成に戻す場合は、復元後にフォロワーを追加する（[高可用性構成](high-availability.ja.md)）。
* 復元した DB では、未完了の DML のジョブは、一時停止の状態で始まる（[状態と操作](jobs.ja.md#状態と操作)）。

## 消したデータが残る時間

`DROP`、`TRUNCATE`、`PURGE TENANT` で消したデータが、ディスク、WAL、バックアップから消えるまでの上限を定める。

| 場所 | 上限 |
| --- | --- |
| WAL のセグメント。高可用性構成では、Raft ログのセグメント | 1 時間 |
| データディレクトリのすべてのファイル | 24 時間 |
| バックアップの送り先のすべてのファイル | 保持の期間（`--backup-retention`）に、8 日を足した時間 |

* 対象は、`DROP`、`TRUNCATE`、`PURGE TENANT`、Append-Only テーブルの `TTL` 期限切れ削除、および [領域の回収](schema-changes.ja.md#領域の回収)が挙げる DDL が消したデータである。消すものと、読み取りと配信から消える時点は、それぞれの文の節にある（[削除](schema-changes.ja.md#削除)、[`TRUNCATE` と `PURGE`](tenants.ja.md#truncate-と-purge)、[TTL 削除と範囲の削除](columnar-storage.ja.md#ttl-削除と範囲の削除)）。
* 上限を過ぎた後は、その場所のどのファイルも、消したデータのバイト列を持たない。
* 時間は、その文のエントリを適用した時点から数える。高可用性構成では、ノードごとに、そのノードが適用した時点から数える。送り先では、リーダーが適用した時点から数える。
* WAL の上限は、チェックポイントで守る。DB は、前のチェックポイントの後にエントリを適用したら、WAL の上限の時間の中で、次のチェックポイントを取る。
  * 理由：チェックポイントの費用は、KV Store の memtable のフラッシュで、小さい。上限を短くすると、小さなファイルが増える。高可用性構成では、止まっていたフォロワーに、ログの代わりにチェックポイントを送ることが増える。
* データディレクトリの上限は、範囲の削除のフラッシュと、ファイルの書き直しで守る（[範囲の削除](storage-engine.ja.md#範囲の削除)、[TTL 削除と範囲の削除](columnar-storage.ja.md#ttl-削除と範囲の削除)）。消したデータを、残るデータと一緒に持つファイルは、消したデータを除いて書き直す。Stream のセグメント、KV Store のデータファイルと値ファイル、Columnar Store の `.cpart` ファイルが、これに当たる。
  * 理由：24 時間は、それより前のスナップショットを待つ時間（[スナップショットを保持できる時間](limits.ja.md#大きさと時間の上限)）と、書き直しの時間を含む。書き直しの費用は、書き直すファイルの大きさに比例し、消したデータの量によらない。`PURGE TENANT` は、そのテナントのデータを持つ、多くのファイルを書き直させる。24 時間にすれば、書き直しをまとめて行える。テナントを何度も消す使い方でも、1 つのファイルを書き直す回数は、消した回数ではなく、時間で決まる。
* 送り先の上限は、データディレクトリの上限の後に作るベースのチェックポイントで守る。そのチェックポイントは、消したデータを持たない。それより前のファイルは、そのチェックポイントの時刻から保持の期間がたつと、どの復元にも使わなくなり、消える（[バックアップと復元](#バックアップと復元)）。
  * 理由：保持の期間の中の時点へ戻せるように、消す前の時点への復元に使うファイルは、消せない。8 日は、データディレクトリの上限と、ベースのチェックポイントを送る間隔の上限（[バックアップと復元](#バックアップと復元)）の和である。消したデータを持たない最初のベースのチェックポイントは、適用から、この和の時間がたつまでに作る。
* 送り先から早く消すには、保持の期間を短くする。戻せる時刻の範囲も、同じだけ短くなる。
* エントリを適用せずに、その位置より後のチェックポイントから状態を作ったノードでは、状態を作った時点から数える。`osmia restore` で作った DB と、高可用性構成でリーダーからチェックポイントを受け取ったノードが、これに当たる。
  * 理由：チェックポイントは、それを作ったノードのファイルの写しなので、まだ消していないデータを持つことがある。
* 状態の照合の視点（[状態の照合](high-availability.ja.md#状態の照合)）を持つノードでは、視点を作った後に消したデータを、要約の計算を終えた時点から数える。
  * 理由：視点は、計算を終えるまで、視点の位置の状態を保つ。消したデータも、その状態の一部である。
* WAL とデータディレクトリの上限を過ぎる前に、プロセスが止まった場合は、次に起動した時点から数え直す。
  * 理由：止まっている間は、ファイルを消せない。
* 送り先に届かない間は、送れていない WAL のセグメントがローカルに残り（[バックアップと復元](#バックアップと復元)）、送り先のファイルも消せない。WAL と送り先の上限は、届かなかった時間の分だけ延びる。
* データディレクトリの上限が延びた場合は、送り先の上限も、同じ時間だけ延びる。
* 次のものは、対象の外である。
  * `DELETE` で消した行と、`UPDATE` が書き換える前の値。これらが消える時点は、決めない。
    * 理由：これらは、範囲を持たない。上限を設けるには、1 行を消すたびに、その行を持つファイルを書き直すことになる。多くのデータを、上限のある形で消すには、`TRUNCATE` か `PURGE TENANT` を使う。
  * 期限を過ぎて消えた冪等キーの記録（[冪等キー](transactions.ja.md#冪等キーidempotency_key)）。`DELETE` で消した行と同じく、ファイルから消える時点は、決めない。
    * 理由：記録は、`DELETE` で消した行と同じく、範囲を持たない。
  * 削除した列の値。その行を次に書くまで、行に残る（[領域の回収](schema-changes.ja.md#領域の回収)）。
  * ファイルを消した後に、ファイルシステムとディスクに残るブロック。DB は、ファイルの外のブロックを書き換えられない。

## バージョンとアップグレード

### バージョンの付け方

* バージョンは `YY.N`（例：`26.1`、`26.2`、`27.1`）とする。年と、その年の何回目のリリースかを表す。
* 修正版の番号は持たない。サポートするのは最新のリリースだけとし、不具合の修正も次の番号のリリースとして出す。
* バージョンの番号に互換性の意味は持たせない。互換性は下の約束で保証する。
* gRPC のパッケージ名の `v1` は、製品の番号ではなく API の版である。
* リリースのビルドは、ビルドのときにバージョンを受け取る。それ以外のビルドは、バージョン `0.0` と、機能レベル `0` を返す。

### アップグレード

* 手順は、バイナリを差し替えて再起動するだけとする。単一ノードで止まるのは再起動の数秒で、公式 SDK は `UNAVAILABLE` を受けたら自動でやり直す（[エラー](api.ja.md#エラー)）。
* 過去のすべてのリリースから最新のリリースへ直接アップグレードできることを目指す。データ移行の手順は残し、自動でつなげて実行する。CI で過去リリースのデータから移行できることを検証する。
* ディスク上のフォーマットを変えないリリースは、古いバイナリへ自由に戻せる。
* フォーマットを変えるリリースは、起動後しばらくは古いフォーマットで書き続ける（互換モード / compatibility mode）。この間は古いバイナリへ戻せる。`osmia finalize` を実行するか、次にフォーマットを変えるリリースへ上げたときに、新しいフォーマットへ切り替わる。`osmia finalize` は、稼働中のサーバーに対して `ALTER CLUSTER FINALIZE UPGRADE` を実行する（[メンバー変更とリーダー移譲](high-availability.ja.md#メンバー変更とリーダー移譲)）。
* 新しいフォーマットを前提にした機能は、finalize するまで使えない。使おうとした場合は、finalize が必要であることをエラー（`INVALID_STATE`）で伝える。互換モードの間に新しいフォーマットで書いてしまい、古いバイナリへ戻せなくなるのを防ぐためである。
* 戻せるのは、直前のフォーマットを扱えるリリースまでとする。古いリリースから一気に上げた場合、途中のフォーマットへの切り替えは自動で済ませる。
* フォーマットの切り替えと、データの移行は、リーダーが作るエントリで行う。どちらも Journal を通して、すべてのノードに同じ位置で届く（[責務と、その境界](architecture.ja.md#責務とその境界)）。各ノードが自分でデータを書き換えると、書き換える位置と結果が、ノードによって違いうるためである（[不変条件](architecture.ja.md#不変条件)の OP-3）。単一ノード構成でも、同じ形で行う。
  * フォーマットの切り替えは、finalize のエントリで行う。新しいフォーマットは、そのエントリの位置から始まる。`osmia finalize` のときも、途中のフォーマットへ自動で切り替えるときも、同じである。
  * 前からあるデータを新しいフォーマットへ書き換える移行は、finalize のエントリの後に、リーダーが移行のエントリを作って行う。移行のエントリは、[トランザクションの書き込みの上限](limits.ja.md#大きさと時間の上限)に収まる塊に分ける。塊ごとに、トランザクションと同じくコミットの検証を通してから、Journal へ渡す。移行と並行に書いた値を、古い値で上書きしないためである。
  * 移行の間も、読み書きは止めない。finalize は、移行のエントリがすべて確定したときに終わる。
  * どのフォーマットに切り替えたかと、移行がどこまで進んだかは、状態の一部である。KV Store の `cluster_state` のキーに持つ（[キーの種類](architecture.ja.md#キーの種類)）。そのため、チェックポイントと状態の要約に入り（[バックアップ・復旧・チェックポイント統一](architecture.ja.md#バックアップ復旧チェックポイント統一)）、WAL から再生される。
    * 理由：finalize の後に、書くフォーマットがノードによって違うと、同じ WAL から違う状態ができ、OP-3 を破る。Journal が 1 つの `LSN` に並べる状態に置くと、すべてのノードが、同じ位置で切り替わる。
  * これとは別に、ディスクにあるファイルのバイト列がどのフォーマットかは、ノードごとの事実である。WAL のセグメントと、KV Store のマニフェストは、それぞれ、自分のフォーマットの版を、先頭の決まった位置に持つ。ノードは、各ファイルを、その版で読む。
    * 理由：扱えるより新しいフォーマットのデータディレクトリでは、起動しない（下の古いバイナリの規則）。この検査は、ストレージエンジンがマニフェストの他の部分を読む前に行う（[起動とクラッシュ](storage-engine.ja.md#起動とクラッシュ)）。KV Store のマニフェストは、永続した状態の根なので、その版が、状態のフォーマットを表す（[責務と、その境界](architecture.ja.md#責務とその境界)）。
  * WAL のエントリのフォーマットは、ログの中の位置で決まる。finalize のエントリより後のエントリは、すべて新しいフォーマットである。フォーマットは、エントリを追記するときに決まる。確定や適用のときには決まらない。
    * 理由：WAL は、State Machine が適用する前に、エントリを追記する。適用で境目を決めると、境目が、ノードごとの適用の速さで変わる。ログの中の位置で決めると、同じログを持つノードは、同じ境目を持つ（[不変条件](architecture.ja.md#不変条件)の OP-3）。
  * 1 つの WAL のセグメントは、1 つのフォーマットのエントリだけを持つ。WAL は、finalize のエントリを追記したら、そのセグメントを閉じる。次のエントリは、新しいセグメントに書く。新しいセグメントのヘッダは、新しいフォーマットを持つ。
    * 理由：ヘッダの版が、セグメントの全体を表す。そのため、ノードは、セグメントを、ヘッダの版だけで読める。
  * リーダーは、finalize のエントリより後に提案するエントリを、新しいフォーマットで作る。finalize のエントリが確定する前も、同じである。そのため、finalize のエントリを適用する前に、新しいフォーマットのセグメントがあることがある。
  * ログが、確定していない末尾を捨て、その末尾が finalize のエントリを含む場合は、新しいフォーマットのセグメントも、一緒に消す。その後に追記するエントリは、古いフォーマットになる。末尾を捨てるのは、高可用性構成で新しいリーダーのログに合わせるときと、書きかけの末尾を復旧で切り詰めるときである。
    * 理由：ログは、末尾だけを捨てる。そのため、finalize のエントリを捨てるときは、その後のエントリも捨てる。新しいフォーマットのセグメントは、その後のエントリだけを持つ。Raft は、ログの先頭からの並びを、すべてのノードで同じに保つので、どのノードでも同じになる。
  * ノードは、新しく作るマニフェストを、`cluster_state` のフォーマットで書く。ファイルのヘッダの版と `cluster_state` が違う場合は、次のとおりである。
    * ヘッダの版が古い場合は、finalize の前に書いたファイルである。ノードは、そのファイルを、ヘッダの版で読み続ける。古いフォーマットの WAL のセグメントは、チェックポイントの後に消すことで、なくなる。古いフォーマットのマニフェストは、次のステップで書き直すことで、なくなる。
    * チェックポイントから始めるノードと、復元するノードは、チェックポイントの `cluster_state` のフォーマットで、ファイルを書く。finalize の前のチェックポイントでは、古いフォーマットである。それより新しいフォーマットのファイルは、受け取った状態の一部ではないので、残さない。そのため、finalize のエントリより前の時点へ復元したデータディレクトリでは、古いバイナリも起動できる。
  * チェックポイントから始めるノードは、チェックポイントにあるフォーマットと移行の進み具合から、続きのエントリを適用する。互換モードの間のチェックポイントは古いフォーマットで書くので、古いバイナリのノードも受け取れる。
  * 復元は、finalize と移行のエントリを、WAL のその位置で再生する。finalize のエントリより前の時点へ復元すると、古いフォーマットの DB になる。
  * finalize のエントリが切り替えるフォーマットを扱えないバイナリは、そのエントリを適用しない。そのエントリを持つデータディレクトリでは、エントリが確定する前でも、起動しない。そのため、古いバイナリへ戻せるのは、`osmia finalize` を実行する前までである。
    * 理由：finalize のエントリと、その後の新しいフォーマットのセグメントは、エントリが確定する前から、ディスクにある。`osmia finalize` が結果を返す前に、エントリが追記されていることもある。
* フォーマットを変えるリリース自体を減らすため、WAL・チェックポイント・KV の符号化は、後から項目を足しても古いバイナリが読み飛ばせる前方互換な形式とする。項目追加程度の変更ではフォーマットの切り替えも finalize も要らない。
* 古いバイナリが読み飛ばしてよいのは、State Machine が書く状態を変えない項目だけである。状態を変える項目（新しい種類の効果など）を足すことは、フォーマットを変えることであり、finalize するまで書かない。同じ WAL から、バイナリの版によって違う状態ができるのを防ぐためである（[不変条件](architecture.ja.md#不変条件)の OP-3）。
* 古いバイナリは、知らない種類の効果を読んだ場合、データの破損として止まる（[プロセスを止める場合](errors-and-logs.ja.md#プロセスを止める場合)）。扱えるより新しいフォーマットのデータディレクトリでは、起動しない。
* 現在のフォーマット、finalize の状態、戻せるリリースは `system.server`（[`system.server`](system-views.ja.md#systemserver)）と `osmia status` で確認できる。
* `osmia upgrade-check` で、新しいバイナリで移行できるかをデータを変えずに事前に確かめられる。
* 使える機能のレベルはインスタンス全体で 1 つとする。すべてのテーブルと Stream が 1 本の WAL を共有してトランザクションを確定するため、オブジェクトごとに別バージョンは持たない。キーの符号化の版は、これとは別に、テーブル、索引、ユニーク制約ごとに持つ（[キーの符号化の版](architecture.ja.md#キーの符号化の版)）。
* クライアントは `GetServerInfo` でサーバーのバージョンと機能レベルを取得できる。公式 SDK は接続時にこれを取得し、サーバーが対応していない機能が呼ばれた場合は送信前にエラーを返す。互換モードの間は古いレベルを返すため、finalize 前のサーバーで新しい機能を使ってしまうことはない。

### 組み込みのデータ

* タイムゾーンの規則と Unicode のデータは、バイナリに含めたものを使う。OS のものは使わない。同じバイナリは、どのマシンでも同じ結果を返す。
* それぞれの版は、`system.server` で確認できる（[`system.server`](system-views.ja.md#systemserver)）。
* 版が変わるのは、リリースのときだけである。変わる場合は、リリースノートに書く。
* 版が変わっても、保存済みの生成列の値は再計算せず、既存の行を `CHECK` 制約で検証し直すこともしない。新しく書く行は、新しい版で計算する。既存の行をそろえる場合は、生成列を削除して追加し直す。
* これらのデータを使う関数は、生成列と `CHECK` 制約に書ける。

### 互換性

* 安定版を宣言したリリースから次の約束を適用する。それより前は変わることがある。ただし、ディスク上のデータの自動移行は最初のリリースから守る。
* 約束するのは、プログラムや運用の仕組みが読み書きするものである。人が読むためだけのものは、約束しない。
* 約束の対象は、次の表のとおりである。表にないものは、変わることがある。

| 対象 | 約束するもの | 約束しないもの |
| --- | --- | --- |
| gRPC API と HTTP/JSON | `v1` の中では、追加だけを行う。古い SDK は、新しいサーバーでもそのまま動く。破壊的変更が必要になった場合は `v2` パッケージを新しく作り、`v1` も残す | — |
| エラー | `reason`、gRPC コードとの対応、`metadata` の項目（[エラー](api.ja.md#エラー)） | `message` の文面 |
| SQL | 文法と振る舞い。設定項目の名前と既定値を含む。振る舞いを変えたい場合は、既存のものを残し、新しい構文や関数を足す | — |
| システムビュー | ビューの名前、列の名前、型、意味 | 列の並び順。概算と書いた値の精度 |
| CLI | サブコマンド、フラグ、環境変数、終了コード、`--format json` の出力、スキーマの宣言に書ける文、マイグレーションのファイルの名前の規則、版の一覧の形、記録の表の形（[マイグレーション](migrations.ja.md)） | `--format table` の出力。確認と進み具合の表示 |
| サーバーの設定 | フラグ、環境変数、設定ファイルの項目の、名前、意味、既定値。終了コード（[終了コード](errors-and-logs.ja.md#終了コード)） | — |
| HTTP のエンドポイント | `/metrics`、`/healthz`、`/readyz`、`/leaderz` のパスと、ステータスコードの意味 | — |
| 監視指標 | 指標の名前、種類、単位、ラベル（[監視指標](#監視指標)） | — |
| ログ | 行の形、`event` の名前、`info` 以上の行のフィールド（[ログ](errors-and-logs.ja.md#ログ)） | `message` の文面。`debug` の行 |
| バックアップ | 過去のリリースが作ったバックアップは、新しいリリースで復元できる | 送り先の中の、ファイルの構成 |
| ディスク上のデータ | 過去のすべてのリリースから、起動時に自動で移行する（[アップグレード](#アップグレード)） | データディレクトリの中の、ファイルの構成 |

* 「追加だけを行う」とは、意味の変更、名前の変更、削除をしないことである。足すことがあるのは、メッセージの項目、`reason`、文、関数、ビュー、列、列が取る値、フラグ、指標、ログの `event` とフィールドである。
* 利用者のプログラムは、知らない項目と値を受け取っても動くように書く。公式 SDK は、そのように作る。
* やむを得ず互換性を保てない場合（直接アップグレードできず途中のリリースを経由する必要がある場合を含む）は、リリースノートとアップグレードガイドに影響と移行手順を明記する。

## 開発とテスト

* **軽量な起動と破棄：** `--in-memory` や一時ディレクトリ指定で短時間に起動・破棄でき、結合テストで実 DB をそのまま動かせる。
* **`--in-memory` の振る舞い：** DB のデータを一切永続化せず、`fsync` も行わず、プロセス終了でデータは消える。起動時に永続化しないことをログで警告する。`--backup-url` との組み合わせはエラーとする。`--raft-listen` との組み合わせも、エラーとする。永続化しないノードは、再起動のたびに、Raft が前提にする記録を失うためである。それ以外の振る舞いは通常起動と同一とする。
  * 例外として、`--in-memory` でも、`admin` のトークンのファイルは書く。書く条件は、[最初の管理者](security.ja.md#最初の管理者)にある。
* **仮想時計とテスト支援：** テスト専用の gRPC サービス `osmia.v1.TestService`（[テスト用サービス](api.ja.md#テスト用サービス)）で仮想時計を進められる。時刻指定イベントや `ack_wait` の期限切れを実時間を待たずに検証できる。仮想時計の操作は `--in-memory` で起動したインスタンスでのみ許可し、通常起動のサーバーでは拒否する（`INVALID_STATE`）。
  * 仮想時計の時刻は、OS の時計に、進めた分を足した時刻である。起動した時点では、OS の時計と同じである。実時間とともに進む。
  * 仮想時計は、進めることだけができる。戻す操作と、時刻を指定して合わせる操作は、持たない。
  * `AdvanceClock` は、進めた後の時刻までに起きるはずの、時間駆動の遷移（[責務と、その境界](architecture.ja.md#責務とその境界)）を確定してから、応答を返す。時刻指定のイベントが見えるようになること、`ack_wait` の期限切れ、cron による合図が、これに当たる。ワーカーへの配信は、その後に行われる。
