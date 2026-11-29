# 高可用性構成（Raft）

高可用性構成では、3 台または 5 台のノードで 1 つの Raft グループを組み、Table とすべての Stream の確定ログを複製する（[レイヤ分離](architecture.ja.md#レイヤ分離と決定論的ステートマシン境界)）。

## 起動と通信

```sh
osmia \
  --node-id node1 \
  --listen 10.0.0.11:7600 \
  --raft-listen 10.0.0.11:7601 \
  --raft-peers node1=10.0.0.11:7601,node2=10.0.0.12:7601,node3=10.0.0.13:7601 \
  --tls-cert /etc/osmia/node.crt \
  --tls-key /etc/osmia/node.key \
  --raft-ca /etc/osmia/ca.crt
```

* 各ノードは、`--node-id`、`--raft-listen`、`--raft-peers` を指定して起動する。`--raft-peers` は初回のクラスタ形成時にだけ使い、起動後は Raft ログに永続化されたメンバー構成を正とする。
* ノード間通信（`--raft-listen`）は、クライアント向けの `--listen` とは別ポートに分ける（例：クライアント `7600`、ノード間 `7601`）。単一ノード構成では開かない。
* ノード間通信では、既定で `--tls-cert`、`--tls-key`、`--raft-ca` による mTLS を必須とする。`--insecure` を明示したときだけ平文を許す。

## クライアントからの接続

* フォロワーにクライアントのリクエストが届いた場合は、処理せず `UNAVAILABLE`（`NOT_LEADER`、`metadata` にリーダーのアドレス）を返す。公式 SDK はこれを受け取ると自動でリーダーへ切り替えてやり直す（[エラー](api.ja.md#エラー)）。
* `/readyz` はリーダーだけが `200` を返し、フォロワーは `503` を返す。通常のロードバランサ配下では、`/readyz` をヘルスチェックに使うことでリーダーへ直接振り分けられる。

## メンバー変更とリーダー移譲

```sh
osmia cluster add <node-id> <raft-address>
osmia cluster remove <node-id>
osmia cluster transfer-leader <node-id>
```

* クラスタの状態は `system.cluster` で確認できる（[`system.cluster`](system-views.ja.md#systemcluster)）。
* ノードの追加と削除は 1 台ずつ行い、過半数を割る操作はサーバーが拒否する。
* `SIGTERM` を受けたリーダーは、可能ならフォロワーへリーダー権限を移譲してから終了する（[起動と設定](operations.ja.md#起動と設定)）。

## バックアップとアップグレード

* バックアップは、リーダーだけが WAL とベースのスナップショットを送信する（[バックアップと復元](operations.ja.md#バックアップと復元)）。
* アップグレードは、フォロワーから 1 台ずつバイナリを差し替えて再起動し、最後にリーダーを移譲して差し替えることで無停止で行える（[アップグレード](operations.ja.md#アップグレード)）。

## 過半数喪失時の復旧

* 過半数のノードが同時に失われた場合、クラスタは自動復旧せず書き込みと読み取りを止める（スプリットブレインを防ぐため）。
* 復旧は、バックアップから `osmia restore` で新しい単一ノードを復元し、フォロワーを追加して冗長性を回復する手順を基本とする（[バックアップと復元](operations.ja.md#バックアップと復元)）。
* 生き残った最新のノードから最後の 1 秒も含めて取り戻す必要がある場合は、そのノードを停止した状態で `osmia cluster force-single --data-dir <ディレクトリ>` を実行し、確認のうえで単一ノード構成へ切り戻す。その後、新しいフォロワーを追加して冗長性を回復する。
