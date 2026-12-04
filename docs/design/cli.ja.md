# CLI

サーバーと CLI は 1 つのバイナリ `osmia` にまとめる（[起動と設定](operations.ja.md#起動と設定)）。引数なしで実行するとサーバーとして起動し、サブコマンドで CLI の操作を行う。

## コマンドの一覧

### リモート操作コマンド

公開している gRPC API のみを使い、稼働中のサーバーに対して実行する。

<!-- defgen begin: defs/cli.txtpb#remote_commands -->
| コマンド | 用途 |
| --- | --- |
| `osmia sql` | Run SQL interactively or non-interactively |
| `osmia migrate up` | Apply the migrations that are not applied |
| `osmia migrate status` | Show the state of the migrations, and the drift of the definitions |
| `osmia schema inspect` | Write the definitions of the DB in the form of a schema declaration |
| `osmia jobs` | List the jobs |
| `osmia jobs wait <id>` | Wait for a job to complete, and show its progress |
| `osmia dlq redrive <consumer>` | Send the events of a DLQ again in parts, after a check of the target |
| `osmia dlq delete <consumer>` | Delete the events of a DLQ in parts, after a check of the target |
| `osmia cluster add <node-id> <raft-address>` | Add a node to a high availability cluster |
| `osmia cluster remove <node-id>` | Remove a node from a high availability cluster |
| `osmia cluster transfer-leader <shard-id> <node-id>` | Transfer the leadership of the given shard to the given node |
| `osmia cluster pin-tenant <tenant-id>` | Isolate a tenant on a dedicated shard |
| `osmia cluster unpin-tenant <tenant-id>` | Return a pinned tenant to the shared virtual bucket shards |
| `osmia cluster add-learner <shard-id> <node-id>` | Add a read-only learner replica of the given shard on the given node |
| `osmia cluster remove-learner <shard-id> <node-id>` | Remove a read-only learner replica of the given shard from the given node |
| `osmia finalize` | Switch from the compatibility mode to the new disk format |
<!-- defgen end: defs/cli.txtpb#remote_commands -->

* 各コマンドの仕様は、次の節にある。
  * `osmia sql`：[`osmia sql`](#osmia-sql)
  * `osmia migrate up`：[`osmia migrate up`](migrations.ja.md#osmia-migrate-up)
  * `osmia migrate status`：[`osmia migrate status`](migrations.ja.md#osmia-migrate-status)
  * `osmia schema inspect`：[`osmia schema inspect`](migrations.ja.md#osmia-schema-inspect)
  * `osmia jobs`、`osmia jobs wait`：[ジョブ](jobs.ja.md)
  * `osmia dlq redrive`：[再投入](consumers.ja.md#再投入)
  * `osmia dlq delete`：[削除](consumers.ja.md#削除)
  * `osmia cluster add`、`osmia cluster remove`、`osmia cluster transfer-leader`、`osmia cluster pin-tenant`、`osmia cluster unpin-tenant`、`osmia cluster add-learner`、`osmia cluster remove-learner`：[メンバー変更とリーダー移譲](high-availability.ja.md#メンバー変更とリーダー移譲)
  * `osmia finalize`：[アップグレード](operations.ja.md#アップグレード)

### ローカル操作コマンド

データディレクトリを直接操作するため、同じバイナリ内のストレージエンジンを使用する。

<!-- defgen begin: defs/cli.txtpb#local_commands -->
| コマンド | サーバー状態 | 用途 |
| --- | --- | --- |
| `osmia status` | Running or stopped | Show the disk format, the finalize state, and the releases to which the data can go back |
| `osmia upgrade-check` | Stopped (or a copy of the data) | Check, without a change to the data, whether the data can move to a new binary |
| `osmia restore` | Restores into a new directory | Restore from a backup to any point in time |
| `osmia create-admin-token` | Must be stopped | Issue a new `admin` token when the token is lost |
<!-- defgen end: defs/cli.txtpb#local_commands -->

* 各コマンドの仕様は、次の節にある。
  * `osmia status`、`osmia upgrade-check`：[アップグレード](operations.ja.md#アップグレード)
  * `osmia restore`：[バックアップと復元](operations.ja.md#バックアップと復元)
  * `osmia create-admin-token`：[最初の管理者](security.ja.md#最初の管理者)

* 論理ダンプ・インポート専用のコマンド（SQL ダンプ等）は持たない。バックアップと復元は物理的なチェックポイントと WAL を使う `osmia restore` に一本化し、アドホックなデータ抽出には `osmia sql --format json` を使う。`osmia schema inspect` が出力するのは、定義だけである。行とイベントは、出力しない。

### ファイルだけを使うコマンド

サーバーにも、データディレクトリにも、触れない。同じバイナリの中のエンジンを、メモリだけで動かす（[全体の形](migrations.ja.md#全体の形)）。

<!-- defgen begin: defs/cli.txtpb#file_commands -->
| コマンド | 用途 |
| --- | --- |
| `osmia migrate diff <name>` | Write a migration file from the difference with the schema declaration |
| `osmia migrate new <name>` | Make an empty file to write by hand |
| `osmia migrate rebase <version>...` | Give the files new versions, and move them to the end |
| `osmia migrate validate` | Check that the files apply to an empty DB, and that the result is the same as the declaration |
<!-- defgen end: defs/cli.txtpb#file_commands -->

* 各コマンドの仕様は、次の節にある。
  * `osmia migrate diff`：[`osmia migrate diff`](migrations.ja.md#osmia-migrate-diff)
  * `osmia migrate new`：[手で書くファイル](migrations.ja.md#手で書くファイル)
  * `osmia migrate rebase`：[`osmia migrate rebase`](migrations.ja.md#osmia-migrate-rebase)
  * `osmia migrate validate`：[`osmia migrate validate`](migrations.ja.md#osmia-migrate-validate)

* これらのコマンドは、リモート操作コマンド共通のオプションも、ローカル操作コマンド共通のオプションも、使わない。

### バイナリだけを使うコマンド

サーバーにも、データディレクトリにも、ファイルにも、触れない。

<!-- defgen begin: defs/cli.txtpb#binary_commands -->
| コマンド | 用途 |
| --- | --- |
| `osmia version` | Show the version of the binary |
<!-- defgen end: defs/cli.txtpb#binary_commands -->

* `osmia version` の仕様は、[`osmia version`](#osmia-version)にある。

## 共通オプションと環境変数

優先順位はサーバー設定と同じく、コマンドラインフラグ、環境変数の順とする。

### リモート操作コマンド共通

<!-- defgen begin: defs/cli.txtpb#remote_options -->
| フラグ | 環境変数 | 既定値 | 内容 |
| --- | --- | --- | --- |
| `--addr` | `OSMIA_ADDR` | `127.0.0.1:7600` | The address of the server to connect to |
| `--token` | `OSMIA_TOKEN` | none | The authentication token (a token that the DB issued, or a JWT) |
| `--tenant` | `OSMIA_TENANT` | none | The tenant ID for the operation |
| `--tag` | `OSMIA_TAG` | none | The `tag` to attach to the requests |
| `--tls-ca` | `OSMIA_TLS_CA` | none | The CA certificate that verifies the certificate of the server |
| `--insecure` | `OSMIA_INSECURE` | `false` | Connect without TLS to an address other than `localhost` |
| `--format` | `OSMIA_FORMAT` | `table` on a terminal, `json` otherwise | The output format (`table` or `json`) |
<!-- defgen end: defs/cli.txtpb#remote_options -->

* `--tag` が付ける `tag` は、[`tag`](api.ja.md#tag)にある。

### ローカル操作コマンド共通

<!-- defgen begin: defs/cli.txtpb#local_options -->
| フラグ | 環境変数 | 既定値 | 内容 |
| --- | --- | --- | --- |
| `--data-dir` | `OSMIA_DATA_DIR` | `./osmia-data` | The data directory to work on |
<!-- defgen end: defs/cli.txtpb#local_options -->

## `osmia sql`

```sh
# 対話シェルを起動する
osmia sql --addr 10.0.0.11:7600

# 1 文だけ実行して JSON Lines で出力する
osmia sql -c "SELECT * FROM system.tables" --format json

# ファイルから実行する
osmia sql -f schema.sql
```

* **対話モード：** 引数なしで端末に接続しているときに起動する。`BEGIN [FOR TENANT '...']`、`COMMIT`、`ROLLBACK` で対話型トランザクションを操作できる。途中で終了または切断した場合は、未コミットのトランザクションをロールバックする。
* **非対話モード：** `-c "<SQL>"`、`-f <ファイル>`、または標準入力から SQL を読み込んで実行する。文の途中で失敗した場合は即座に非ゼロで終了する。
* **運用制御の文：** `Control` で送る（[文の送り方](sql.ja.md#文の送り方)）。トランザクションの中（`BEGIN` の後）には、書けない。
* **出力形式：** `--format table` は人向けの表形式、`--format json` は 1 行 1 レコードの JSON Lines 形式で標準出力へ書き出す。エラーや進捗表示は標準エラー出力へ書く。
* `--format json` の値は、`json_object` が値を JSON にする対応（[JSON](expressions.ja.md#json)）で書く。`STRING` 以外のキーを持つ `Map` は、キーの JSON の値を文字列にしたものをキーとするオブジェクトにする（`INT64` の `1` は `"1"`、`BYTES` は Base64）。
* 数値は、型の文字列の形のとおり、すべての桁を書く。そのため、出力は正確である。ただし、JSON の数値を 64 ビットの浮動小数点数にする読み手は、大きな `DECIMAL`、`INT64`、`UINT64` の桁を失うことがある。そのような値を文字列として読むには、クエリの中で `STRING` に `CAST` する。
* `--format table` の値の書き方は約束しない。

## `osmia version`

```sh
# 人が読む形で表示する
osmia version

# JSON で出力する
osmia version --format json
```

* 設定を読まない。設定ファイルも、`--format` と `OSMIA_FORMAT` 以外の環境変数も、読まない。ディスク、イメージの中、デプロイに失敗した環境にあるバイナリでも、どのビルドかを答えられるようにするためである。
* 受け付けるフラグは、`--format` だけである。それ以外のフラグと、フラグでない引数は、エラーとする。終了コードは `3` である（[安全規則と終了コード](#安全規則と終了コード)）。
* 出力の項目は、次の表のとおりである。

| 項目 | 内容 |
| --- | --- |
| `version` | バージョン（[バージョンの付け方](operations.ja.md#バージョンの付け方)） |
| `feature_level` | このバイナリが持つ、最も新しい機能レベル |
| `format_version` | このバイナリが書く、最も新しいディスクフォーマットの版 |
| `commit` | ビルドしたコミット。分からない場合は `unknown` |
| `go_version` | ビルドに使った Go の版（例：`go1.26.1`）。Unicode のデータの版は、Go の版で決まる |
| `tzdata_version` | バイナリに含めたタイムゾーンの規則の版（[組み込みのデータ](operations.ja.md#組み込みのデータ)） |
| `unicode_version` | バイナリに含めた Unicode のデータの版 |

* `--format json` は、表の項目を持つ 1 つの JSON オブジェクトを、1 行で標準出力へ書く。`feature_level` と `format_version` は数、それ以外は文字列である。

## 安全規則と終了コード

* 影響が大きい対人操作（`osmia dlq redrive`、`osmia dlq delete`、`osmia finalize`、`osmia cluster remove`）は、対象や影響内容を表示して確認プロンプトを求める。
* `--dry-run` に対応するコマンド（`osmia dlq redrive`、`osmia dlq delete`）は、対象件数と内訳を表示するだけで実行せずに終了する。`osmia migrate up` の `--dry-run` は、実行して取り消す（[`osmia migrate up`](migrations.ja.md#osmia-migrate-up)）。
* 非対話環境（スクリプトや CI）では確認プロンプトを自動で承認せずエラー終了する。確認を省略する場合は `--yes` を明示する。
* 終了コードは次のとおりとする。

<!-- defgen begin: defs/cli.txtpb#exit_codes -->
| 終了コード | 意味 |
| --- | --- |
| `0` | Success |
| `1` | An error in the execution, or an error from the server |
| `2` | The Go runtime ended the process |
| `3` | An error in the command-line arguments or in the settings |
<!-- defgen end: defs/cli.txtpb#exit_codes -->

* 終了コード `2` の規則は、[終了コード](errors-and-logs.ja.md#終了コード)にある。
