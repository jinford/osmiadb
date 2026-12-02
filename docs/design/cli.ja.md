# CLI

サーバーと CLI は 1 つのバイナリ `osmia` にまとめる（[起動と設定](operations.ja.md#起動と設定)）。引数なしで実行するとサーバーとして起動し、サブコマンドで CLI の操作を行う。

## コマンドの一覧

### リモート操作コマンド

公開している gRPC API のみを使い、稼働中のサーバーに対して実行する。

| コマンド | 用途 | 仕様 |
| --- | --- | --- |
| `osmia sql` | SQL の対話実行および非対話実行 | [`osmia sql`](#osmia-sql) |
| `osmia migrate up` | 未適用のマイグレーションを適用する | [`osmia migrate up`](migrations.ja.md#osmia-migrate-up) |
| `osmia migrate status` | マイグレーションの状態と、定義のずれを表示する | [`osmia migrate status`](migrations.ja.md#osmia-migrate-status) |
| `osmia schema inspect` | DB の定義を、スキーマの宣言の形で出力する | [`osmia schema inspect`](migrations.ja.md#osmia-schema-inspect) |
| `osmia jobs` | ジョブの一覧表示 | [ジョブ](jobs.ja.md) |
| `osmia jobs wait <id>` | ジョブの進み具合を表示しながら完了を待つ | [ジョブ](jobs.ja.md) |
| `osmia dlq redrive <consumer>` | DLQ のイベントを対象確認のうえ分割して再投入する | [再投入](consumers.ja.md#再投入) |
| `osmia dlq delete <consumer>` | DLQ のイベントを対象確認のうえ分割して消す | [削除](consumers.ja.md#削除) |
| `osmia cluster add <node-id> <raft-address>` | 高可用性クラスタへノードを追加する | [メンバー変更とリーダー移譲](high-availability.ja.md#メンバー変更とリーダー移譲) |
| `osmia cluster remove <node-id>` | 高可用性クラスタからノードを削除する | [メンバー変更とリーダー移譲](high-availability.ja.md#メンバー変更とリーダー移譲) |
| `osmia cluster transfer-leader <node-id>` | リーダー権限を指定ノードへ移譲する | [メンバー変更とリーダー移譲](high-availability.ja.md#メンバー変更とリーダー移譲) |
| `osmia finalize` | 互換モードから新しいディスクフォーマットへ切り替える | [アップグレード](operations.ja.md#アップグレード) |

### ローカル操作コマンド

データディレクトリを直接操作するため、同じバイナリ内のストレージエンジンを使用する。

| コマンド | サーバー状態 | 用途 | 仕様 |
| --- | --- | --- | --- |
| `osmia status` | 稼働中・停止中どちらも可 | ディスクフォーマット、finalize 状態、戻せるリリースを表示する | [アップグレード](operations.ja.md#アップグレード) |
| `osmia upgrade-check` | 停止中（またはコピー先） | データを変えずに新しいバイナリへの移行可否を検証する | [アップグレード](operations.ja.md#アップグレード) |
| `osmia restore` | 新規ディレクトリへ復元 | バックアップから任意の時点へ復元する | [バックアップと復元](operations.ja.md#バックアップと復元) |
| `osmia create-admin-token` | 停止必須 | 紛失時に新しい `admin` トークンを発行する | [最初の管理者](security.ja.md#最初の管理者) |
| `osmia cluster force-single` | 停止必須 | 過半数喪失時に生き残ったノードを単一ノードへ切り戻す | [過半数喪失時の復旧](high-availability.ja.md#過半数喪失時の復旧) |

* 論理ダンプ・インポート専用のコマンド（SQL ダンプ等）は持たない。バックアップと復元は物理的なチェックポイントと WAL を使う `osmia restore` に一本化し、アドホックなデータ抽出には `osmia sql --format json` を使う。`osmia schema inspect` が出力するのは、定義だけである。行とイベントは、出力しない。

### ファイルだけを使うコマンド

サーバーにも、データディレクトリにも、触れない。同じバイナリの中のエンジンを、メモリだけで動かす（[全体の形](migrations.ja.md#全体の形)）。

| コマンド | 用途 | 仕様 |
| --- | --- | --- |
| `osmia migrate diff <名前>` | スキーマの宣言との差から、マイグレーションのファイルを書く | [`osmia migrate diff`](migrations.ja.md#osmia-migrate-diff) |
| `osmia migrate new <名前>` | 手で書くための、空のファイルを作る | [手で書くファイル](migrations.ja.md#手で書くファイル) |
| `osmia migrate rebase <版>...` | ファイルの版を付け直し、最後に移す | [`osmia migrate rebase`](migrations.ja.md#osmia-migrate-rebase) |
| `osmia migrate validate` | ファイルが空の DB に適用でき、結果が宣言と同じであることを確かめる | [`osmia migrate validate`](migrations.ja.md#osmia-migrate-validate) |

* これらのコマンドは、リモート操作コマンド共通のオプションも、ローカル操作コマンド共通のオプションも、使わない。

### バイナリだけを使うコマンド

サーバーにも、データディレクトリにも、ファイルにも、触れない。

| コマンド | 用途 | 仕様 |
| --- | --- | --- |
| `osmia version` | バイナリの版を表示する | [`osmia version`](#osmia-version) |

## 共通オプションと環境変数

優先順位はサーバー設定と同じく、コマンドラインフラグ、環境変数の順とする。

### リモート操作コマンド共通

| フラグ | 環境変数 | 既定値 | 内容 |
| --- | --- | --- | --- |
| `--addr` | `OSMIA_ADDR` | `127.0.0.1:7600` | 接続先サーバーのアドレス |
| `--token` | `OSMIA_TOKEN` | なし | 認証トークン（DB 発行トークンまたは JWT） |
| `--tenant` | `OSMIA_TENANT` | なし | 操作に指定するテナント ID |
| `--tag` | `OSMIA_TAG` | なし | リクエストに付ける `tag`（[`tag`](api.ja.md#tag)） |
| `--tls-ca` | `OSMIA_TLS_CA` | なし | サーバー証明書の検証に使う CA 証明書 |
| `--insecure` | `OSMIA_INSECURE` | `false` | `localhost` 以外へ TLS なしで接続する |
| `--format` | `OSMIA_FORMAT` | 端末時は `table`、非端末時は `json` | 出力形式（`table` または `json`） |

### ローカル操作コマンド共通

| フラグ | 環境変数 | 既定値 | 内容 |
| --- | --- | --- | --- |
| `--data-dir` | `OSMIA_DATA_DIR` | `./osmia-data` | 対象のデータディレクトリ |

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

* 影響が大きい対人操作（`osmia dlq redrive`、`osmia dlq delete`、`osmia finalize`、`osmia cluster force-single`）は、対象や影響内容を表示して確認プロンプトを求める。
* `--dry-run` に対応するコマンド（`osmia dlq redrive`、`osmia dlq delete`）は、対象件数と内訳を表示するだけで実行せずに終了する。`osmia migrate up` の `--dry-run` は、実行して取り消す（[`osmia migrate up`](migrations.ja.md#osmia-migrate-up)）。
* 非対話環境（スクリプトや CI）では確認プロンプトを自動で承認せずエラー終了する。確認を省略する場合は `--yes` を明示する。
* 終了コードは次のとおりとする。

| 終了コード | 意味 |
| --- | --- |
| `0` | 成功 |
| `1` | 実行エラーまたはサーバーエラー |
| `2` | Go のランタイムがプロセスを終わらせた（[終了コード](errors-and-logs.ja.md#終了コード)） |
| `3` | コマンドライン引数や設定の誤り |
