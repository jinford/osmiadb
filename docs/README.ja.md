# OsmiaDB のドキュメント

[English](README.md) | 日本語

ここにある文書は設計仕様であり、各ファイルがその話題の仕様の正本である。

## 文書の言語

* 今は、設計文書を日本語だけで書く。日本語版は、`guarantees.ja.md` のように、拡張子の前に `.ja` を付けたファイルである。日本語版が正本である。
* 実装を始める時点で、各文書の英語版を、日本語版の隣に `guarantees.md` のような名前で作る。その後は、英語版を正本とし、日本語版はその訳として残す。訳し方と更新の仕方は、[AGENTS.md](../AGENTS.md) の規則に従う。

## はじめに読む

| 文書 | 内容 |
| --- | --- |
| [保証](guarantees.ja.md) | OsmiaDB が約束する保証と、アプリとの責任の境界 |
| [設計原則](principles.ja.md) | 仕様や変更を判断するときの原則 |
| [目指さないもの](non-goals.ja.md) | 意図的にスコープの外に置く領域 |
| [用語集](glossary.ja.md) | 仕様で使う用語と、その英語の名前 |

## 設計

| 文書 | 内容 |
| --- | --- |
| [データモデル](design/data-model.ja.md) | Table と Stream、名前空間、型、関数の一覧 |
| [SQL](design/sql.ja.md) | SQL のスコープ、upsert、採番、ID の生成、生成列 |
| [トランザクション](design/transactions.ja.md) | Serializable、一括と対話型、競合、結果、冪等キー |
| [テナント](design/tenants.ja.md) | テナントキーとテナント ID、共有データ、トランザクションとの関係、`TRUNCATE` と `PURGE` |
| [Stream と Consumer](design/streams.ja.md) | `CREATE STREAM` / `CONSUMER`、`EMIT` から `ACK` と DLQ まで、順序キー、`SEEK`、Stream を読む |
| [スキーマの変更](design/schema-changes.ja.md) | DDL とトランザクション、オンラインの変更、削除、ジョブ |
| [API](design/api.ja.md) | gRPC の設計方針とサービス定義、エラー |
| [認証と権限](design/security.ja.md) | トークンと JWT、権限、組み込みのロール、監査 |
| [運用](design/operations.ja.md) | 起動と設定、監視、ディスク、バックアップ、アップグレード、テスト |
| [上限と名前の規則](design/limits.ja.md) | 大きさと時間の上限、型の上限、名前に使える文字 |
| [内部アーキテクチャ](design/architecture.ja.md) | レイヤ分離、ストレージ、配信のスケジューラ、スナップショット、不変条件 |

## 計画

| 文書 | 内容 |
| --- | --- |
| [ロードマップ](roadmap.ja.md) | 実装の順番 |

## 読み手ごとの読む順

* **OsmiaDB を使う立場で知りたい人:** 保証 → データモデル → トランザクション → テナント → Stream と Consumer
* **運用する立場で知りたい人:** 保証 → 運用 → 認証と権限 → 上限と名前の規則
* **実装する人:** 保証 → 設計原則 → 内部アーキテクチャ → 各設計文書
