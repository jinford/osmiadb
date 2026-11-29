# 認証と権限

## 既定の状態

* 既定では、認証なしで起動し、`localhost` でだけ待ち受ける。この状態では、すべての接続が `admin` として扱われる。
* `localhost` 以外で待ち受ける場合は、認証を必ず有効にする。無効にはできない。
* `localhost` 以外で待ち受ける場合、TLS の設定がなければ、`--insecure` を明示しない限り起動しない。サービスメッシュなどで暗号化している場合は、`--insecure` を指定して起動する。

## 認証の方式

### DB が発行するトークン

```sql
CREATE TOKEN app_key FOR ROLE app_server;
CREATE TOKEN ci_key  FOR ROLE app_server EXPIRES AT '2027-03-31T00:00:00+09:00';
DROP TOKEN app_key;
```

* クライアントは、gRPC のメタデータに `authorization: Bearer <トークン>` として付けて送る。
* トークンの値は、作成したときに一度だけ返す。DB にはハッシュだけを保存する。
* トークンはロールに直接結び付ける。ユーザーという別のオブジェクトは設けない。
* `DROP TOKEN` で、すぐに無効にできる。そのトークンで張られている接続は、すぐに切る。
* トークンの一覧は、システムビュー `sys_tokens` で見られる（[監視（システムビュー）](operations.ja.md#監視システムビュー)）。トークンの値は二度と表示しない。
* トークンを入れ替える専用の機能は持たない。新しいトークンを作り、アプリを切り替えてから、古いトークンを `DROP` する。最後に使われた日時を見れば、古いトークンを消してよいかを判断できる。

### 外部の認証基盤が発行する JWT

```sql
CREATE TOKEN ISSUER company_auth (
  jwks_url        = 'https://auth.example.com/.well-known/jwks.json',
  audience        = 'osmia',
  role_claim      = 'role',
  tenant_claim = 'tenant_id'
);
```

* DB は、発行元の公開鍵で署名を検証する。あわせて `exp`、`nbf`、`aud` を検証する。
* 公開鍵（JWKS）は、定期的に取り直す。知らない鍵 ID（`kid`）が来たときにも取り直す。取り直しに失敗している間は、手元にある鍵で検証を続ける。
* ロールは、トークンの中の指定した項目から決める。項目の値が配列の場合は、複数のロールの権限を合わせたものになる。
* テナント ID をトークンの中の項目から決めた場合、そのトークンでは、その値のトランザクションしか実行できない。ロールが `ANY TENANT` などの権限を持っていても、トークンの値に縛られる。
* テナント ID の項目の値が、テナント ID の規則（[名前の規則](limits.ja.md#名前の規則)）を満たさない場合は、認証のエラーとする。
* テナント ID の項目がないトークンは、テナント ID に縛られず、ロールの権限だけで判断する。
* 項目の名前の既定値は、`role_claim = 'role'`、`tenant_claim = 'tenant_id'` とする。

### 最初の管理者

* 認証を有効にして起動すると、サーバーが `admin` のトークンを自動で生成する。
* そのトークンは、データディレクトリの中に、所有者だけが読めるファイルとして保存する。起動時のログには、ファイルの場所だけを表示する。
* `admin` のトークンを紛失した場合は、サーバーを停止した状態で `osmia create-admin-token --data-dir <ディレクトリ>` を実行して、新しい `admin` トークンを発行できる。

## 権限

```sql
CREATE ROLE billing_module;
CREATE ROLE app_server;
GRANT billing_module TO app_server;   -- ロールの入れ子

GRANT SELECT, INSERT, UPDATE, DELETE ON TABLE billing.invoices TO billing_module;
GRANT CREATE, ALTER, DROP ON SCHEMA billing TO billing_module;

GRANT EMIT ON STREAM billing.domain_events TO billing_module;
GRANT CONSUME ON STREAM billing.domain_events TO shipping_module;
GRANT CONSUME, SEEK ON CONSUMER shipping.billing_listener TO shipping_worker;
GRANT SELECT, REDRIVE ON CONSUMER shipping.billing_listener TO shipping_oncall;

GRANT ANY TENANT TO app_server;
GRANT CROSS TENANT SELECT TO analyst;
GRANT CROSS TENANT TO admin_tools;

REVOKE SEEK ON CONSUMER shipping.billing_listener FROM shipping_worker;
```

* オブジェクトの所有者という概念は持たない。作った人かどうかに関係なく、権限だけで判断する。
* 新しく作ったロールは、何の権限も持たない。全員に与える既定の権限（PostgreSQL の `PUBLIC`）は持たない。

| 対象 | 権限 |
| --- | --- |
| インスタンス | `CREATE SCHEMA`（名前空間を作る）、`PURGE TENANT`（テナントに関するすべてを消す） |
| 名前空間 | `CREATE`（その中にテーブル、Stream、Consumer を作る）、`ALTER`（その中のオブジェクトを変更する）、`DROP`（その中のオブジェクトを削除する）、`ALL`（その中の全オブジェクトへの全権限） |
| テーブル | `SELECT`、`INSERT`、`UPDATE`、`DELETE`、`TRUNCATE` |
| Stream | `EMIT`、`CONSUME`（その Stream に Consumer を作れる。名前空間の `CREATE` も必要）、`SELECT`（`FROM <stream>`、`scheduled_events()` で読む）、`TRUNCATE` |
| Consumer | `CONSUME`（購読し、`ACK` / `NAK` / `TERM` / `EXTEND` を行う。トランザクションの中での `ACK` などもこの権限で判断する）、`SEEK`、`SELECT`（`dead_letters()` で DLQ を読む）、`REDRIVE`（`REDRIVE` で DLQ のイベントを再投入する。`WHERE` で戻す対象を選ぶために DLQ を読むことも、この権限で判断する） |

| テナントに対する権限 | 意味 |
| --- | --- |
| `ANY TENANT` | 任意のテナント ID を指定して、トランザクションを実行できる |
| `CROSS TENANT SELECT` | テナント ID を指定せずに、テナントを横断して読める |
| `CROSS TENANT` | テナント ID を指定せずに、テナントを横断して読み書きできる |

* テナントに対する権限を持たない利用者は、JWT によって特定のテナント ID に結び付けられている場合にだけ、その値のトランザクションを実行できる。どちらでもない場合は、共有データのテーブルと Stream だけを使える。

### ロールの入れ子

* `GRANT <ロール> TO <ロール>` で、ロールに別のロールの権限を含められる。権限は合わせたものになる。
* 循環する入れ子はエラーとする。
* `SET ROLE` のような、ロールの切り替えは持たない。1つの認証情報が持つ権限は、常に同じである。

### 認証情報の管理

* ロール、トークン、トークンの発行元の作成と削除、`GRANT`、`REVOKE` を実行できるのは、`admin` のロールを持つ認証情報だけとする。権限を管理できる人は自分に任意の権限を与えられるので、別の権限に分けても安全にならないためである。

### 権限の変更が効くタイミング

| 変更 | 効くタイミング |
| --- | --- |
| `REVOKE` | 次の文から効く。実行中のトランザクションは、コミットのときにもう一度確かめ、権限がなくなっていればアボートする |
| Consumer の `CONSUME` の `REVOKE` | その Consumer を購読している `Consume` ストリームを切る |
| `DROP TOKEN` | そのトークンで張られている接続を、すぐに切る |

## 組み込みのロール

| ロール | 持つ権限 |
| --- | --- |
| `admin` | すべての権限 |
| `read_all` | 全テーブルと全 Stream の `SELECT`、および `CROSS TENANT SELECT` |
| `monitor` | システムビューの読み取りだけ |

* 組み込みのロールは、削除も、権限の変更もできない。
* `admin` のロールを持つ認証情報が一つもなくなる操作は、エラーとする。

## システムビューに見える範囲

テナント別のシステムビュー（`sys_table_tenants`、`sys_stream_tenants`、`sys_consumer_tenants`、`sys_inflight`）に見える範囲は、次のとおりとする。

| 認証情報 | 見える範囲 |
| --- | --- |
| テナント ID に縛られた JWT | 自分のテナントの行だけ |
| `monitor`、`read_all`、または `CROSS TENANT SELECT` を持つロール | すべてのテナントの行 |
| それ以外 | テナントごとの行は見えない。全体集計ビュー（`sys_tables`、`sys_streams`、`sys_consumers`）だけが見える |

* テナントごとの行にはテナントの ID が含まれるため、テナントに渡したトークンで、他のテナントの存在や規模が分からないようにする。
* `sys_jobs` と `sys_queries` は、自分が登録・実行したものだけが見え、`admin` はすべてを見て操作できる。`monitor` はすべてを閲覧だけできる。

## 監査

* ロール、トークン、権限の変更と DDL は、実行した認証情報の名前と一緒に、サーバーのログへ監査イベントとして出力する（[ログ](operations.ja.md#ログ)）。
* それ以上の監査の機能（監査ログの専用のテーブルなど）は持たない。
