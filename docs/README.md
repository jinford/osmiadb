# OsmiaDB documents

English | [日本語](README.ja.md)

The documents here are the design specification. Each file is the specification for its topic.

## Language of the documents

* For now, the design documents are written only in Japanese. A Japanese version is a file with `.ja` before the file extension, such as `guarantees.ja.md`. The Japanese versions are the specification.
* When implementation starts, each document will get an English version next to its Japanese version, with a name such as `guarantees.md`. From then on, the English versions are the specification, and the Japanese versions stay as their translations. Translations follow the rules in [AGENTS.md](../AGENTS.md).

## Read first

| Document | Contents |
| --- | --- |
| [Guarantees](guarantees.ja.md) | What OsmiaDB guarantees, and the boundary with the application |
| [Design principles](principles.ja.md) | The principles for making decisions on the specification and changes |
| [Non-goals](non-goals.ja.md) | The areas OsmiaDB intentionally keeps out of scope |
| [Glossary](glossary.ja.md) | The terms in the specification, and their English names |

## Design

| Document | Contents |
| --- | --- |
| [Data model](design/data-model.ja.md) | Tables and streams, namespaces, types, and the list of functions |
| [SQL](design/sql.ja.md) | The scope of SQL, upsert, auto-increment, ID generation, and generated columns |
| [Transactions](design/transactions.ja.md) | Serializable isolation, the two ways to send a transaction, conflicts, results, and idempotency keys |
| [Tenants](design/tenants.ja.md) | Tenant keys and tenant IDs, shared data, rules for transactions, and `TRUNCATE` and `PURGE` |
| [Streams and consumers](design/streams.ja.md) | `CREATE STREAM` / `CONSUMER`, from `EMIT` to `ACK` and the DLQ, ordering keys, `SEEK`, and reading streams |
| [Schema changes](design/schema-changes.ja.md) | DDL and transactions, online changes, drops, and jobs |
| [API](design/api.ja.md) | The design of the gRPC API, the service definition, and errors |
| [Authentication and authorization](design/security.ja.md) | Tokens and JWTs, privileges, built-in roles, and auditing |
| [Operations](design/operations.ja.md) | Startup and configuration, monitoring, disks, backups, upgrades, and testing |
| [Limits and naming rules](design/limits.ja.md) | Size and time limits, type limits, and the characters allowed in names |
| [Internal architecture](design/architecture.ja.md) | Layers, storage, the delivery scheduler, snapshots, and invariants |

## Plans

| Document | Contents |
| --- | --- |
| [Roadmap](roadmap.ja.md) | The order of implementation |

## Reading order by reader

* **If you want to use OsmiaDB:** Guarantees → Data model → Transactions → Tenants → Streams and consumers
* **If you want to operate OsmiaDB:** Guarantees → Operations → Authentication and authorization → Limits and naming rules
* **If you implement OsmiaDB:** Guarantees → Design principles → Internal architecture → each design document
