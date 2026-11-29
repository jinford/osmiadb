# コントリビュート

[English](CONTRIBUTING.md) | 日本語

このファイルは、GitHub Milestone と issue の規則を定める。仕様とコードの規則は、[AGENTS.md](AGENTS.md) にある。

このファイルでは、「Milestone」は[ロードマップ](docs/roadmap.ja.md)の Milestone を指す。「GitHub Milestone」は、GitHub の機能を指す。

## GitHub Milestone

### 役割

* GitHub Milestone は、issue と pull request を分けるためだけに使う。
* それぞれの Milestone の範囲、順番、完了の条件は、ロードマップが定める。GitHub Milestone には、これらを書かない。
* Milestone `<n>` が完了したかは、`go run ./tools/milestone <n>` が決める。GitHub Milestone の進捗のバーは、これを決めない。

### 作り方

* Milestone 1 つにつき、GitHub Milestone を 1 つ作る。
* GitHub Milestone は、その Milestone を始めるときに作る。後の Milestone の GitHub Milestone は、作らない。
* 名前は `Milestone <n>: <name>` とする。`<name>` は、ロードマップの名前の英訳である。
* 説明には、ロードマップのその Milestone の節へのリンクだけを置く。
* 期日は付けない。

### 閉じ方

* GitHub Milestone は、`go run ./tools/milestone <n>` が `main` で通った後に閉じる。
* 開いた issue があるあいだは、閉じない。開いた issue は、それぞれ片付けるか、後に回す issue にする。
* 閉じた GitHub Milestone は、開き直さない。閉じた Milestone の完了の条件が通らなくなったら、後退の issue を作る。

## Issue

issue には、4 つの種類がある。

| 種類 | 使い道 | GitHub Milestone またはラベル |
| --- | --- | --- |
| 作る issue | 今の Milestone で計画した作業 | 今の Milestone |
| 問題の issue | 作業中に見つけた問題 | 今の Milestone、または壊れた条件の Milestone |
| 後に回す issue | 後の Milestone の範囲の作業 | `deferred` のラベル |
| フィードバックの issue | 設計についての質問やフィードバック | なし |

### すべての issue

* それぞれの issue は、誰でも確かめられる 1 つの事実で閉じる。その事実を、issue に 1 文で書く。この文を、閉じる条件とする。
* 仕様の文を書き写さない。リンクを貼る。
* 1 つの事実は、1 つの issue だけで追う。2 つの issue が同じ事実を追っていたら、片方を閉じて、もう片方へリンクする。
* 作る issue、問題の issue、後に回す issue には、GitHub Milestone を 1 つか、`deferred` のラベルを付ける。両方は付けない。

### 作る issue

* 作る issue の単位は、Milestone の「作るもの」がリンクする節 1 つである。その節の中の一部分 1 つでもよい。
* 1 個から数個の pull request で閉じられる大きさにする。それより大きければ、節をいくつかの部分に分ける。
* 今の Milestone の GitHub Milestone を付ける。

### 問題の issue

作業中に見つけた問題は、1 つにつき 1 つの問題の issue にする。

| 問題の種類 | GitHub Milestone |
| --- | --- |
| 仕様の矛盾、または抜け | 今の Milestone |
| 仕様と食い違うコード | 今の Milestone |
| 後退：前の Milestone の完了の条件が通らなくなった | その条件の Milestone |

* 矛盾、抜け、食い違いは、issue で報告するだけにする。メンテナーが変更を承認するまで、コードも仕様も変えない。
* 承認した変更が後の Milestone の範囲なら、その issue を後に回す issue にする。
* 後退は、今の Milestone の他の作業より先に直す。前の Milestone の完了の条件は、通り続けなければならない。

### 後に回す issue

* 後の Milestone の範囲の作業を見つけたら、後に回す issue を作る。`deferred` のラベルを付ける。GitHub Milestone は付けない。
* issue には、その作業の前提を書く。前提とは、先に作らなければならない仕様の節へのリンクである。
* issue には、Milestone の番号を書かない。番号は変わりうるが、前提は変わらない。
* 前提を挙げられないときは、代わりに、仕様の抜けとして問題の issue を作る。

### フィードバックの issue

* フィードバックの issue は、誰でも作れる。
* メンテナーは、フィードバックの issue を、作る issue、問題の issue、後に回す issue のどれかにするか、閉じる。

### Milestone を始めるとき

* 開いている後に回す issue を、すべて見直す。
* 後に回す issue の前提が今の Milestone の範囲に入っていたら、その issue を今の Milestone に取り込む。`deferred` のラベルを外し、GitHub Milestone を付ける。
* それ以外の後に回す issue は、そのまま残す。
* [Milestone 28](docs/roadmap.ja.md#milestone-28全体の検証) の GitHub Milestone を閉じる前に、後に回す issue をすべて閉じるか、取り込む。その後は、開いた後に回す issue は 1 つもない。

### issue にしないもの

* Milestone そのもの。GitHub Milestone で足りる。
* 規則の台帳や一覧の項目の 1 つ 1 つ。[網羅の検査](docs/roadmap.ja.md#網羅の検査)が追う。
* 1 つの pull request で始まって終わる作業。pull request の説明で足りる。
