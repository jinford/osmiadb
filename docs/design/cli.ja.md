# CLI

サーバーと CLI は 1 つのバイナリ `osmia` にまとめる（[起動と設定](operations.ja.md#起動と設定)）。引数なしで実行するとサーバーとして起動し、サブコマンドで CLI の操作を行う。

## コマンドの一覧

### リモート操作コマンド

公開している gRPC API のみを使い、稼働中のサーバーに対して実行する。コマンドの一覧は [`defs/cli.txtpb`](../../defs/cli.txtpb)（`remote_commands`）にある。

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

データディレクトリを直接操作するため、同じバイナリ内のストレージエンジンを使用する。コマンドの一覧は [`defs/cli.txtpb`](../../defs/cli.txtpb)（`local_commands`）にある。

* 各コマンドの仕様は、次の節にある。
  * `osmia status`、`osmia upgrade-check`：[アップグレード](operations.ja.md#アップグレード)
  * `osmia restore`：[バックアップと復元](operations.ja.md#バックアップと復元)
  * `osmia create-admin-token`：[最初の管理者](security.ja.md#最初の管理者)

* 論理ダンプ・インポート専用のコマンド（SQL ダンプ等）は持たない。バックアップと復元は物理的なチェックポイントと WAL を使う `osmia restore` に一本化し、アドホックなデータ抽出には `osmia sql --format json` を使う。`osmia schema inspect` が出力するのは、定義だけである。行とイベントは、出力しない。

### ファイルだけを使うコマンド

サーバーにも、データディレクトリにも、触れない。同じバイナリの中のエンジンを、メモリだけで動かす（[全体の形](migrations.ja.md#全体の形)）。コマンドの一覧は [`defs/cli.txtpb`](../../defs/cli.txtpb)（`file_commands`）にある。

* 各コマンドの仕様は、次の節にある。
  * `osmia migrate diff`：[`osmia migrate diff`](migrations.ja.md#osmia-migrate-diff)
  * `osmia migrate new`：[手で書くファイル](migrations.ja.md#手で書くファイル)
  * `osmia migrate rebase`：[`osmia migrate rebase`](migrations.ja.md#osmia-migrate-rebase)
  * `osmia migrate validate`：[`osmia migrate validate`](migrations.ja.md#osmia-migrate-validate)

* これらのコマンドは、リモート操作コマンド共通のオプションも、ローカル操作コマンド共通のオプションも、使わない。

### バイナリだけを使うコマンド

サーバーにも、データディレクトリにも、ファイルにも、触れない。コマンドの一覧は [`defs/cli.txtpb`](../../defs/cli.txtpb)（`binary_commands`）にある。

* `osmia version` の仕様は、[`osmia version`](#osmia-version)にある。

## 共通オプションと環境変数

優先順位はサーバー設定と同じく、コマンドラインフラグ、環境変数の順とする。

### リモート操作コマンド共通

一覧は [`defs/cli.txtpb`](../../defs/cli.txtpb)（`remote_options`）にある。

* `--tag` が付ける `tag` は、[`tag`](api.ja.md#tag)にある。

### ローカル操作コマンド共通

一覧は [`defs/cli.txtpb`](../../defs/cli.txtpb)（`local_options`）にある。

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
* **ページング：** 既定（`--page-size` 省略）では、`Query` ストリーム（1 つのスナップショット、gRPC フロー制御）を使う。`--page-size <n>`（1 以上の整数。1 未満は終了コード `3` のエラー）を指定した場合は、`SELECT`（および `SELECT` に対する `EXPLAIN`）に[ページング](api.ja.md#ページング)を使う（対話型トランザクションの `BEGIN` の中では `SqlStep` に `page_size` を付けて同じスナップショット上をたどる）。対話モードのトランザクション外ではスクロールに応じて 1 ページずつ `Query` RPC を完結させてスナップショットを解放し、非対話モードでは `next_page_token` が空になるまでページごとに最新のスナップショットを取り直しながら連続出力する（5 分を超える大量データの抽出に使う）。`--page-token <token>` をあわせて指定すると、1 つの文の実行をそのトークンの位置から開始する（`--page-size` なしで `--page-token` を指定した場合や、複数の文を含む入力に `--page-token` を指定した場合は終了コード `3` のエラーとする）。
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
* 終了コードの一覧は [`defs/cli.txtpb`](../../defs/cli.txtpb)（`exit_codes`）にある。

* 終了コード `2` の規則は、[終了コード](errors-and-logs.ja.md#終了コード)にある。
